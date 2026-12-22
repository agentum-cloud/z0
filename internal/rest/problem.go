// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// Every error z0 answers with is an RFC 9457 problem. Its status says the class
// of the failure, and its code says which failure, in words that do not change:
// a client can branch on the code, where the detail is a sentence for a person.
const (
	codeNoSuchPath         = "no_such_path"                     // a path no resource has
	codeMethodNotAllowed   = "method_not_allowed"               // a method the path does not take
	codeInvalidQuery       = "invalid_query"                    // a query parameter that is unknown, repeated or has a bad value
	codeInvalidHeader      = "invalid_header"                   // an If-Match, Content-Type or Idempotency-Key that cannot be used
	codeUnsupportedMedia   = "unsupported_media"                // a body that is not JSON
	codeBodyTooLarge       = "body_too_large"                   // a body over the limit
	codeNotAcceptable      = "not_acceptable"                   // an Accept the entry of the service (GET /) cannot answer: it is only application/vnd.z0+json
	codeInvalidBody        = "invalid_body"                     // a body that is not one JSON object
	codeInvalidRecord      = "invalid_record"                   // a record whose fields do not pass their checks
	codeInvalidBatch       = "invalid_batch"                    // a batch that is not made as a batch is
	codeInvalidOperation   = "invalid_operation"                // one operation of a batch that is not valid: an item of the errors of an invalid_batch, with its own status
	codeNotFound           = "not_found"                        // a record that is not there (or is deleted)
	codeInsufficientScope  = "insufficient_scope"               // a request a rule refused because the token lacks scopes it names: only with WithAuth
	codePreconditionFailed = "precondition_failed"              // an If-Match that is not the version of the record
	codePreconditionNeeded = "precondition_required"            // a write with no If-Match, or with *
	codeUniqueConflict     = "unique_conflict"                  // a value that a Unique field already has
	codeReferenced         = "referenced"                       // a delete of a record that a live record names, an erase of one that any record names
	codeInUse              = "in_use"                           // an erase of a record that a flow run still going works on
	codeContention         = model.CodeContention               // writes that kept clashing; try again
	codeOutcomeUnknown     = "outcome_unknown"                  // a write whose COMMIT was lost: it may or may not have happened
	codeTooManyParameters  = "too_many_parameters"              // a read whose statement would bind over 65,535 parameters (a scope and a filter together)
	codeChainTooDeep       = "chain_too_deep"                   // a write that sets a self edge so that a chain would pass the K steps of a path (z0.policy.path_depth)
	codeTimeout            = "timeout"                          // a read the database cancelled at its statement timeout (z0.store.list_timeout): narrower, or later; a write whose first try outlasted the retry budget: later
	codeKeyReused          = "key_reused"                       // an Idempotency-Key used with a different request
	codeUnauthorized       = "unauthorized"                     // a request with no token, or one the verifier refused: only with WithAuth
	codeStepUp             = "insufficient_user_authentication" // a login too weak or too old for the request (RFC 9470): z0.WriteStepUp
	codeInvalidHost        = "invalid_host"                     // a Host that is neither an IP address, nor localhost, nor a name of Z0_ALLOWED_HOSTS
	codeInvalidOrigin      = "invalid_origin"                   // a write a browser sent from another origin
	codeHookRefused        = "hook_refused"                     // the hook of the resource refused the record
	codeDatabaseRefused    = "database_refused"                 // a CHECK or a trigger of the app refused the write
	codeInternal           = "internal_error"                   // the server's own fault
)

// Problem is a row of the one table of problem codes: what the server answers with the code, and what a client does about it.
type Problem struct {
	Code   string `json:"code"`
	Status int    `json:"status"`
	Retry  string `json:"retry"` // "no", "same" (send the same request again, with its Idempotency-Key), "later" (narrow it, or send it after the Retry-After) or "after_read" (read the record, then send)
	Fix    string `json:"fix"`   // one plain sentence for a person or an agent
}

// retryTimeout is the Retry-After of a 503 timeout, in seconds: six times the default z0.store.list_timeout, so a client that obeys
// it keeps a connection busy a sixth of the time at most.
const retryTimeout = "30"

// problemTable is the one table of the codes z0 answers with: the OpenAPI document lists its codes, /catalogue.json serves it whole.
var problemTable = []Problem{
	{codeNoSuchPath, 404, "no", "Use a path the service has: read the entry of the service for the resources."},
	{codeMethodNotAllowed, 405, "no", "Use a method the path takes: the Allow header of the answer lists them."},
	{codeInvalidQuery, 400, "no", "Remove or correct the query parameter the detail names."},
	{codeInvalidHeader, 400, "no", "Correct the header the detail names: an If-Match is a version in quotes, an Idempotency-Key a short token."},
	{codeUnsupportedMedia, 415, "no", "Send the body in the media type the operation takes: application/json, or for an upload one of the types the file field accepts (its OpenAPI request body lists them)."},
	{codeBodyTooLarge, 413, "no", "Send a smaller body."},
	{codeNotAcceptable, 406, "no", "The entry of the service answers only application/vnd.z0+json: ask for it (the other addresses answer any Accept)."},
	{codeInvalidBody, 400, "no", "Send one JSON object; for an upload, the whole file as the raw body, not cut off or sent too slowly."},
	{codeInvalidRecord, 400, "no", "Correct the fields that the errors member names, then send again."},
	{codeInvalidBatch, 400, "no", "Send a batch as the catalogue describes it: a list of operations, within the size limit."},
	{codeInvalidOperation, 400, "no", "Correct the operation of the batch that the errors member names."},
	{codeNotFound, 404, "no", "Use the id of a record that exists and is not deleted."},
	{model.CodeRefused, 403, "no", "The actor may not do this: ask for the permission, or act as someone who has it."},
	{model.CodeUndetermined, 403, "no", "The permission could not be computed: report the decision and row members to who owns the table."},
	{codeInsufficientScope, 403, "no", "Get a token with the scope the answer names, then send the request again."},
	{codePreconditionFailed, 412, "after_read", "Read the record for its current version, check the change still makes sense, then send with the new If-Match."},
	{codePreconditionNeeded, 428, "no", "Send an If-Match with the version of the record, read first; * is not accepted."},
	{codeUniqueConflict, 409, "no", "Choose a value that no other record has for the field the errors member names."},
	{codeReferenced, 409, "no", "Delete or change the records that name this one first (to erase it, erase those first)."},
	{codeInUse, 409, "no", "Wait until the flow run that works on the record ends, then erase it."},
	{model.CodeApprovalRefused, 409, "no", "Make a new approval request for exactly this run (operation, record, version, body), have it voted, and cite that one."},
	{model.CodeLastOwner, 409, "no", "Declare another owner who can sign in (Z0_OWNER) and restart, then disable or delete this one."},
	{codeContention, 409, "same", "Writes clashed: send the same request again, with the same Idempotency-Key."},
	{codeOutcomeUnknown, 503, "same", "The write may have happened: read the record, or send the same request again with the same Idempotency-Key; if it answers the same again (during a rolling deploy an older version meets an answer a newer one kept), read the record."},
	{codeTimeout, 503, "later", "The read or the write took longer than the server allows: narrow a read (a filter, a smaller limit), or send it again after the Retry-After (a write with the same Idempotency-Key)."},
	{codeTooManyParameters, 422, "no", "The read binds more values than one statement takes: narrow the lists of the filter, the detail names the count."},
	{codeChainTooDeep, 422, "no", "Put the record higher in the tree, or ask the operator to raise z0.policy.path_depth: the detail names the field."},
	{codeKeyReused, 422, "no", "Use a new Idempotency-Key for a different request."},
	{codeUnauthorized, 401, "no", "Send a valid access token: Authorization: Bearer <token>."},
	{codeStepUp, 401, "no", "Sign in again as the challenge asks (acr_values, max_age), then send the request with the new token."},
	{codeInvalidHost, 403, "no", "Reach the service by an address it is configured to answer to."},
	{codeInvalidOrigin, 403, "no", "Send writes from the service's own origin, not from a page of another site."},
	{codeHookRefused, 422, "no", "The app's own rule refused the record: change it as the detail says."},
	{codeDatabaseRefused, 422, "no", "The database's own rule refused the write: change it as the detail says."},
	{codeInternal, 500, "no", "The server failed: report the X-Request-Id of the answer to the operator."},
	{model.CodeUnknownReference, 400, "no", "Name a record that exists and is not deleted in the field the errors member names."},
}

// problemCodes lists the codes of problemTable, for the OpenAPI document.
var problemCodes = func() []string {
	var out []string
	for _, p := range problemTable {
		out = append(out, p.Code)
	}
	return out
}()

// ProblemTable is the table of the problem codes, for the catalogue.
func ProblemTable() []Problem { return slices.Clone(problemTable) }

// errorItems is the errors member of the problem for err: one item for each fault of a
// record and for a Unique field that is taken, with the index of the operation
// when it came from a batch; an item has a status only then.
func errorItems(err error, status int, code, detail string) []map[string]any {
	index := -1
	if ie, ok := errors.AsType[*itemError](err); ok {
		index, err = ie.index, ie.err
	}
	item := func(field, code, detail string) map[string]any {
		it := map[string]any{"code": code, "detail": detail}
		if field != "" {
			it["field"] = field
		}
		if index >= 0 {
			it["index"], it["status"] = index, status
		}
		return it
	}
	var inv *engine.Invalid
	var hr *engine.HookRefusal
	var ce *model.ConflictError
	switch {
	case errors.As(err, &hr) && len(hr.Errs) > 0:
		var items []map[string]any
		for _, fe := range hr.Errs {
			items = append(items, item(fe.Field, cmp.Or(fe.Code, code), fe.Detail))
		}
		return items
	case errors.As(err, &inv) && len(inv.Errs) > 0:
		var items []map[string]any
		for _, fe := range inv.Errs {
			items = append(items, item(fe.Field, fe.Code, fe.Detail))
		}
		return items
	case errors.As(err, &ce):
		fields := ce.Fields // every member of a tuple
		if len(fields) == 0 {
			fields = []string{ce.Field}
		}
		var items []map[string]any
		for _, f := range fields {
			items = append(items, item("/"+f, code, detail))
		}
		return items
	case index >= 0:
		return []map[string]any{item("", code, detail)}
	}
	return nil
}

// problem answers with a problem document: the status, its title, the code of the
// failure and a sentence for a person.
// ponytail: no type or instance members, the code is what a client branches on; add them when a client needs a link per problem.
func problem(w http.ResponseWriter, status int, code, detail string) {
	problemWith(w, status, code, detail, nil)
}

// problemWith adds extension members (RFC 9457 §3.2), such as the errors of a batch.
func problemWith(w http.ResponseWriter, status int, code, detail string, extra map[string]any) {
	p := map[string]any{"status": status, "title": http.StatusText(status), "code": code, "detail": detail}
	maps.Copy(p, extra)
	writeBody(w, status, "application/problem+json", encode(p))
}

// refuseBody answers the refusal of a request body (413, 415, 400): Cache-Control no-store, for every route, because the refusal describes
// what the client sent and that may be a credential (RFC 6749 §5.2 asks it of the token endpoint's errors too).
func refuseBody(w http.ResponseWriter, status int, code, detail string, extra map[string]any) {
	w.Header().Set("Cache-Control", "no-store")
	problemWith(w, status, code, detail, extra)
}

// Authentication answers a request that the authentication of the root package stopped, as the problem of its status: 401 is
// "unauthorized", 403 "forbidden" (a context made for a question of z0.Allowed), 400 "invalid_header" (the Authorization header), 405 "method_not_allowed" (a metadata path), 503 and 500 "internal_error". The caller sets WWW-Authenticate
// and Cache-Control before.
func Authentication(w http.ResponseWriter, status int, detail string) {
	code := map[int]string{http.StatusForbidden: model.CodeRefused, http.StatusUnauthorized: codeUnauthorized, http.StatusBadRequest: codeInvalidHeader, http.StatusMethodNotAllowed: codeMethodNotAllowed}[status]
	problem(w, status, cmp.Or(code, codeInternal), detail)
}

// problemFor is the answer an error of a write stands for; known is false for an
// error that is the server's own.
func problemFor(err error) (status int, code, detail string, known bool) {
	var inv *engine.Invalid
	var ce *model.ConflictError
	var ref *engine.Referenced
	var inUse *engine.InUse
	var hr *engine.HookRefusal
	var dr *model.DatabaseRefusal
	var deep *model.TooDeep
	switch {
	case err == nil:
	case errors.Is(err, model.ErrPreconditionFailed):
		return http.StatusPreconditionFailed, codePreconditionFailed, "the record changed since the If-Match version; fetch it again", true
	case errors.Is(err, errKeyReused):
		return http.StatusUnprocessableEntity, codeKeyReused, "this Idempotency-Key was used with a different request", true
	case errors.Is(err, errKeptLater):
		return http.StatusServiceUnavailable, codeOutcomeUnknown, "an earlier request with this Idempotency-Key was kept by a newer version of z0, whose answer this version cannot read, so it may have been done: read the record; a new key sends the request again", true
	case errors.As(err, &ce):
		return http.StatusConflict, codeUniqueConflict, fmt.Sprintf("a record with this %s already exists", ce.What()), true
	case errors.Is(err, model.ErrApprovalRefused):
		return http.StatusConflict, model.CodeApprovalRefused, model.TextApprovalRefused, true
	case errors.Is(err, model.ErrLastOwner):
		return http.StatusConflict, model.CodeLastOwner, model.TextLastOwner, true
	case errors.Is(err, model.ErrContention) && errors.Is(err, model.ErrTimeout): // the budget ended inside the first try: slow, not contended
		return http.StatusServiceUnavailable, codeTimeout, "the write took longer than the server allows; send it again later, with the same Idempotency-Key", true
	case errors.Is(err, model.ErrContention):
		return http.StatusConflict, codeContention, model.TextBusy, true
	case errors.Is(err, model.ErrOutcomeUnknown):
		return http.StatusServiceUnavailable, codeOutcomeUnknown, "the connection was lost while the write was committed, so it may or may not have happened; read the record, or send the request again with the same Idempotency-Key", true
	case errors.Is(err, model.ErrForbidden):
		return http.StatusForbidden, model.CodeRefused, textForbidden, true
	case errors.Is(err, model.ErrNotFound):
		return http.StatusNotFound, codeNotFound, model.TextNotFound, true
	case errors.As(err, &ref):
		return http.StatusConflict, codeReferenced, ref.Error(), true
	case errors.Is(err, model.ErrStillNamed):
		return http.StatusConflict, codeReferenced, "a record, deleted or not, still names this one: erase or change the records that name it first", true
	case errors.As(err, &inUse):
		return http.StatusConflict, codeInUse, inUse.Error(), true
	case errors.As(err, &hr):
		return http.StatusUnprocessableEntity, codeHookRefused, hr.Msg, true
	case errors.As(err, &dr):
		return http.StatusUnprocessableEntity, codeDatabaseRefused, dr.Msg, true
	case errors.As(err, &deep):
		// the detail names neither K nor a depth: the caller may not read the records above the parent, and a number would measure them
		return http.StatusUnprocessableEntity, codeChainTooDeep, "the chain of " + deep.Field + " would be too deep: put the record higher in the tree", true
	case errors.As(err, &inv):
		return http.StatusBadRequest, cmp.Or(inv.Code, codeInvalidRecord), inv.Msg, true
	}
	return 0, "", "", false
}

// Unauthenticated answers 401 with the challenge of the protected resource, to a visitor: the request needs a token.
func Unauthenticated(w http.ResponseWriter, req *http.Request) {
	if m, ok := req.Context().Value(metadataKey{}).(metadata); ok {
		w.Header().Set("WWW-Authenticate", BearerChallenge("", m.url, m.scopes))
	}
	w.Header().Set("Cache-Control", "no-store")
	Authentication(w, http.StatusUnauthorized, "this path needs an access token: Authorization: Bearer <token>")
}

type metadataKey struct{}

type metadata struct {
	url    string
	scopes []string
}

// BearerChallenge is the WWW-Authenticate value of a request refused for its token (RFC 6750 section 3): the error code, "" for a
// request that sent none, the scopes the resource asks for (a 401 only) and the metadata document of the path (RFC 9728). The
// scopes are valid scope-tokens.
func BearerChallenge(code, meta string, scopes []string) string {
	ch := "Bearer "
	if code != "" {
		ch += `error="` + code + `", `
	}
	if len(scopes) > 0 {
		ch += `scope="` + strings.Join(scopes, " ") + `", `
	}
	return ch + `resource_metadata="` + meta + `"`
}

// WithMetadata is ctx with the address of the protected resource metadata document of the path (RFC 9728): the authentication of the
// root package sets it, and a 403 for missing scopes then carries the challenge that names it. Without it (no WithAuth) there is
// no token to step up and no header. scopes are
// those of the 401 of a visitor.
func WithMetadata(ctx context.Context, url string, scopes ...string) context.Context {
	return context.WithValue(ctx, metadataKey{}, metadata{url, scopes})
}

// stepUp sets the challenge that asks for scopes (under WithAuth) and returns the members of the problem that names them.
func stepUp(w http.ResponseWriter, req *http.Request, scopes []string) map[string]any {
	if m, ok := req.Context().Value(metadataKey{}).(metadata); ok {
		w.Header().Set("WWW-Authenticate", BearerChallenge(codeInsufficientScope, m.url, scopes))
		w.Header().Set("Cache-Control", "no-store")
	}
	return map[string]any{"scope": strings.Join(scopes, " ")}
}

// InsufficientScope answers 403 insufficient_scope for scopes, as a refusal of the API does.
func InsufficientScope(w http.ResponseWriter, req *http.Request, scopes []string) {
	problemWith(w, http.StatusForbidden, codeInsufficientScope, textInsufficientScope, stepUp(w, req, scopes))
}

// StepUp answers 401 insufficient_user_authentication (RFC 9470 section 3): the challenge asks for a login of acrValues (none when
// "") at most maxAge seconds old (none when negative), and names the metadata document under WithAuth; the problem carries the same
// as the members acr_values and max_age. A " or \ in acrValues is escaped (RFC 9110 quoted-pair).
func StepUp(w http.ResponseWriter, req *http.Request, acrValues string, maxAge int) {
	problemWith(w, http.StatusUnauthorized, codeStepUp, textStepUp, stepUpLogin(w, req, acrValues, maxAge))
}

const textStepUp = "the login is not strong or recent enough for this request: sign in again as the challenge asks"

// stepUpLogin sets the challenge of [StepUp] and returns the members of the problem that name it.
func stepUpLogin(w http.ResponseWriter, req *http.Request, acrValues string, maxAge int) map[string]any {
	ch, extra := `Bearer error="`+codeStepUp+`"`, map[string]any{}
	if acrValues != "" {
		ch += `, acr_values="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(acrValues) + `"`
		extra["acr_values"] = acrValues
	}
	if maxAge >= 0 {
		ch += `, max_age="` + strconv.Itoa(maxAge) + `"`
		extra["max_age"] = maxAge
	}
	if m, ok := req.Context().Value(metadataKey{}).(metadata); ok {
		ch += `, resource_metadata="` + m.url + `"`
	}
	w.Header().Set("WWW-Authenticate", ch)
	w.Header().Set("Cache-Control", "no-store")
	return extra
}

// forbidden answers 403 for err, a refusal by policy, and logs it. A refusal that names scopes (a rule or a hook returned
// z0.InsufficientScope; model.Refusal.Scopes holds them valid) is the code insufficient_scope with the member scope, and, under
// WithAuth, the challenge of RFC 6750 section 3.1 that lets a client ask for them. The engine has already turned a refusal of a
// record the actor cannot get into a 404, so the reason shows only here, on a record the actor can see (or on a create, a get
// and a list).
func (h resourceHandler) forbidden(w http.ResponseWriter, req *http.Request, err error) {
	h.logRefusal(req, err)
	if model.ActorFrom(req.Context()).Anonymous { // a visitor is asked for a token, never told what a rule holds
		Unauthenticated(w, req)
		return
	}
	status, code, detail := http.StatusForbidden, model.CodeRefused, textForbidden
	var extra map[string]any
	ref, refused := errors.AsType[*model.Refusal](err)
	if j := model.AnsweredFrom(req.Context()); j != nil { // core's caller of this request (the flow driver): the refusal as the engine made it
		j.Refusal = ref
	}
	if refused && ref.Why != nil {
		if ref.Why.Code == model.CodeUndetermined {
			code = model.CodeUndetermined
		}
		extra = map[string]any{}
		if ref.Why.Table != "" || ref.Why.Row != "" { // a Hook's step-up names no table and no row
			extra["decision"], extra["row"] = ref.Why.Table, ref.Why.Row
		}
		if ref.Why.StepUp { // the same table allows it with a stronger login: the 401 challenge, with the row
			status, code, detail = http.StatusUnauthorized, codeStepUp, textStepUp
			maps.Copy(extra, stepUpLogin(w, req, ref.Why.AcrValues, ref.Why.MaxAge))
		} else if n := ref.Why.Near; n != nil { // 18.41: the allow row nearest, by the pointers into its version only (no value)
			failed := make([]string, len(n.Failed))
			for i, f := range n.Failed {
				failed[i] = f.Pointer
			}
			extra["near"] = map[string]any{"row": n.Row, "version_id": n.Version, "failed": failed}
		}
	}
	if refused && len(ref.Scopes) > 0 {
		code, detail, extra = codeInsufficientScope, textInsufficientScope, stepUp(w, req, ref.Scopes)
	}
	if items := errorItems(err, status, code, detail); items != nil {
		if extra == nil {
			extra = map[string]any{}
		}
		extra["errors"] = items
	}
	problemWith(w, status, code, detail, extra)
}
