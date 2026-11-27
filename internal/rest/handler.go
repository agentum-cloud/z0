// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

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
	"time"

	"github.com/agentum-cloud/z0/internal/model"

	"github.com/agentum-cloud/z0/internal/engine"
)

// stampOf is the time and the actor that a write of req is stamped with.
func stampOf(req *http.Request) model.Stamp {
	return model.Stamp{At: time.Now(), By: model.ActorFrom(req.Context()).ID}
}

const (
	maxBody      = 1 << 20
	defaultLimit = 50
	maxLimit     = 200
)

// Handler serves the CRUD routes of rs over store, matching OpenAPI(rs).
//
// Every record answer carries ETag, the record's version; PUT, PATCH, DELETE
// and restore need If-Match (RFC 9110): 428 when it is missing or *, 412 when the version is not current.
// DELETE hides a record and POST .../restore brings it back. A list takes
// filters, a sort and a cursor (see Query); include_deleted shows deleted
// records too. Every error is an RFC 9457 problem, the router's own included.
//
// ponytail: include_deleted is open to every caller until there is
// authorization; text fields cannot be sorted, and there is no in, contains or null filter; no auth, no
// If-None-Match (304), and no way to erase a
// record for good (personal-data erasure needs one); each is added when a
// module needs it.
func Handler(rs []model.Resource, store model.Store, opts ...Option) (http.Handler, error) {
	if err := model.ValidateAll(rs); err != nil {
		return nil, err
	}
	o, err := newOptions(opts)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	for _, r := range rs {
		h := resourceHandler{r: r, store: store, base: o.basePath, fieldDocs: fieldDocs(r), searchDocs: searchDocs(r), params: map[string]model.Param{}, sorts: map[string]model.SortKey{}}
		for _, p := range model.FilterParams(r) {
			h.params[p.Name] = p
		}
		for _, k := range model.SortKeys(r) {
			h.sorts[k.Name] = k
			h.sortNames = append(h.sortNames, k.Name)
		}
		handle := map[string]http.HandlerFunc{"list": h.list, "create": h.create, "get": h.get, "update": h.update,
			"patch": h.patch, "delete": h.delete, "restore": h.restore, "batch": h.batch}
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
	return problemRouter(mux), nil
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
	fieldDocs  []map[string]any // the _fields of the resource, made once
	searchDocs []map[string]any // the fields of its search control
	base       string           // the base path option: what the proxy in front removed
	r          model.Resource
	store      model.Store
	params     map[string]model.Param   // filter parameters by name
	sorts      map[string]model.SortKey // sort keys by name
	sortNames  []string
}

func (h resourceHandler) list(w http.ResponseWriter, req *http.Request) {
	q, err := h.parseQuery(req)
	if err != nil {
		problem(w, http.StatusBadRequest, codeInvalidQuery, err.Error())
		return
	}
	limit := q.Limit
	q.Limit = limit + 1 // one extra says whether a next page exists
	var recs []model.Record
	err = h.store.View(req.Context(), func(tx model.Tx) (err error) {
		recs, err = tx.List(h.r.Name, q)
		return
	})
	if err != nil {
		h.fail(w, req, err)
		return
	}
	if recs == nil {
		recs = []model.Record{}
	}
	page := map[string]any{"items": recs}
	next := ""
	if len(recs) > limit {
		recs = recs[:limit]
		page["items"] = recs
		next = model.EncodeCursor(q.SortField, q.Desc, recs[limit-1])
		page["next"] = next
	}
	self, first, nextHref := h.pageLinks(req, next)
	w.Header().Set("Link", linkHeader(first, nextHref))
	if wantsHyper(req) {
		replyDoc(w, http.StatusOK, h.collectionDoc(req, recs, self, first, nextHref))
		return
	}
	reply(w, http.StatusOK, page)
}

func (h resourceHandler) get(w http.ResponseWriter, req *http.Request) {
	var rec model.Record
	var ok bool
	err := h.store.View(req.Context(), func(tx model.Tx) (err error) {
		if wantsHyper(req) { // a deleted record is a document too, which offers restore
			rec, ok, err = tx.Get(h.r.Name, h.id(req))
		} else {
			rec, ok, err = engine.GetLive(tx, h.r.Name, h.id(req))
		}
		return
	})
	switch {
	case err != nil:
		h.fail(w, req, err)
	case !ok:
		problem(w, http.StatusNotFound, codeNotFound, "not found")
	default:
		h.send(w, req, response{code: http.StatusOK, rec: rec}, false)
	}
}

func (h resourceHandler) create(w http.ResponseWriter, req *http.Request) {
	rec, ok := h.body(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusCreated, rec, func(tx model.Tx) (model.Record, bool, error) {
		rec, err := engine.OpCreate(tx, h.r.Name, rec, by)
		return rec, true, err
	})
}

func (h resourceHandler) update(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	rec, ok := h.body(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusOK, rec, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpReplace(tx, h.r.Name, h.id(req), rec, by, cond)
	})
}

// patch applies a JSON Merge Patch (RFC 7396): a present field is set, null
// removes it, an absent one is kept, an object is merged. The merged record
// must pass check, so a required field cannot be removed. The read, the merge
// and the write are one transaction, so a patch made at the same time as
// another is made again on the result of it, not on a stale copy.
func (h resourceHandler) patch(w http.ResponseWriter, req *http.Request) {
	patch, ok := h.decode(w, req)
	if !ok {
		return
	}
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusOK, patch, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpPatch(tx, h.r.Name, h.id(req), patch, h.check, by, cond)
	})
}

func (h resourceHandler) restore(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusOK, nil, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpRestore(tx, h.r.Name, h.id(req), by, cond)
	})
}

func (h resourceHandler) delete(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusNoContent, nil, func(tx model.Tx) (model.Record, bool, error) {
		return engine.OpDelete(tx, h.r.Name, h.id(req), by, cond)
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
	by := stampOf(req).By
	fp := fingerprint(req, payload)
	var res response
	var found, replayed bool
	err := h.store.Do(req.Context(), func(tx model.Tx) error {
		found, replayed = false, false
		since := time.Now().Add(-keyTTL)
		if key != "" {
			k, kept, err := tx.LoadKey(by, key, since)
			if err != nil {
				return err
			}
			if kept {
				if !bytes.Equal(k.Fingerprint, fp) {
					return errKeyReused
				}
				var kept model.Record
				if err := model.Unmarshal(k.Body, &kept); err != nil {
					return fmt.Errorf("z0: the answer kept under the key cannot be read: %w", err)
				}
				res, found, replayed = response{code: k.Status, location: k.Location, rec: kept}, true, true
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
			etag := ""
			if rec["version"] != nil {
				etag = etagOf(model.Version(rec), false)
			}
			return tx.SaveKey(model.KeyRecord{Actor: by, Key: key, Fingerprint: fp, Status: res.code, ETag: etag,
				Location: res.location, Body: plainBody(rec), At: time.Now()}, since)
		}
		return nil
	})
	if status, code, detail, known := problemFor(err); known {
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
		problem(w, http.StatusNotFound, codeNotFound, "not found")
	default:
		h.send(w, req, res, replayed)
	}
}

// jsonBody says whether the request says its body is JSON. PATCH may also say
// it is a merge patch, which is what the spec documents for it.
func jsonBody(req *http.Request) bool {
	mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	return err == nil && (mt == "application/json" || req.Method == http.MethodPatch && mt == "application/merge-patch+json")
}

// decode reads the request body as a record: the object of readObject without
// the system fields, which are read-only, and with its values in canonical form.
func (h resourceHandler) decode(w http.ResponseWriter, req *http.Request) (model.Record, bool) {
	rec, ok := readObject(w, req)
	if !ok {
		return nil, false
	}
	model.StripSystem(rec) // read-only, set by the store
	h.normalize(rec)
	return rec, true
}

// readObject reads the request body as one JSON object; it answers 400 or 415 itself on failure.
func readObject(w http.ResponseWriter, req *http.Request) (model.Record, bool) {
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

// normalize puts the values of rec in their canonical form (see typeInfo).
func (h resourceHandler) normalize(rec model.Record) {
	for _, f := range h.r.Fields {
		if n := model.Types[f.Type].Normalize; n != nil {
			if s, ok := rec[f.Name].(string); ok {
				rec[f.Name] = n(s)
			}
		}
	}
}

// defaults gives every field that has a Default and no value (or null) its Default.
func (h resourceHandler) defaults(rec model.Record) {
	for _, f := range h.r.Fields {
		if f.Default != nil && rec[f.Name] == nil {
			rec[f.Name] = model.DefaultValue(f)
		}
	}
}

// body is decode plus defaults and check, for a body that must be a whole record.
func (h resourceHandler) body(w http.ResponseWriter, req *http.Request) (model.Record, bool) {
	rec, ok := h.decode(w, req)
	if !ok {
		return nil, false
	}
	h.defaults(rec)
	if err := h.check(rec); err != nil {
		problemWith(w, http.StatusBadRequest, codeInvalidRecord, err.Error(), map[string]any{"errors": errorItems(err, 0, "", "")})
		return nil, false
	}
	return rec, true
}

// check holds rec to the declared fields: no unknown key, required present, types
// match, the limits kept. Its error is an *invalid that lists every fault, the
// declared fields in their order and then the unknown members in theirs.
func (h resourceHandler) check(rec model.Record) error {
	var errs []fieldError
	add := func(name, code, format string, args ...any) {
		errs = append(errs, fieldError{"/" + name, code, fmt.Sprintf(format, args...)})
	}
	known := map[string]bool{}
	for _, f := range h.r.Fields {
		known[f.Name] = true
		v, present := rec[f.Name]
		switch {
		case !present || v == nil:
			if !f.Optional {
				add(f.Name, model.CodeRequired, "field %q is required", f.Name)
			}
		case model.Forbidden(f.Type, v) != "":
			add(f.Name, model.CodeForbidden, "field %q contains %s", f.Name, model.Forbidden(f.Type, v))
		case !model.Types[f.Type].Check(v):
			add(f.Name, model.CodeWrongType, "field %q must be %s", f.Name, model.Types[f.Type].Form)
		default:
			if code, why := model.Violation(f, v); code != "" {
				add(f.Name, code, "field %q must %s", f.Name, why)
			}
		}
	}
	var unknown []string
	for k := range rec {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	slices.Sort(unknown)
	for _, k := range unknown {
		errs = append(errs, fieldError{"/" + k, model.CodeUnknownField, fmt.Sprintf("unknown field %q", k)})
	}
	if errs == nil {
		return nil
	}
	return newInvalid(errs)
}

// ifMatch reads the If-Match header into a Store condition: a validator that can
// never match (a weak one, or one z0 did not issue) is -1. It answers 428 itself
// when there is none or it is * (a write must name the version it changes), and
// 400 when the header cannot be used.
// ponytail: one entity-tag only; a list of them is refused.
func ifMatch(w http.ResponseWriter, req *http.Request) (int64, bool) {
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

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-cache") // revalidate with the ETag; no shared cache keeps a record
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v) // a Record holds only JSON values; a write that fails is a client that left
}

// fail answers 500 and logs the error; the client learns nothing of it. The log
// line has the resource, method and path, never the body or the query string,
// which may hold personal data.
// ponytail: the logger is slog.Default; add a Handler option when a caller needs another.
func (h resourceHandler) fail(w http.ResponseWriter, req *http.Request, err error) {
	if !errors.Is(err, context.Canceled) { // the client went away, nothing to look into
		slog.ErrorContext(req.Context(), "z0: store error",
			"resource", h.r.Name, "method", req.Method, "path", req.URL.Path, "error", err)
	}
	problem(w, http.StatusInternalServerError, codeInternal, "internal error")
}
