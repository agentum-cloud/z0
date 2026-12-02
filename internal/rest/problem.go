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
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// Every error z0 answers with is an RFC 9457 problem. Its status says the class
// of the failure, and its code says which failure, in words that do not change:
// a client can branch on the code, where the detail is a sentence for a person.
const (
	codeNoSuchPath         = "no_such_path"          // a path no resource has
	codeMethodNotAllowed   = "method_not_allowed"    // a method the path does not take
	codeInvalidQuery       = "invalid_query"         // a query parameter that is unknown, repeated or has a bad value
	codeInvalidHeader      = "invalid_header"        // an If-Match, Content-Type or Idempotency-Key that cannot be used
	codeUnsupportedMedia   = "unsupported_media"     // a body that is not JSON
	codeBodyTooLarge       = "body_too_large"        // a body over the limit
	codeNotAcceptable      = "not_acceptable"        // an Accept that names nothing the address can answer
	codeInvalidBody        = "invalid_body"          // a body that is not one JSON object
	codeInvalidRecord      = "invalid_record"        // a record whose fields do not pass their checks
	codeInvalidBatch       = "invalid_batch"         // a batch that is not made as a batch is
	codeInvalidOperation   = "invalid_operation"     // one operation of a batch that is not valid
	codeNotFound           = "not_found"             // a record that is not there (or is deleted)
	codeForbidden          = "forbidden"             // a request a policy refused
	codeInsufficientScope  = "insufficient_scope"    // a request a rule refused because the token lacks scopes it names: only with WithAuth
	codePreconditionFailed = "precondition_failed"   // an If-Match that is not the version of the record
	codePreconditionNeeded = "precondition_required" // a write with no If-Match, or with *
	codeUniqueConflict     = "unique_conflict"       // a value that a Unique field already has
	codeReferenced         = "referenced"            // a delete of a record that a live record names
	codeContention         = "contention"            // writes that kept clashing; try again
	codeOutcomeUnknown     = "outcome_unknown"       // a write whose COMMIT was lost: it may or may not have happened
	codeKeyReused          = "key_reused"            // an Idempotency-Key used with a different request
	codeUnauthorized       = "unauthorized"          // a request with no token, or one the verifier refused: only with WithAuth
	codeInvalidHost        = "invalid_host"          // a Host that is neither an IP address, nor localhost, nor a name of Z0_ALLOWED_HOSTS
	codeInvalidOrigin      = "invalid_origin"        // a write a browser sent from another origin
	codeHookRefused        = "hook_refused"          // the hook of the resource refused the record
	codeDatabaseRefused    = "database_refused"      // a CHECK or a trigger of the app refused the write
	codeInternal           = "internal_error"        // the server's own fault
)

// problemCodes lists the codes, for the OpenAPI document.
var problemCodes = []string{codeNoSuchPath, codeMethodNotAllowed, codeInvalidQuery, codeInvalidHeader, codeUnsupportedMedia, codeBodyTooLarge, codeNotAcceptable,
	codeInvalidBody, codeInvalidRecord, codeInvalidBatch, codeInvalidOperation, codeNotFound, codeForbidden, codeInsufficientScope, codePreconditionFailed, codePreconditionNeeded,
	codeUniqueConflict, codeReferenced, codeContention, codeOutcomeUnknown, codeKeyReused, codeUnauthorized, codeInvalidHost, codeInvalidOrigin, codeHookRefused, codeDatabaseRefused, codeInternal, model.CodeUnknownReference}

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
	var ce *model.ConflictError
	switch {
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

// Authentication answers a request that the authentication of the root package stopped, as the problem of its status: 401 is
// "unauthorized", 400 "invalid_header" (the Authorization header), 405 "method_not_allowed" (a metadata path), 503 and 500 "internal_error". The caller sets WWW-Authenticate
// and Cache-Control before.
func Authentication(w http.ResponseWriter, status int, detail string) {
	code := map[int]string{http.StatusUnauthorized: codeUnauthorized, http.StatusBadRequest: codeInvalidHeader, http.StatusMethodNotAllowed: codeMethodNotAllowed}[status]
	problem(w, status, cmp.Or(code, codeInternal), detail)
}

// problemFor is the answer an error of a write stands for; known is false for an
// error that is the server's own.
func problemFor(err error) (status int, code, detail string, known bool) {
	var inv *engine.Invalid
	var ce *model.ConflictError
	var ref *engine.Referenced
	var hr *engine.HookRefusal
	var dr *model.DatabaseRefusal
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
	case errors.Is(err, model.ErrContention):
		return http.StatusConflict, codeContention, model.TextBusy, true
	case errors.Is(err, model.ErrOutcomeUnknown):
		return http.StatusServiceUnavailable, codeOutcomeUnknown, "the connection was lost while the write was committed, so it may or may not have happened; read the record, or send the request again with the same Idempotency-Key", true
	case errors.Is(err, model.ErrForbidden):
		return http.StatusForbidden, codeForbidden, textForbidden, true
	case errors.Is(err, model.ErrNotFound):
		return http.StatusNotFound, codeNotFound, model.TextNotFound, true
	case errors.As(err, &ref):
		return http.StatusConflict, codeReferenced, ref.Error(), true
	case errors.As(err, &hr):
		return http.StatusUnprocessableEntity, codeHookRefused, hr.Msg, true
	case errors.As(err, &dr):
		return http.StatusUnprocessableEntity, codeDatabaseRefused, dr.Msg, true
	case errors.As(err, &inv):
		return http.StatusBadRequest, cmp.Or(inv.Code, codeInvalidRecord), inv.Msg, true
	}
	return 0, "", "", false
}

// unauthenticated answers 401 with the challenge of the protected resource, to a visitor: the request needs a token.
func unauthenticated(w http.ResponseWriter, req *http.Request) {
	if meta, ok := req.Context().Value(metadataKey{}).(string); ok {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+meta+`"`)
	}
	w.Header().Set("Cache-Control", "no-store")
	Authentication(w, http.StatusUnauthorized, "this path needs an access token: Authorization: Bearer <token>")
}

type metadataKey struct{}

// WithMetadata is ctx with the address of the protected resource metadata document of the path (RFC 9728): the authentication of the
// root package sets it, and a 403 for missing scopes then carries the challenge that names it. Without it (no WithAuth) there is
// no token to step up and no header.
func WithMetadata(ctx context.Context, url string) context.Context {
	return context.WithValue(ctx, metadataKey{}, url)
}

// forbidden answers 403 for err, a refusal by policy, and logs it. A refusal that names scopes (a rule or a hook returned
// z0.InsufficientScope; model.Refusal.Scopes holds them valid) is the code insufficient_scope with the member scope, and, under
// WithAuth, the challenge of RFC 6750 section 3.1 that lets a client ask for them. The engine has already turned a refusal of a
// record the actor cannot get into a 404, so the reason shows only here, on a record the actor can see (or on a create, a get
// and a list).
func (h resourceHandler) forbidden(w http.ResponseWriter, req *http.Request, err error) {
	h.logRefusal(req, err)
	if model.ActorFrom(req.Context()).Anonymous { // a visitor is asked for a token, never told what a rule holds
		unauthenticated(w, req)
		return
	}
	status, code, detail := http.StatusForbidden, codeForbidden, textForbidden
	var extra map[string]any
	if ref, ok := errors.AsType[*model.Refusal](err); ok && len(ref.Scopes) > 0 {
		scope := strings.Join(ref.Scopes, " ")
		code, detail, extra = codeInsufficientScope, textInsufficientScope, map[string]any{"scope": scope}
		if meta, ok := req.Context().Value(metadataKey{}).(string); ok {
			w.Header().Set("WWW-Authenticate", `Bearer error="`+codeInsufficientScope+`", scope="`+scope+`", resource_metadata="`+meta+`"`)
			w.Header().Set("Cache-Control", "no-store")
		}
	}
	if items := errorItems(err, status, code, detail); items != nil {
		if extra == nil {
			extra = map[string]any{}
		}
		extra["errors"] = items
	}
	problemWith(w, status, code, detail, extra)
}
