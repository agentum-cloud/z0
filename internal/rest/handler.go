// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package rest serves the resources over HTTP: the handlers, the OpenAPI document, the hypermedia documents, the problems of RFC
// 9457, idempotency keys, batches and the guard of the request.
package rest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/approval"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"

	"github.com/agentum-cloud/z0/internal/engine"
)

// maxBody is the largest request body: a Text of its MaxText characters takes 4 bytes each in UTF-8 (4 MiB), and the rest of the
// record 64 KiB.
// ponytail: one limit for every resource; a limit per resource when a service with no Text must stop a body of 1 MiB.
const maxBody = 4*model.MaxText + 64<<10

// Handler serves the CRUD routes of rs over store, matching OpenAPI(rs).
//
// Every record answer carries ETag, the record's version; PUT, PATCH, DELETE
// and restore need If-Match (RFC 9110): 428 when it is missing or *, 412 when the version is not current.
// DELETE hides a record and POST .../restore brings it back. A list takes
// filters, a sort and a cursor (see Query); include_deleted shows deleted
// records too. Every error is an RFC 9457 problem, the router's own included.
//
// ponytail: text fields cannot be sorted; there is no If-None-Match (304; never for a request with expand, whose ETag is the
// source record's version and does not cover _embedded, nor for a document with controls, which the rule's answer of now decides), and no way to erase a record for good (personal-data erasure needs
// one); each is added when a module needs it.
func Handler(rs []model.Resource, store model.Store, opts ...Option) (http.Handler, error) {
	if err := model.ValidateAll(rs); err != nil {
		return nil, err
	}
	o, err := newOptions(opts)
	if err != nil {
		return nil, err
	}
	rs = model.Link(rs)
	plurals := map[string]string{} // by name: the target of an edge is named by its resource's name
	for _, r := range rs {
		plurals[r.Name] = r.Plural
	}
	mux := http.NewServeMux()
	handlers := map[string]resourceHandler{}
	offers := func(resource string, rec model.Record) []model.Op {
		return handlers[resource].controlOps[offerKind(rec)] // recordDoc keeps the action a record cannot take out of the controls
	}
	byPlural := map[string]resourceHandler{}
	mux.HandleFunc("GET /healthz", healthz) // liveness: no store call, no actor, no policy; GET also answers HEAD
	for _, r := range rs {
		if !r.Routed() { //mutant:equivalent drop-cond operations(r) is nil for a resource with no route, so the loop would register no route or batch operation for it either way
			// no route and no batch operation; still a peer, so a hook's question reaches it
			continue
		}
		actionDocs := map[string][]map[string]any{}
		for _, m := range r.Actions {
			actionDocs[m.Name] = model.ActionDocs(r, plurals, m)
		}
		h := resourceHandler{r: r, ops: operations(r), store: store, files: o.files, base: o.basePath, plurals: plurals, createDocs: model.FieldDocs(r, plurals, model.CreateSchema(r)), replaceDocs: model.FieldDocs(r, plurals, model.ReplaceSchema(r)), actionDocs: actionDocs, searchDocs: searchDocs(r), params: map[string]model.Param{}, sorts: map[string]model.SortKey{}, handlers: handlers, outsideRead: o.outsideRead}
		for _, p := range model.FilterParams(r) {
			h.params[p.Name] = p
		}
		for _, k := range model.SortKeys(r) {
			h.sorts[k.Name] = k
			h.sortNames = append(h.sortNames, k.Name)
		}
		for i, op := range h.ops {
			ov, ok := o.overrides[op.ID]
			if ok != (op.Action != nil && op.Action.Served != nil) { // the row says what the route does, so the two come together
				return nil, fmt.Errorf("the operation %s has a handler of its own (%v), and its row says otherwise: model.Action.Served marks an action a route serves", op.ID, ok)
			}
			if ok {
				h.ops[i].override, h.ops[i].outside = ov.h, o.outsideOf[op.ID]
			}
		}
		h.offers, h.controlOps = offers, controlOps(h.ops)
		handlers[r.Name], byPlural[r.Plural] = h, h
		literal := map[string][]string{} // a path that is no {id}, beside the {id} routes, and its methods
		for _, op := range h.ops {       // the routes are the rows of the table
			serve, err := h.route(op)
			if err != nil {
				return nil, err
			}
			if op.override != nil {
				serve = h.override(op)
			}
			mux.HandleFunc(op.Method+" /"+r.Plural+op.Path, serve)
			if op.Path != "" && !strings.Contains(op.Path, "{") {
				literal[op.Path] = append(literal[op.Path], op.Method)
			}
		}
		for path, methods := range literal { // the methods of a record that it does not take are refused, not read as the id of a record
			allow := strings.Join(methods, ", ")
			for _, op := range operations(r) {
				if op.Path == "/{id}" && !slices.Contains(methods, op.Method) {
					mux.HandleFunc(op.Method+" /"+r.Plural+path, func(w http.ResponseWriter, req *http.Request) {
						w.Header().Set("Allow", allow)
						problem(w, http.StatusMethodNotAllowed, model.CodeMethodNotAllowed, "this path does not take "+req.Method)
					})
				}
			}
		}
	}
	mux.HandleFunc("POST /batch", batchHandler{resourceHandler{r: model.Resource{Name: "batch"}, store: store, base: o.basePath, outsideRead: o.outsideRead}, byPlural, o.outside}.batch)
	mux.HandleFunc("GET /{$}", entry(rs, o.basePath, o.pages, o.links))
	for pattern, p := range o.pages {
		mux.HandleFunc(pattern, p.h)
	}
	router := problemRouter(mux)
	reads := map[string]bool{} // by plural: the resources a visitor's get or list may reach (the table of each decides)
	for _, r := range rs {
		reads[r.Plural] = true
	}
	return RequestID(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// The one recovery of a request: a panic of the judge (core's own rule) or the store is a 500 problem and one log line, never a
		// reset connection. A panic inside a hook (its Reader and the judge it asks included) is recovered by the engine first: logged by
		// type, and the write is refused with a 422 hook_refused. The transaction it was in has been rolled back by then. The type of the panic is logged, never
		// its value, which may hold the app's data.
		defer func() {
			if p := recover(); p != nil {
				if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(p) // the server's own way to cut a response short
				}
				slog.ErrorContext(req.Context(), "z0: a request panicked", "method", req.Method, "path", req.URL.Path, "panic_type", fmt.Sprintf("%T", p))
				problem(w, http.StatusInternalServerError, model.CodeInternal, "internal error")
			}
		}()
		// The one check of the actor, before any rule or store: a NUL byte or invalid UTF-8 would fail every statement of
		// PostgreSQL, and the id is never altered to make it fit. The id is one id: the mark between the ids of a chain
		// would split it into two when it starts a run; a Via holds the mark on purpose, so only the id is checked for it.
		a := model.ActorFrom(req.Context())
		if bad := func(s string) bool { return !utf8.ValidString(s) || strings.ContainsRune(s, 0) }; bad(a.ID) || bad(a.Via) || strings.Contains(a.ID, model.ViaSep) {
			problem(w, http.StatusBadRequest, model.CodeInvalidHeader, "the actor of the request is not valid text (it holds a NUL byte, invalid UTF-8 or the mark of a chain)")
			return
		}
		if a.Anonymous && !visitorMay(w, req, reads) {
			return
		}
		ctx := model.Answering(req.Context())                           // the refusal of this request goes to core's caller that asked for it, never to a request made below it
		if cited := req.Header.Values(headerApproval); len(cited) > 0 { // the approval_request this request cites: a raw citation that binds nothing until approval.Cited (a write) or citing (a read) verifies it
			id := model.CanonicalID(strings.TrimSpace(cited[0]))
			if len(cited) > 1 || id == "" {
				problem(w, http.StatusBadRequest, model.CodeInvalidHeader, headerApproval+" must be one approval request id (a UUID)")
				return
			}
			ctx = model.Cite(ctx, id)
		}
		router.ServeHTTP(w, req.WithContext(model.WithAt(ctx))) // one instant for every rule and hook of the request
	}), o.trustID), nil
}

// RequestID gives every request that passes through h its id, on its context and in the X-Request-Id header of the answer: the one
// it already carries (an outer RequestID has set it, so that the answers of an authentication layer in front have it too), else a
// valid X-Request-Id of the request when trust, else a new one. The id is not altered once set.
func RequestID(h http.Handler, trust bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id := model.RequestIDFrom(req.Context())
		if id == "" {
			id = model.NewID()
			if given, ok := model.ClientID(req.Header.Get(headerRequestID)); ok && trust {
				id = given
			}
		}
		w.Header().Set(headerRequestID, id)
		h.ServeHTTP(w, req.WithContext(model.WithRequestID(req.Context(), id)))
	})
}

// problemRouter makes the answers the router gives on its own (404 for a path
// no resource has, 405 for a method it does not take) RFC 9457 problems too.
func problemRouter(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Add("Vary", "Accept") // the answer depends on it (z0 Hypermedia or plain JSON)
		h, pattern := mux.Handler(req)
		if pattern != "" {
			mux.ServeHTTP(w, req) // not h: only the mux sets the path values ({id})
			return
		}
		p := &statusProbe{header: w.Header()} // the router's own text answer is read for its status and Allow header, then dropped
		h.ServeHTTP(p, req)
		switch p.code {
		case http.StatusNotFound:
			w.Header().Del("X-Content-Type-Options")
			problem(w, p.code, model.CodeNoSuchPath, "no such path")
		case http.StatusMethodNotAllowed:
			w.Header().Del("X-Content-Type-Options")
			problem(w, p.code, model.CodeMethodNotAllowed, "this path does not take "+req.Method)
		default: // a redirect to the clean path
			w.WriteHeader(p.code)
		}
	})
}

type statusProbe struct {
	header http.Header
	code   int
}

func (p *statusProbe) Header() http.Header         { return p.header }
func (p *statusProbe) Write(b []byte) (int, error) { return len(b), nil }
func (p *statusProbe) WriteHeader(code int)        { p.code = code }

// id is the id of the request path in its canonical form, or "" when the path
// holds no UUID, which no record has.
func (h resourceHandler) id(req *http.Request) string { return model.CanonicalID(req.PathValue("id")) }

type resourceHandler struct {
	createDocs  []map[string]any            // the _fields of the list: the fields of a create body, made once
	replaceDocs []map[string]any            // the _fields of a record: the fields of a replace body
	actionDocs  map[string][]map[string]any // the fields of the control of each action, by its name
	searchDocs  []map[string]any            // the fields of its search control
	base        string                      // the base path option: what the proxy in front removed
	plurals     map[string]string           // the plural of every resource, by name, for the links of edges
	r           model.Resource
	store       model.Store
	files       *files                   // the storage and rows of the files, nil without WithFiles
	params      map[string]model.Param   // filter parameters by name
	sorts       map[string]model.SortKey // sort keys by name
	sortNames   []string
	batched     []model.Resource           // for /batch: the resource of each operation, to test a replayed result
	handlers    map[string]resourceHandler // every resource's handler by name, which draws the target an expand embeds
	offers      engine.Offers              // the write controls of a document, by the table of operations: what the probe asks the rule about
	ops         []operation                // the table of the resource, made once
	controlOps  [3][]model.Op              // the write operations of the table that a live record, a deleted one and the collection offer
	outsideRead approval.Outside           // WithOutsideRead: the read of the outbox row the create of an approval_request names, nil for none
}

func (h resourceHandler) list(w http.ResponseWriter, req *http.Request) {
	q, cursor, err := h.parseQuery(req)
	if err != nil {
		problem(w, http.StatusBadRequest, model.CodeInvalidQuery, err.Error())
		return
	}
	edges, err := h.expandEdges(req)
	if err != nil {
		problem(w, http.StatusBadRequest, model.CodeInvalidQuery, err.Error())
		return
	}
	limit := q.Limit
	q.Limit = limit + 1 // one extra says whether a next page exists
	recs, bound, emb, err := engine.ListExpand(req.Context(), h.store, h.r, q, cursor, edges, h.offersFor(req))
	if bad, ok := errors.AsType[*engine.InvalidCursor](err); ok {
		problem(w, http.StatusBadRequest, model.CodeInvalidQuery, bad.Error())
		return
	}
	if err != nil {
		h.fail(w, req, err)
		return
	}
	if recs == nil {
		recs = []model.Record{}
	}
	page := map[string]any{"items": recs}
	next := ""
	// what a record weighs in the cut includes the targets embedded in it, and the page ends before a record whose target the
	// store did not read: a page with expand is a prefix of the page without
	n := min(limit, model.PageLenOf(len(recs), func(i int) int { return model.RecordSize(recs[i]) + h.embeddedSize(recs[i], edges, emb) }))
	if edges != nil {
		n = min(n, emb.Rows)
	}
	if len(recs) > n {
		limit, recs = n, recs[:n]
		page["items"] = recs
		if next, err = model.EncodeCursor(q.SortField, q.Desc, bound, recs[limit-1]); err != nil {
			h.fail(w, req, err)
			return
		}
		page["next"] = next
	}
	self, first, nextHref := h.pageLinks(req, next)
	w.Header().Set("Link", linkHeader(first, nextHref))
	if wantsHyper(req) {
		replyDoc(w, http.StatusOK, h.collectionDoc(req, recs, edges, emb, self, first, nextHref))
		return
	}
	reply(w, http.StatusOK, page)
}

func (h resourceHandler) get(w http.ResponseWriter, req *http.Request) {
	edges, err := h.expandEdges(req)
	if err != nil {
		problem(w, http.StatusBadRequest, model.CodeInvalidQuery, err.Error())
		return
	}
	// a deleted record is a document too, which offers restore
	rec, ok, emb, err := engine.GetExpand(req.Context(), h.store, h.r, h.id(req), wantsHyper(req), edges, h.offersFor(req))
	switch {
	case err != nil:
		h.fail(w, req, err)
	case !ok:
		problem(w, http.StatusNotFound, model.CodeNotFound, model.TextNotFound)
	default:
		h.send(w, req, response{code: http.StatusOK, rec: rec, embedded: h.embedded(req, rec, edges, emb), denied: emb.Denied}, false)
	}
}

// run serves a write row of the table, for every write: If-Match when the row takes it, then the body its kind says, then the row's
// run in a transaction (write). A row is a handler by being a row.
func (h resourceHandler) run(op operation) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		var cond int64
		if op.Version {
			var ok bool
			if cond, ok = ifMatch(w, req); !ok {
				return
			}
		}
		var body model.Record
		var named engine.Names // a PUT's: the members the client sent, before the Defaults
		var shown any          // what the request asked for, with its Secret values cut, to tell the same request from another under one Idempotency-Key
		if op.Body != model.BodyNone {
			if op.Body == model.BodyAction && req.Header.Get("Content-Type") == "" && EmptyBody(req) { // an action with nothing to input is posted with no body, of any framing
				body = model.Record{}
			} else if b, ok := readObject(w, req, maxBody); !ok {
				return
			} else {
				body = b
			}
			var err error
			if named, err = engine.PrepareBody(h.r, op.Body, body); err != nil {
				if _, invalid := errors.AsType[*engine.Invalid](err); invalid || op.Body != model.BodyPatch && op.Body != model.BodyAction { // a patch is not checked here: another fault of Prepare is the server's to classify
					problemWith(w, http.StatusBadRequest, model.CodeInvalidRecord, err.Error(), map[string]any{"errors": errorItems(err, 0, "", "")})
				} else {
					h.fail(w, req, err)
				}
				return
			}
			shown = hideSecrets(h.r, body) // the members of an action are inputs, which are fields of the resource
		} else if op.Action != nil && !EmptyBody(req) { // an action with no Input takes no member: a body that names one is refused, not ignored
			extra, ok := readObject(w, req, maxBody)
			if !ok {
				return
			}
			if len(extra) > 0 {
				items := make([]map[string]any, 0, len(extra))
				for _, k := range slices.Sorted(maps.Keys(extra)) {
					items = append(items, map[string]any{"field": "/" + k, "code": model.CodeUnknownField, "detail": fmt.Sprintf("field %q is not an input of the action %q", k, op.Name)})
				}
				problemWith(w, http.StatusBadRequest, model.CodeInvalidRecord, "the action "+op.Name+" takes no body", map[string]any{"errors": items})
				return
			}
		}
		if op.Version { // another version under a used key is another request
			shown = []any{cond, shown}
		}
		if op.Op == model.OpCreate && h.r.Name == model.ResApprovalRequest { // the outbox row a request names is read now, never in the create's transaction
			req = req.WithContext(approval.Prefetch(req.Context(), h.r.Peers, body, h.outsideRead))
		}
		by := model.StampOf(req.Context())
		if _, digest := h.r.DigestField(); digest && (op.Op == model.OpCreate || engine.IsCoreMove(h.r, op.Name)) { // the one row that may show the value of a Digest field, once
			req = req.WithContext(model.WithHolder(req.Context(), new(model.Holder)))
		}
		h.write(w, req, op, shown, []batchOp{{r: h.r, row: op, id: h.id(req), body: body, cites: model.CitationFrom(req.Context())}}, func(ctx context.Context, tx model.Tx) (model.Record, bool, error) {
			return op.run(ctx, tx, h.r, h.id(req), body, named, by, cond)
		})
	}
}

// read serves a read-only row: its run in one snapshot, then its answer as it is.
func (h resourceHandler) read(w http.ResponseWriter, req *http.Request, op operation) {
	body, ok := readObject(w, req, maxBody)
	if !ok {
		return
	}
	var rec model.Record
	var found bool
	err := h.store.View(req.Context(), func(tx model.Tx) (err error) {
		rec, found, err = op.run(req.Context(), tx, h.r, h.id(req), body, nil, model.Stamp{}, 0) //mutant:equivalent const-swap a read row's run is engine.OpRead, which takes no names, stamp or If-Match
		return err
	})
	if err == nil && !found {
		err = model.ErrNotFound
	}
	if status, code, detail, known := problemFor(err); known && !errors.Is(err, model.ErrForbidden) {
		problem(w, status, code, detail)
		return
	}
	if err != nil {
		h.fail(w, req, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeBody(w, op.Success, "application/json", encode(rec))
}

// route is the handler of a row: its serve (a read-only row has both), or its run.
func (h resourceHandler) route(op operation) (http.HandlerFunc, error) {
	switch {
	case op.Read != nil:
		return h.citing(op, func(w http.ResponseWriter, req *http.Request) { op.serve(h, w, req) }), nil
	case op.run != nil:
		return h.run(op), nil
	case op.serve != nil && (op.Body == model.BodyFile || op.Result == model.ResultFile) && h.files == nil:
		return nil, fmt.Errorf("z0: %s has a File field, so the handler needs rest.WithFiles", h.r.Name)
	case op.serve != nil:
		return h.citing(op, func(w http.ResponseWriter, req *http.Request) { op.serve(h, w, req) }), nil
	}
	return nil, fmt.Errorf("z0: the operation %s of %s has no run and no serve", op.Name, h.r.Name)
}

// citing is serve for a row that approval.Cited does not wrap, with the header Approval-Request (already parsed into the context as a raw
// citation, which binds nothing) dealt with in one place. A get, a list and a read action may cite: the citation binds only after
// approval.Readable passes, and a read that fails it goes on citing nothing. Every other such row (an upload, a download) answers 400, so
// a citation can never fail open.
func (h resourceHandler) citing(op operation, serve http.HandlerFunc) http.HandlerFunc {
	file := op.Body == model.BodyFile || op.Result == model.ResultFile
	reads := op.Read != nil || !file && (op.Op == model.OpGet || op.Op == model.OpList)
	return func(w http.ResponseWriter, req *http.Request) {
		rid := model.CitationFrom(req.Context())
		switch {
		case rid == "":
		case !reads:
			problem(w, http.StatusBadRequest, model.CodeInvalidHeader, headerApproval+" is for a write, a get, a list or a read action: this route takes none")
			return
		default:
			if _, ok := h.r.Peers[model.ResApprovalRequest]; ok { // a read of the collection (id "") binds only a request with no record
				var bound bool
				cited := model.CitationFor(req.Context(), rid, h.r.Name, h.id(req))
				_ = h.store.View(req.Context(), func(tx model.Tx) error {
					cited.Operation, bound = approval.Readable(req.Context(), tx, h.r.Name, h.id(req), rid, model.ActorFrom(req.Context()))
					return nil
				})
				if bound {
					req = req.WithContext(model.Verified(req.Context(), cited))
				}
			}
		}
		serve(w, req)
	}
}

// write runs one change of the row op in a transaction and answers for it, with the row's success status. do may run more
// than once; it says which record the change made and whether there was one to
// change. shown is what the request asked for with its Secret values cut, so an Idempotency-Key can tell the same request from
// another: the stored fingerprint covers it (idem.go). A 204 has no body.
//
// With an Idempotency-Key, the key and the answer are read and kept in the same
// transaction as the change (see idem.go): a request whose key has an answer gets
// that answer and changes nothing.
func (h resourceHandler) write(w http.ResponseWriter, req *http.Request, op operation, shown any, ops []batchOp, do func(ctx context.Context, tx model.Tx) (model.Record, bool, error)) {
	key, ok := idemKey(w, req, op.Idempotent)
	if !ok {
		return
	}
	st := model.StampOf(req.Context()) // the instant of the request: a rerun after 40001 has the same window and the same At
	since := st.At.Add(-KeyTTL)
	owner := keyOwner(model.InternalFrom(req.Context()), st.By, st.Via)
	fp := fingerprint(req, shown)
	var res response
	var found, replayed bool
	err := h.routed(req.Context(), ops, func(tx model.Tx) error {
		found, replayed = false, false
		var names []string // the scopes the write asks of the rule, kept with its answer; each attempt of a retried write starts empty
		ctx := model.WithScopeNotes(req.Context(), &names)
		if key != "" {
			k, kept, err := tx.LoadKey(owner, key, since)
			if err != nil {
				return err
			}
			if kept {
				if !bytes.Equal(k.Fingerprint, fp) {
					return errKeyReused
				}
				var err error
				if res, err = decodeKept(k.Value); err != nil {
					return fmt.Errorf("z0: the answer kept under the key cannot be read: %w", err)
				}
				found, replayed = true, true
				return h.replayCheck(ctx, tx, &res, wantsHyper(req)) // a refusal is err, and the key stays
			}
		}
		if guard := fl.TxGuardFrom(req.Context()); guard != nil { // after the replay, never before: a kept answer needs no run; a refusal is never kept
			if err := guard(tx); errors.Is(err, fl.ErrRunNotRunning) {
				return &engine.HookRefusal{Msg: err.Error(), Errs: []model.FieldError{{Code: fl.FaultRunNotRunning, Detail: "the run of this token does not run: a send that meets it takes no effect"}}}
			} else if err != nil {
				return err
			}
		}
		rec, ok, err := do(ctx, tx)
		if err != nil || !ok {
			return err
		}
		found = true
		res = h.respond(req, op.Success, rec)
		res.scopes = names
		res.once = model.HolderFrom(req.Context()).Values() // the value of this attempt, for the answer of this request alone: encodeKept never reads it
		if key != "" {
			return tx.SaveKey(model.KeyRecord{Actor: owner, Key: key, Fingerprint: fp, Value: encodeKept(res), At: st.At}, since)
		}
		return nil
	})
	if errors.Is(err, errMixed) {
		problem(w, http.StatusBadRequest, model.CodeInvalidBatch, err.Error())
		return
	}
	if errors.Is(err, errChangedTarget) {
		problem(w, http.StatusConflict, model.CodeContention, err.Error())
		return
	}
	var dry *dryRun
	if errors.As(err, &dry) { // a dry run: the answer was made inside the transaction, which was rolled back; nothing after it reads the database
		h.send(w, req, response{code: http.StatusOK, rec: dry.answer, requestID: model.RequestIDFrom(req.Context())}, false)
		return
	}
	switch {
	case err != nil:
		h.refuse(w, req, err)
	case !found:
		problem(w, http.StatusNotFound, model.CodeNotFound, model.TextNotFound)
	default:
		res.denied = h.deniedAfterWrite(req, res)
		h.send(w, req, res, replayed)
	}
}

// refuse answers the error err of a write: its problem when it is one the client caused, else the server's own (fail).
func (h resourceHandler) refuse(w http.ResponseWriter, req *http.Request, err error) {
	status, code, detail, known := problemFor(err)
	if !known {
		h.fail(w, req, err)
		return
	}
	if status == http.StatusForbidden {
		h.forbidden(w, req, err)
		return
	}
	h.logRefusal(req, err)
	if code == model.CodeTimeout { // a write whose first try spent the retry budget (a lock wait, a slow rule): the operator reads the log, the client waits
		slog.WarnContext(req.Context(), "z0: write timed out", "resource", h.r.Name, "method", req.Method, "path", req.URL.Path)
		w.Header().Set("Retry-After", retryTimeout)
	}
	var extra map[string]any
	if items := errorItems(err, status, code, detail); items != nil {
		extra = map[string]any{"errors": items}
		if hook, ok := errors.AsType[*engine.HookRefusal](err); ok && len(hook.Errs) > 0 {
			extra["errors_truncated"] = hook.Truncated
		}
	}
	problemWith(w, status, code, detail, extra)
}

// Refuse answers err of a write that a module's route runs (core's outbox actions), as the routes of the resources and /batch answer it:
// resource is the route's resource in the log.
func Refuse(w http.ResponseWriter, req *http.Request, resource string, err error) {
	resourceHandler{r: model.Resource{Name: resource}}.refuse(w, req, err)
}

// oneHeader answers 400 when the request repeats the header name: two Content-Type or two If-Match
// lines may be read differently by a proxy and by z0, so neither is guessed at.
func oneHeader(w http.ResponseWriter, req *http.Request, name string) bool {
	if len(req.Header.Values(name)) > 1 {
		problem(w, http.StatusBadRequest, model.CodeInvalidHeader, name+" must not be repeated")
		return false
	}
	return true
}

// jsonBody says whether the request says its body is JSON. PATCH may also say
// it is a merge patch, which is what the spec documents for it.
func jsonBody(req *http.Request) bool {
	mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	return err == nil && (mt == "application/json" || req.Method == http.MethodPatch && mt == "application/merge-patch+json")
}

// EmptyBody says the request carries no body, whatever the framing: no Content-Length, a length of 0, or a chunked body that ends at once.
// A body of unknown length is read one byte ahead, and that byte is put back for the read that follows.
func EmptyBody(req *http.Request) bool {
	if req.Body == nil || req.Body == http.NoBody || req.ContentLength == 0 {
		return true
	}
	if req.ContentLength > 0 {
		return false
	}
	br := bufio.NewReader(req.Body)
	_, err := br.Peek(1)
	req.Body = struct {
		io.Reader
		io.Closer
	}{br, req.Body}
	return errors.Is(err, io.EOF)
}

// readObject reads the request body as one JSON object of at most limit bytes (413 beyond); it answers 400 or 415 itself on failure.
func readObject(w http.ResponseWriter, req *http.Request, limit int64) (model.Record, bool) {
	if !oneHeader(w, req, "Content-Type") {
		return nil, false
	}
	if !jsonBody(req) {
		refuseBody(w, http.StatusUnsupportedMediaType, model.CodeUnsupportedMedia, "Content-Type must be application/json (application/merge-patch+json also for PATCH)", nil)
		return nil, false
	}
	dec := jsontext.NewDecoder(http.MaxBytesReader(w, req.Body, limit))
	var rec model.Record
	err := model.Decode(dec, &rec)
	if err == nil && rec != nil { // null decodes to a nil map
		if _, err = dec.ReadToken(); errors.Is(err, io.EOF) {
			return rec, true
		}
		if _, ok := errors.AsType[*http.MaxBytesError](err); !ok { // white space past the cap is past the cap: 413 below
			refuseBody(w, http.StatusBadRequest, model.CodeInvalidBody, "body must be one JSON object and nothing after it", nil)
			return nil, false
		}
	}
	if e, ok := errors.AsType[*http.MaxBytesError](err); ok { // e.Limit: a handler may hold the body to less than limit
		refuseBody(w, http.StatusRequestEntityTooLarge, model.CodeBodyTooLarge, fmt.Sprintf("body is larger than %d bytes", e.Limit), nil)
		return nil, false
	}
	refuseBody(w, http.StatusBadRequest, model.CodeInvalidBody, syntaxDetail(err), nil)
	return nil, false
}

// syntaxDetail says which rule of JSON (RFC 8259, with the names and UTF-8 of RFC 7493) a body broke and where, by JSON
// Pointer; a body that is valid JSON but not an object is told so.
func syntaxDetail(err error) string {
	var se *jsontext.SyntacticError
	if !errors.As(err, &se) {
		return "body must be a JSON object"
	}
	detail := "body is not valid JSON: " + se.Err.Error()
	if errors.Is(se.Err, jsontext.ErrDuplicateName) {
		detail = fmt.Sprintf("body is not valid JSON: %s %q", se.Err, se.JSONPointer.LastToken())
	}
	detail = quoted.ReplaceAllString(detail, "") // jsontext quotes a snippet of the body after the fault; it is not echoed
	detail = strings.Join(strings.Fields(detail), " ")
	if se.JSONPointer != "" {
		detail += " within " + string(se.JSONPointer)
	}
	return detail
}

// quoted matches a back-quoted snippet of the client's body in the text of a syntax error.
var quoted = regexp.MustCompile("`[^`]*`")

// ifMatch reads the If-Match header into a Store condition: a validator that can
// never match (a weak one, or one z0 did not issue) is -1. It answers 428 itself
// when there is none or it is * (a write must name the version it changes), and
// 400 when the header cannot be used.
// ponytail: one entity-tag only, a list of them is refused; accept a list when a client sends one.
func ifMatch(w http.ResponseWriter, req *http.Request) (int64, bool) {
	if !oneHeader(w, req, "If-Match") {
		return 0, false
	}
	h := strings.TrimSpace(req.Header.Get("If-Match"))
	switch {
	case h == "" || h == "*":
		problem(w, http.StatusPreconditionRequired, model.CodePreconditionRequired, `a write names the version it read, and no option turns this off: read the record, send its ETag as If-Match (* is not accepted)`)
		return 0, false
	case strings.Contains(h, ","):
		problem(w, http.StatusBadRequest, model.CodeInvalidHeader, "If-Match takes one entity-tag or *")
		return 0, false
	case strings.HasPrefix(h, `W/"`):
		return -1, true // a weak validator never matches a strong comparison
	case len(h) < 2 || h[0] != '"' || h[len(h)-1] != '"':
		problem(w, http.StatusBadRequest, model.CodeInvalidHeader, "If-Match must be a quoted entity-tag or *")
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSuffix(h[1:len(h)-1], ".z0"), 10, 64) // either representation's tag names the version
	if err != nil || n < 1 {
		return -1, true
	}
	return n, true
}

func reply(w http.ResponseWriter, code int, v any) { writeBody(w, code, "application/json", encode(v)) }

// encode is v as JSON and a newline; a Record holds only JSON values, so it cannot fail.
func encode(v any) []byte {
	b, _ := json.Marshal(v)
	return append(b, '\n')
}

// writeBody is the one place an answer with a body gets its Content-Type and Cache-Control, and is
// written: a record is revalidated with its ETag, and no shared cache keeps a record or an error.
// A write that fails is a client that left. Headers such as ETag are set before the call.
func writeBody(w http.ResponseWriter, code int, ctype string, body []byte) {
	if body != nil {
		w.Header().Set("Content-Type", ctype)
		if w.Header().Get("Cache-Control") == "" {
			w.Header().Set("Cache-Control", "private, no-cache")
		}
	}
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// fail answers 500 and logs the error; the client learns nothing of it. A read or an upload that timed out is 503 timeout. The log
// line has the resource, method and path, never the body or the query string,
// which may hold personal data.
// ponytail: the logger is slog.Default; add a Handler option when a caller needs another.
func (h resourceHandler) fail(w http.ResponseWriter, req *http.Request, err error) {
	if errors.Is(err, model.ErrForbidden) {
		h.forbidden(w, req, err)
		return
	}
	if a, ok := errors.AsType[*model.Answer](err); ok { // a read-only operation's own answer, or an override's (a /batch item's: with its index)
		extra := maps.Clone(a.Members)
		if items := errorItems(err, a.Status, a.Code, a.Detail); items != nil {
			if extra == nil {
				extra = map[string]any{}
			}
			extra["errors"] = items
		}
		problemWith(w, a.Status, a.Code, a.Detail, extra)
		return
	}
	if many, ok := errors.AsType[*model.TooManyParameters](err); ok { // the Store counted before it sent: the client's filter and the rule's scope together are too wide
		problem(w, http.StatusUnprocessableEntity, model.CodeTooManyParameters, fmt.Sprintf("the read binds %d values, more than the %d one statement takes: narrow the lists of the filter", many.N, model.MaxParameters))
		return
	}
	if errors.Is(err, model.ErrTimeout) { // the database cancelled it: the client may try again, and the operator reads the log
		slog.WarnContext(req.Context(), "z0: timed out", "resource", h.r.Name, "method", req.Method, "path", req.URL.Path)
		w.Header().Set("Retry-After", retryTimeout) // a read slow by its data is as slow at once: a later try, not the next second
		problem(w, http.StatusServiceUnavailable, model.CodeTimeout, "the request took longer than the server allows; ask for less, or try again later")
		return
	}
	if _, ok := errors.AsType[*engine.MatchFailed](err); !ok && !errors.Is(err, context.Canceled) { // a Match failure is logged once, by the engine; a cancel: the client went away, nothing to look into
		slog.ErrorContext(req.Context(), "z0: store error",
			"resource", h.r.Name, "method", req.Method, "path", req.URL.Path, "error", err)
	}
	problem(w, http.StatusInternalServerError, model.CodeInternal, "internal error")
}

// logRefusal logs at error level a refusal that a rule's own error caused (never a plain no), and the client learns nothing of it;
// and, at info level, one line for a refusal that says why (z0.Refuse).
func (h resourceHandler) logRefusal(req *http.Request, err error) {
	ref, ok := errors.AsType[*model.Refusal](err)
	if ok && ref.Why != nil {
		slog.InfoContext(req.Context(), "z0: refused", "resource", ref.Resource, "method", req.Method, "path", req.URL.Path,
			"request_id", model.RequestIDFrom(req.Context()), "decision", ref.Why.Table, "row", ref.Why.Row, "code", ref.Why.Code, "version_id", ref.Why.Version)
	}
	if ok && ref.Asker != "" { // for whoever wrote that code, or the flow: the caller may be neither
		slog.WarnContext(req.Context(), "z0: refused a write that no request from outside asked for", "method", req.Method, "path", req.URL.Path, "error", ref)
	}
	if ok && ref.Cause != nil {
		slog.ErrorContext(req.Context(), "z0: policy error",
			"resource", ref.Resource, "method", req.Method, "path", req.URL.Path, "error", ref.Cause)
	}
}

// healthz answers that the process serves. It never touches the store: a probe that pinged the database would restart every replica
// during a database blip. Readiness is the check of the database at start.
func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// visitorMay is the gate of a request with no token (WithAnonymous), before the router, a body or the store: only a get or a list of a
// resource passes (the table of the resource decides which records). Everything else, a path that no resource has too, answers 401, so a visitor learns
// nothing from the difference. A visitor's include_deleted and Idempotency-Key are refused with 400. It answers and returns false
// when the request does not pass.
func visitorMay(w http.ResponseWriter, req *http.Request, reads map[string]bool) bool {
	plural, id, more := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
	if i := strings.IndexByte(id, '/'); i > 0 && more { // /{id}/{field}/download or /open: the file of a record follows the get of the record
		if parts := strings.Split(id, "/"); len(parts) == 3 && parts[1] != "" && (parts[2] == "download" || parts[2] == "open") {
			id = id[:i]
		}
	}
	if (req.Method != http.MethodGet && req.Method != http.MethodHead) || strings.Contains(id, "/") || (more && id == "") ||
		!reads[plural] {
		Unauthenticated(w, req)
		return false
	}
	if req.URL.Query().Has("include_deleted") {
		problem(w, http.StatusBadRequest, model.CodeInvalidQuery, "include_deleted is not offered without a token")
		return false
	}
	if len(req.Header.Values("Idempotency-Key")) > 0 {
		problem(w, http.StatusBadRequest, model.CodeInvalidHeader, "Idempotency-Key is not offered without a token")
		return false
	}
	return true
}

// keyOwner is the owner a key is kept under. A client is its actor and its Via, so an agent and the person it acts for do not share a
// key (the ViaSep is in no actor, so no two owners are one). The engine's own write through the api of handler is a name that no client
// can have, the one with no actor included, with the actor and the Via it acts for, as a client's. An actor is any text (an authenticator may give one that starts with \x1f), so an actor that
// starts with the separator is escaped by a prefix of its own: the two sets cannot meet, and no actor is refused.
func keyOwner(handler, by, via string) string {
	switch {
	case handler != "":
		return "\x1fz0:internal:" + handler + ":" + by + model.ViaSep + via
	case strings.HasPrefix(by, "\x1f"):
		by = "\x1fz0:client:" + by
	}
	return by + model.ViaSep + via
}
