// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package rest serves the resources over HTTP: the handlers, the OpenAPI document, the hypermedia documents, the problems of RFC
// 9457, idempotency keys, batches and the guard of the request.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"

	"github.com/agentum-cloud/z0/internal/engine"
)

// stampOf is the time and the actor that a write of req is stamped with.
func stampOf(req *http.Request) model.Stamp {
	return model.Stamp{At: model.AtFrom(req.Context()), By: model.ActorFrom(req.Context()).ID}
}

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
	offers := func(resource string, rec model.Record) []model.Action {
		return handlers[resource].controlOps[offerKind(rec)]
	}
	byPlural := map[string]model.Resource{}
	for _, r := range rs {
		byPlural[r.Plural] = r
	}
	mux.HandleFunc("GET /healthz", healthz) // liveness: no store call, no actor, no policy; GET also answers HEAD
	mux.HandleFunc("POST /batch", batchHandler{resourceHandler{r: model.Resource{Name: "batch"}, store: store, base: o.basePath}, byPlural}.batch)
	for _, r := range rs {
		h := resourceHandler{r: r, store: store, base: o.basePath, plurals: plurals, fieldDocs: fieldDocs(r, plurals), searchDocs: searchDocs(r), params: map[string]model.Param{}, sorts: map[string]model.SortKey{}, handlers: handlers}
		for _, p := range model.FilterParams(r) {
			h.params[p.Name] = p
		}
		for _, k := range model.SortKeys(r) {
			h.sorts[k.Name] = k
			h.sortNames = append(h.sortNames, k.Name)
		}
		h.offers, h.controlOps = offers, controlOps(r)
		handlers[r.Name] = h
		handle := map[string]http.HandlerFunc{"list": h.list, "create": h.create, "get": h.get, "update": h.update,
			"patch": h.patch, "delete": h.delete, "restore": h.restore}
		literal := map[string][]string{}   // a path that is no {id}, beside the {id} routes, and its methods
		for _, op := range operations(r) { // the routes are the rows of the table
			mux.HandleFunc(op.Method+" /"+r.Plural+op.Path, handle[op.Name])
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
						problem(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "this path does not take "+req.Method)
					})
				}
			}
		}
	}
	mux.HandleFunc("GET /{$}", entry(rs, o.basePath, o.pages))
	for pattern, p := range o.pages {
		mux.HandleFunc(pattern, p.h)
	}
	router := problemRouter(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// The one check of the actor, before any rule or store: a NUL byte or invalid UTF-8 would fail every statement of
		// PostgreSQL (and pass the memory store), and the id is never altered to make it fit.
		if id := model.ActorFrom(req.Context()).ID; !utf8.ValidString(id) || strings.ContainsRune(id, 0) {
			problem(w, http.StatusBadRequest, codeInvalidHeader, "the actor of the request is not valid text (it holds a NUL byte or invalid UTF-8)")
			return
		}
		router.ServeHTTP(w, req.WithContext(model.WithAt(req.Context()))) // one instant for every rule and hook of the request
	}), nil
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
			problem(w, p.code, codeNoSuchPath, "no such path")
		case http.StatusMethodNotAllowed:
			w.Header().Del("X-Content-Type-Options")
			problem(w, p.code, codeMethodNotAllowed, "this path does not take "+req.Method)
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
// holds no UUID, which no record has. Both Stores see the same text.
func (h resourceHandler) id(req *http.Request) string { return model.CanonicalID(req.PathValue("id")) }

type resourceHandler struct {
	fieldDocs  []map[string]any  // the _fields of the resource, made once
	searchDocs []map[string]any  // the fields of its search control
	base       string            // the base path option: what the proxy in front removed
	plurals    map[string]string // the plural of every resource, by name, for the links of edges
	r          model.Resource
	store      model.Store
	params     map[string]model.Param   // filter parameters by name
	sorts      map[string]model.SortKey // sort keys by name
	sortNames  []string
	batched    []model.Resource           // for /batch: the resource of each operation, to test a replayed result
	handlers   map[string]resourceHandler // every resource's handler by name, which draws the target an expand embeds
	offers     engine.Offers              // the write controls of a document, by the table of operations: what the probe asks the rule about
	controlOps [3][]model.Action          // the write operations of the table that a live record, a deleted one and the collection offer
}

func (h resourceHandler) list(w http.ResponseWriter, req *http.Request) {
	q, cursor, err := h.parseQuery(req)
	if err != nil {
		problem(w, http.StatusBadRequest, codeInvalidQuery, err.Error())
		return
	}
	edges, err := h.expandEdges(req)
	if err != nil {
		problem(w, http.StatusBadRequest, codeInvalidQuery, err.Error())
		return
	}
	limit := q.Limit
	q.Limit = limit + 1 // one extra says whether a next page exists
	recs, bound, emb, err := engine.ListExpand(req.Context(), h.store, h.r, q, cursor, edges, h.offersFor(req))
	if bad, ok := errors.AsType[*engine.InvalidCursor](err); ok {
		problem(w, http.StatusBadRequest, codeInvalidQuery, bad.Error())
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
		next = model.EncodeCursor(q.SortField, q.Desc, bound, recs[limit-1])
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
		problem(w, http.StatusBadRequest, codeInvalidQuery, err.Error())
		return
	}
	// a deleted record is a document too, which offers restore
	rec, ok, emb, err := engine.GetExpand(req.Context(), h.store, h.r, h.id(req), wantsHyper(req), edges, h.offersFor(req))
	switch {
	case err != nil:
		h.fail(w, req, err)
	case !ok:
		problem(w, http.StatusNotFound, codeNotFound, textNotFound)
	default:
		h.send(w, req, response{code: http.StatusOK, rec: rec, embedded: h.embedded(req, rec, edges, emb), denied: emb.Denied}, false)
	}
}

func (h resourceHandler) create(w http.ResponseWriter, req *http.Request) {
	rec, ok := h.body(w, req, true)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusCreated, rec, func(tx model.Tx) (model.Record, bool, error) {
		rec, err := engine.OpCreate(req.Context(), tx, h.r, rec, by)
		return rec, true, err
	})
}

func (h resourceHandler) update(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	rec, ok := h.body(w, req, false)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusOK, rec, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpUpdate(req.Context(), tx, h.r, h.id(req), rec, by, cond)
	})
}

// patch applies a JSON Merge Patch (RFC 7396): a present field is set, null
// removes it, an absent one is kept, an object is merged. The merged record
// must pass check, so a required field cannot be removed. The read, the merge
// and the write are one transaction, so a patch made at the same time as
// another is made again on the result of it, not on a stale copy.
func (h resourceHandler) patch(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	patch, ok := h.decode(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusOK, patch, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpPatch(req.Context(), tx, h.r, h.id(req), patch, by, cond)
	})
}

func (h resourceHandler) restore(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusOK, nil, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpRestore(req.Context(), tx, h.r, h.id(req), by, cond)
	})
}

func (h resourceHandler) delete(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusNoContent, nil, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpDelete(req.Context(), tx, h.r, h.id(req), by, cond)
	})
}

// write runs one change in a transaction and answers for it. do may run more
// than once; it says which record the change made and whether there was one to
// change. payload is what the request asked for, so an Idempotency-Key can tell
// the same request from another. A 204 has no body.
//
// With an Idempotency-Key, the key and the answer are read and kept in the same
// transaction as the change (see idem.go): a request whose key has an answer gets
// that answer and changes nothing.
func (h resourceHandler) write(w http.ResponseWriter, req *http.Request, code int, payload any, do func(tx model.Tx) (model.Record, bool, error)) {
	key, ok := idemKey(w, req)
	if !ok {
		return
	}
	st := stampOf(req) // the instant of the request: a rerun after 40001 has the same window and the same At
	by, since := st.By, st.At.Add(-KeyTTL)
	fp := fingerprint(req, payload)
	var res response
	var found, replayed bool
	err := h.store.Do(req.Context(), func(tx model.Tx) error {
		found, replayed = false, false
		if key != "" {
			k, kept, err := tx.LoadKey(by, key, since)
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
				if visible, err := h.replayable(req.Context(), tx, res); err != nil || !visible {
					found = false // not found, as a GET of an absent id; a refusal is err; the key stays either way
					return err
				}
				return nil
			}
		}
		rec, ok, err := do(tx)
		if err != nil || !ok {
			return err
		}
		found = true
		res = h.respond(req, code, rec)
		if key != "" {
			return tx.SaveKey(model.KeyRecord{Actor: by, Key: key, Fingerprint: fp, Value: encodeKept(res), At: st.At}, since)
		}
		return nil
	})
	if status, code, detail, known := problemFor(err); known {
		if status == http.StatusForbidden {
			h.forbidden(w, req, err)
			return
		}
		h.logRefusal(req, err)
		var extra map[string]any
		if items := errorItems(err, status, code, detail); items != nil {
			extra = map[string]any{"errors": items}
		}
		problemWith(w, status, code, detail, extra)
		return
	}
	switch {
	case err != nil:
		h.fail(w, req, err)
	case !found:
		problem(w, http.StatusNotFound, codeNotFound, textNotFound)
	default:
		res.denied = h.deniedAfterWrite(req, res)
		h.send(w, req, res, replayed)
	}
}

// oneHeader answers 400 when the request repeats the header name: two Content-Type or two If-Match
// lines may be read differently by a proxy and by z0, so neither is guessed at.
func oneHeader(w http.ResponseWriter, req *http.Request, name string) bool {
	if len(req.Header.Values(name)) > 1 {
		problem(w, http.StatusBadRequest, codeInvalidHeader, name+" must not be repeated")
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

// decode reads the request body as a record for a PATCH: the object of readObject,
// prepared by engine.Prepare (the checks wait until it is merged).
func (h resourceHandler) decode(w http.ResponseWriter, req *http.Request) (model.Record, bool) {
	rec, ok := readObject(w, req)
	if !ok {
		return nil, false
	}
	if err := engine.Prepare(h.r, rec, true); err != nil { // a patch is never checked here
		h.fail(w, req, err)
		return nil, false
	}
	return rec, true
}

// readObject reads the request body as one JSON object; it answers 400 or 415 itself on failure.
func readObject(w http.ResponseWriter, req *http.Request) (model.Record, bool) {
	if !oneHeader(w, req, "Content-Type") {
		return nil, false
	}
	if !jsonBody(req) {
		problem(w, http.StatusUnsupportedMediaType, codeUnsupportedMedia, "Content-Type must be application/json (application/merge-patch+json also for PATCH)")
		return nil, false
	}
	dec := jsontext.NewDecoder(http.MaxBytesReader(w, req.Body, maxBody))
	var rec model.Record
	if err := model.Decode(dec, &rec); err != nil || rec == nil { // null decodes to a nil map
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			problem(w, http.StatusRequestEntityTooLarge, codeBodyTooLarge, fmt.Sprintf("body is larger than %d bytes", maxBody))
			return nil, false
		}
		problem(w, http.StatusBadRequest, codeInvalidBody, syntaxDetail(err))
		return nil, false
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		problem(w, http.StatusBadRequest, codeInvalidBody, "body must be one JSON object and nothing after it")
		return nil, false
	}
	return rec, true
}

// syntaxDetail says which rule of JSON (RFC 8259, with the names and UTF-8 of RFC 7493) a body broke and where, by JSON
// Pointer; a body that is valid JSON but not an object is told so.
func syntaxDetail(err error) string {
	var se *jsontext.SyntacticError
	if !errors.As(err, &se) {
		return "body must be a JSON object"
	}
	detail := "body is not valid JSON: " + se.Err.Error()
	if se.Err == jsontext.ErrDuplicateName {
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

// body reads a body that must be a whole record: engine.Prepare, defaults and check included.
func (h resourceHandler) body(w http.ResponseWriter, req *http.Request, create bool) (model.Record, bool) {
	rec, ok := readObject(w, req)
	if !ok {
		return nil, false
	}
	var err error
	if create { // a create may choose its id
		err = engine.PrepareCreate(h.r, rec)
	} else {
		err = engine.PrepareReplace(h.r, rec)
	}
	if err != nil {
		problemWith(w, http.StatusBadRequest, codeInvalidRecord, err.Error(), map[string]any{"errors": errorItems(err, 0, "", "")})
		return nil, false
	}
	return rec, true
}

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
		problem(w, http.StatusPreconditionRequired, codePreconditionNeeded, `a write needs If-Match with the ETag of the record (read it first; * is not accepted)`)
		return 0, false
	case strings.Contains(h, ","):
		problem(w, http.StatusBadRequest, codeInvalidHeader, "If-Match takes one entity-tag or *")
		return 0, false
	case strings.HasPrefix(h, `W/"`):
		return -1, true // a weak validator never matches a strong comparison
	case len(h) < 2 || h[0] != '"' || h[len(h)-1] != '"':
		problem(w, http.StatusBadRequest, codeInvalidHeader, "If-Match must be a quoted entity-tag or *")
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

// fail answers 500 and logs the error; the client learns nothing of it. The log
// line has the resource, method and path, never the body or the query string,
// which may hold personal data.
// ponytail: the logger is slog.Default; add a Handler option when a caller needs another.
func (h resourceHandler) fail(w http.ResponseWriter, req *http.Request, err error) {
	if errors.Is(err, model.ErrForbidden) {
		h.forbidden(w, req, err)
		return
	}
	if !errors.Is(err, context.Canceled) { // the client went away, nothing to look into
		slog.ErrorContext(req.Context(), "z0: store error",
			"resource", h.r.Name, "method", req.Method, "path", req.URL.Path, "error", err)
	}
	problem(w, http.StatusInternalServerError, codeInternal, "internal error")
}

// logRefusal logs at error level a refusal that a rule's own error caused (never a plain no); the client learns nothing of it.
func (h resourceHandler) logRefusal(req *http.Request, err error) {
	if ref, ok := errors.AsType[*model.Refusal](err); ok && ref.Cause != nil {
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
