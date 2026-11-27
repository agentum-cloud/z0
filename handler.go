package z0

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
)

const (
	maxBody      = 1 << 20
	defaultLimit = 50
	maxLimit     = 200
)

// Handler serves the CRUD routes of rs over store, matching OpenAPI(rs).
// DELETE hides a record and POST .../restore brings it back.
// ponytail: no auth, no ETag or If-Match, no filter or sort on list, and no way
// to erase a record for good (personal-data erasure needs one); each is added
// when a module needs it.
func Handler(rs []Resource, store Store) (http.Handler, error) {
	if err := validateAll(rs); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	for _, r := range rs {
		h := resourceHandler{r, store}
		base := "/" + r.Plural
		mux.HandleFunc("GET "+base, h.list)
		mux.HandleFunc("POST "+base, h.create)
		mux.HandleFunc("GET "+base+"/{id}", h.get)
		mux.HandleFunc("PUT "+base+"/{id}", h.update)
		mux.HandleFunc("PATCH "+base+"/{id}", h.patch)
		mux.HandleFunc("POST "+base+"/{id}/restore", h.restore)
		mux.HandleFunc("DELETE "+base+"/{id}", h.delete)
	}
	return mux, nil
}

type resourceHandler struct {
	r     Resource
	store Store
}

func (h resourceHandler) list(w http.ResponseWriter, req *http.Request) {
	limit := defaultLimit
	if s := req.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			problem(w, http.StatusBadRequest, fmt.Sprintf("limit must be an integer from 1 to %d", maxLimit))
			return
		}
		limit = n
	}
	recs, err := h.store.List(req.Context(), h.r.Name, req.URL.Query().Get("cursor"), limit+1) // one extra says whether a next page exists
	if errors.Is(err, ErrBadCursor) {
		problem(w, http.StatusBadRequest, "cursor is not valid")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if recs == nil {
		recs = []Record{}
	}
	page := map[string]any{"items": recs}
	if len(recs) > limit {
		recs = recs[:limit]
		page["items"] = recs
		page["next"] = recs[limit-1]["id"]
	}
	reply(w, http.StatusOK, page)
}

func (h resourceHandler) get(w http.ResponseWriter, req *http.Request) {
	rec, ok, err := h.store.Get(req.Context(), h.r.Name, req.PathValue("id"))
	switch {
	case err != nil:
		fail(w, err)
	case !ok:
		problem(w, http.StatusNotFound, "not found")
	default:
		reply(w, http.StatusOK, rec)
	}
}

func (h resourceHandler) create(w http.ResponseWriter, req *http.Request) {
	rec, ok := h.body(w, req)
	if !ok {
		return
	}
	rec, err := h.store.Create(req.Context(), h.r.Name, rec, stampOf(req))
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, http.StatusCreated, rec)
}

func (h resourceHandler) update(w http.ResponseWriter, req *http.Request) {
	rec, ok := h.body(w, req)
	if !ok {
		return
	}
	rec, found, err := h.store.Update(req.Context(), h.r.Name, req.PathValue("id"), rec, stampOf(req))
	switch {
	case err != nil:
		fail(w, err)
	case !found:
		problem(w, http.StatusNotFound, "not found")
	default:
		reply(w, http.StatusOK, rec)
	}
}

// patch applies a JSON Merge Patch (RFC 7396): a present field is set, null
// removes it, an absent one is kept. The merged record must pass check, so a
// required field cannot be removed.
// ponytail: read then update is not atomic, two patches at once can lose one;
// the PostgreSQL Store must do it in one transaction, or add If-Match.
func (h resourceHandler) patch(w http.ResponseWriter, req *http.Request) {
	patch, ok := h.decode(w, req)
	if !ok {
		return
	}
	id := req.PathValue("id")
	cur, found, err := h.store.Get(req.Context(), h.r.Name, id)
	switch {
	case err != nil:
		fail(w, err)
		return
	case !found:
		problem(w, http.StatusNotFound, "not found")
		return
	}
	merged := make(Record, len(cur)+len(patch)) // a copy: stored records are never changed in place
	for k, v := range cur {
		merged[k] = v
	}
	stripSystem(merged) // the store sets them again
	for k, v := range patch {
		merged[k] = v
	}
	if err := h.check(merged); err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	for k, v := range merged {
		if v == nil {
			delete(merged, k)
		}
	}
	rec, found, err := h.store.Update(req.Context(), h.r.Name, id, merged, stampOf(req))
	switch {
	case err != nil:
		fail(w, err)
	case !found:
		problem(w, http.StatusNotFound, "not found")
	default:
		reply(w, http.StatusOK, rec)
	}
}

func (h resourceHandler) restore(w http.ResponseWriter, req *http.Request) {
	rec, found, err := h.store.Restore(req.Context(), h.r.Name, req.PathValue("id"), stampOf(req))
	switch {
	case err != nil:
		fail(w, err)
	case !found:
		problem(w, http.StatusNotFound, "not found")
	default:
		reply(w, http.StatusOK, rec)
	}
}

func (h resourceHandler) delete(w http.ResponseWriter, req *http.Request) {
	found, err := h.store.Delete(req.Context(), h.r.Name, req.PathValue("id"), stampOf(req))
	switch {
	case err != nil:
		fail(w, err)
	case !found:
		problem(w, http.StatusNotFound, "not found")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// decode reads the request body as a JSON object; it answers 400 itself on failure.
func (h resourceHandler) decode(w http.ResponseWriter, req *http.Request) (Record, bool) {
	// ponytail: a body over maxBody answers 400, not 413, and only the first
	// problem is reported; add 413 and an errors array when a client needs them.
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxBody))
	dec.UseNumber()
	var rec Record
	if err := dec.Decode(&rec); err != nil {
		problem(w, http.StatusBadRequest, "body must be a JSON object")
		return nil, false
	}
	stripSystem(rec) // read-only, set by the store
	return rec, true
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

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// problem answers with an RFC 9457 problem details document.
// ponytail: no type or instance members; add a type URI per error kind when
// clients need to branch on it.
func problem(w http.ResponseWriter, code int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{
		"status": code, "title": http.StatusText(code), "detail": detail,
	})
}

// fail hides store errors from the client; ponytail: log them when z0 has a logger.
func fail(w http.ResponseWriter, err error) {
	problem(w, http.StatusInternalServerError, "internal error")
}
