package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

const (
	maxBody      = 1 << 20
	defaultLimit = 50
	maxLimit     = 200
	patchTries   = 10 // a PATCH without If-Match is retried when another write got in between
)

// Handler serves the CRUD routes of rs over store, matching OpenAPI(rs).
//
// Every record answer carries ETag, the record's version; PUT, PATCH and DELETE
// honour If-Match (RFC 9110) and answer 412 when the version is not current.
// DELETE hides a record and POST .../restore brings it back. A list takes
// filters, a sort and a cursor (see Query); include_deleted shows deleted
// records too. Every error is an RFC 9457 problem, the router's own included.
//
// ponytail: include_deleted is open to every caller until there is
// authorization; text and Money fields cannot be sorted, Money cannot be
// filtered, and there is no in, contains or null filter; no auth, no
// If-None-Match (304), no way to require If-Match (428), and no way to erase a
// record for good (personal-data erasure needs one); each is added when a
// module needs it.
func Handler(rs []Resource, store Store) (http.Handler, error) {
	if err := validateAll(rs); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	for _, r := range rs {
		h := resourceHandler{r: r, store: store, params: map[string]param{}, sorts: map[string]sortKey{}}
		for _, p := range filterParams(r) {
			h.params[p.Name] = p
		}
		for _, k := range sortKeys(r) {
			h.sorts[k.Name] = k
			h.sortNames = append(h.sortNames, k.Name)
		}
		base := "/" + r.Plural
		mux.HandleFunc("GET "+base, h.list)
		mux.HandleFunc("POST "+base, h.create)
		mux.HandleFunc("GET "+base+"/{id}", h.get)
		mux.HandleFunc("PUT "+base+"/{id}", h.update)
		mux.HandleFunc("PATCH "+base+"/{id}", h.patch)
		mux.HandleFunc("POST "+base+"/{id}/restore", h.restore)
		mux.HandleFunc("DELETE "+base+"/{id}", h.delete)
	}
	return problemRouter(mux), nil
}

// problemRouter makes the answers the router gives on its own (404 for a path
// no resource has, 405 for a method it does not take) RFC 9457 problems too.
func problemRouter(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			problem(w, p.code, "no such path")
		case http.StatusMethodNotAllowed:
			w.Header().Del("X-Content-Type-Options")
			problem(w, p.code, "this path does not take "+req.Method)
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
func (h resourceHandler) id(req *http.Request) string {
	id := strings.ToLower(req.PathValue("id"))
	if _, ok := parseUUID(id); !ok {
		return ""
	}
	return id
}

type resourceHandler struct {
	r         Resource
	store     Store
	params    map[string]param   // filter parameters by name
	sorts     map[string]sortKey // sort keys by name
	sortNames []string
}

func (h resourceHandler) list(w http.ResponseWriter, req *http.Request) {
	q, err := h.parseQuery(req)
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := q.Limit
	q.Limit = limit + 1 // one extra says whether a next page exists
	recs, err := h.store.List(req.Context(), h.r.Name, q)
	if err != nil {
		h.fail(w, req, err)
		return
	}
	if recs == nil {
		recs = []Record{}
	}
	page := map[string]any{"items": recs}
	if len(recs) > limit {
		recs = recs[:limit]
		page["items"] = recs
		page["next"] = encodeCursor(q.SortField, q.Desc, recs[limit-1])
	}
	reply(w, http.StatusOK, page)
}

func (h resourceHandler) get(w http.ResponseWriter, req *http.Request) {
	rec, ok, err := h.store.Get(req.Context(), h.r.Name, h.id(req))
	switch {
	case err != nil:
		h.fail(w, req, err)
	case !ok:
		problem(w, http.StatusNotFound, "not found")
	default:
		replyRecord(w, http.StatusOK, rec)
	}
}

func (h resourceHandler) create(w http.ResponseWriter, req *http.Request) {
	rec, ok := h.body(w, req)
	if !ok {
		return
	}
	rec, err := h.store.Create(req.Context(), h.r.Name, rec, stampOf(req))
	if conflict(w, err) {
		return
	}
	if err != nil {
		h.fail(w, req, err)
		return
	}
	base, _, _ := strings.Cut(req.RequestURI, "?") // the URL as sent, so a prefix cut by http.StripPrefix stays
	w.Header().Set("Location", strings.TrimSuffix(base, "/")+"/"+rec["id"].(string))
	replyRecord(w, http.StatusCreated, rec)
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
	rec, found, err := h.store.Update(req.Context(), h.r.Name, h.id(req), rec, stampOf(req), cond)
	switch {
	case errors.Is(err, ErrPreconditionFailed):
		changed(w)
	case conflict(w, err):
	case err != nil:
		h.fail(w, req, err)
	case !found:
		problem(w, http.StatusNotFound, "not found")
	default:
		replyRecord(w, http.StatusOK, rec)
	}
}

// mergePatch applies the JSON Merge Patch of RFC 7396 to target and returns the
// result, leaving target alone: an object member is merged into the member of
// target, any other value replaces it, and null removes it. At the top level null
// stays as a nil value, so the check can say a required field cannot be removed.
func mergePatch(target, patch map[string]any, top bool) map[string]any {
	out := make(map[string]any, len(target))
	for k, v := range target {
		out[k] = v
	}
	for k, v := range patch {
		switch pv := v.(type) {
		case nil:
			if top {
				out[k] = nil
			} else {
				delete(out, k)
			}
		case map[string]any:
			base, _ := out[k].(map[string]any)
			out[k] = mergePatch(base, pv, false)
		default:
			out[k] = v
		}
	}
	return out
}

// patch applies a JSON Merge Patch (RFC 7396): a present field is set, null
// removes it, an absent one is kept. The merged record must pass check, so a
// required field cannot be removed.
//
// The version it read is the condition of its write, so a write that got in
// between is noticed. Without If-Match the patch is then made again on the new
// record, which is right because a patch names only the fields it changes; with
// If-Match the client sees 412.
func (h resourceHandler) patch(w http.ResponseWriter, req *http.Request) {
	patch, ok := h.decode(w, req)
	if !ok {
		return
	}
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	id := h.id(req)
	for try := 0; try < patchTries; try++ {
		cur, found, err := h.store.Get(req.Context(), h.r.Name, id)
		switch {
		case err != nil:
			h.fail(w, req, err)
			return
		case !found:
			problem(w, http.StatusNotFound, "not found")
			return
		}
		merged := Record(mergePatch(cur, patch, true)) // a copy: stored records are never changed in place
		stripSystem(merged)                            // the store sets them again
		if err := h.check(merged); err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
		for k, v := range merged {
			if v == nil {
				delete(merged, k)
			}
		}
		want := cond
		if want == 0 {
			want = Version(cur)
		}
		rec, found, err := h.store.Update(req.Context(), h.r.Name, id, merged, stampOf(req), want)
		switch {
		case errors.Is(err, ErrPreconditionFailed):
			if cond != 0 {
				changed(w)
				return
			}
			continue // someone else wrote first: read again and redo the merge
		case conflict(w, err):
		case err != nil:
			h.fail(w, req, err)
		case !found:
			problem(w, http.StatusNotFound, "not found")
		default:
			replyRecord(w, http.StatusOK, rec)
		}
		return
	}
	problem(w, http.StatusConflict, "the record keeps changing; try again")
}

func (h resourceHandler) restore(w http.ResponseWriter, req *http.Request) {
	rec, found, err := h.store.Restore(req.Context(), h.r.Name, h.id(req), stampOf(req))
	switch {
	case conflict(w, err):
	case err != nil:
		h.fail(w, req, err)
	case !found:
		problem(w, http.StatusNotFound, "not found")
	default:
		replyRecord(w, http.StatusOK, rec)
	}
}

func (h resourceHandler) delete(w http.ResponseWriter, req *http.Request) {
	cond, ok := ifMatch(w, req)
	if !ok {
		return
	}
	found, err := h.store.Delete(req.Context(), h.r.Name, h.id(req), stampOf(req), cond)
	switch {
	case errors.Is(err, ErrPreconditionFailed):
		changed(w)
	case err != nil:
		h.fail(w, req, err)
	case !found:
		problem(w, http.StatusNotFound, "not found")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// jsonBody says whether the request says its body is JSON. PATCH may also say
// it is a merge patch, which is what the spec documents for it.
func jsonBody(req *http.Request) bool {
	mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	return err == nil && (mt == "application/json" || req.Method == http.MethodPatch && mt == "application/merge-patch+json")
}

// decode reads the request body as a JSON object; it answers 400 itself on failure.
func (h resourceHandler) decode(w http.ResponseWriter, req *http.Request) (Record, bool) {
	// ponytail: a body over maxBody answers 400, not 413, and only the first
	// problem is reported; add 413 and an errors array when a client needs them.
	if !jsonBody(req) {
		problem(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json (application/merge-patch+json also for PATCH)")
		return nil, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxBody))
	dec.UseNumber()
	var rec Record
	if err := dec.Decode(&rec); err != nil || rec == nil { // null decodes to a nil map
		problem(w, http.StatusBadRequest, "body must be a JSON object")
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		problem(w, http.StatusBadRequest, "body must be one JSON object and nothing after it")
		return nil, false
	}
	stripSystem(rec) // read-only, set by the store
	h.normalize(rec)
	return rec, true
}

// normalize puts the values of rec in their canonical form (see typeInfo).
func (h resourceHandler) normalize(rec Record) {
	for _, f := range h.r.Fields {
		if n := types[f.Type].normalize; n != nil {
			if s, ok := rec[f.Name].(string); ok {
				rec[f.Name] = n(s)
			}
		}
	}
}

// body is decode plus check, for a body that must be a whole record.
func (h resourceHandler) body(w http.ResponseWriter, req *http.Request) (Record, bool) {
	rec, ok := h.decode(w, req)
	if !ok {
		return nil, false
	}
	if err := h.check(rec); err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	return rec, true
}

// check holds rec to the declared fields: no unknown key, required present, types match.
func (h resourceHandler) check(rec Record) error {
	known := map[string]bool{}
	for _, f := range h.r.Fields {
		known[f.Name] = true
		v, present := rec[f.Name]
		if !present || v == nil {
			if f.Required {
				return fmt.Errorf("field %q is required", f.Name)
			}
			continue
		}
		if !types[f.Type].check(v) {
			return fmt.Errorf("field %q has the wrong type", f.Name)
		}
	}
	for k := range rec {
		if !known[k] {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

// ifMatch reads the If-Match header into a Store condition: 0 is none (absent
// or *), and a validator that can never match (a weak one, or one z0 did not
// issue) is -1. It answers 400 itself when the header cannot be used.
// ponytail: one entity-tag only; a list of them is refused.
func ifMatch(w http.ResponseWriter, req *http.Request) (int64, bool) {
	h := strings.TrimSpace(req.Header.Get("If-Match"))
	switch {
	case h == "" || h == "*":
		return 0, true
	case strings.Contains(h, ","):
		problem(w, http.StatusBadRequest, "If-Match takes one entity-tag or *")
		return 0, false
	case strings.HasPrefix(h, `W/"`):
		return -1, true // a weak validator never matches a strong comparison
	case len(h) < 2 || h[0] != '"' || h[len(h)-1] != '"':
		problem(w, http.StatusBadRequest, "If-Match must be a quoted entity-tag or *")
		return 0, false
	}
	n, err := strconv.ParseInt(h[1:len(h)-1], 10, 64)
	if err != nil || n < 1 {
		return -1, true
	}
	return n, true
}

func changed(w http.ResponseWriter) {
	problem(w, http.StatusPreconditionFailed, "the record changed since the If-Match version; fetch it again")
}

// replyRecord answers with a record and its ETag.
func replyRecord(w http.ResponseWriter, code int, rec Record) {
	w.Header().Set("ETag", `"`+strconv.FormatInt(Version(rec), 10)+`"`)
	reply(w, code, rec)
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-cache") // revalidate with the ETag; no shared cache keeps a record
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// problem answers with an RFC 9457 problem details document.
// ponytail: no type or instance members; add a type URI per error kind when
// clients need to branch on it.
// conflict answers 409 when err says a Unique field already has the value.
func conflict(w http.ResponseWriter, err error) bool {
	var ce *ConflictError
	if !errors.As(err, &ce) {
		return false
	}
	problem(w, http.StatusConflict, fmt.Sprintf("a record with this %s already exists", ce.Field))
	return true
}

func problem(w http.ResponseWriter, code int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{
		"status": code, "title": http.StatusText(code), "detail": detail,
	})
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
	problem(w, http.StatusInternalServerError, "internal error")
}
