package z0

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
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
	recs, err := h.store.List(h.r.Name, req.URL.Query().Get("cursor"), limit+1) // one extra says whether a next page exists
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
	rec, ok, err := h.store.Get(h.r.Name, req.PathValue("id"))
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
	rec, err := h.store.Create(h.r.Name, rec)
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
	rec, found, err := h.store.Update(h.r.Name, req.PathValue("id"), rec)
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
	cur, found, err := h.store.Get(h.r.Name, id)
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
	delete(merged, "id")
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
	rec, found, err := h.store.Update(h.r.Name, id, merged)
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
	rec, found, err := h.store.Restore(h.r.Name, req.PathValue("id"))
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
	found, err := h.store.Delete(h.r.Name, req.PathValue("id"))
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
	delete(rec, "id") // read-only, set by the store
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
		if !typeOK(f.Type, v) {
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

// stringChecks holds the check of each type whose value is a JSON string.
var stringChecks = map[Type]func(string) bool{
	String: func(string) bool { return true },
	Time:   func(s string) bool { _, err := time.Parse(time.RFC3339, s); return err == nil },
	Email:  validEmail,
	Phone:  e164.MatchString,
	URL:    validURL,
	Domain: validDomain,
}

func typeOK(t Type, v any) bool {
	if check, ok := stringChecks[t]; ok {
		s, ok := v.(string)
		return ok && check(s)
	}
	switch t {
	case Int:
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		_, err := n.Int64()
		return err == nil
	case Bool:
		_, ok := v.(bool)
		return ok
	case Money:
		return validMoney(v)
	}
	return false
}

// validEmail accepts a bare address (RFC 5322, 254 bytes at most), not "Name <a@b.c>".
// ponytail: a@b (no dot in the domain) passes and deliverability is not checked;
// tighten when sign-ups need it.
func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= 254
}

// e164 is the international phone format: "+" and up to 15 digits, no spaces.
// ponytail: no per-country length check and no normalisation of national
// numbers; add number-plan data when a wrong number costs money.
var e164 = regexp.MustCompile(`^\+[1-9][0-9]{1,14}$`)

// validURL accepts absolute http and https URLs with a host, 2048 bytes at most.
// ponytail: the host is not held to validDomain and user:pass@ is allowed;
// tighten before z0 ever fetches a stored URL itself.
func validURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(s) <= 2048
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validDomain accepts a lowercase ASCII (punycode for IDN) domain name of at
// least two labels, 253 bytes at most, whose last label is not all digits.
// ponytail: the TLD is not checked against the public list, and Unicode names
// must arrive as punycode; add x/net/idna when users type Unicode.
func validDomain(s string) bool {
	if len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !domainLabel.MatchString(l) {
			return false
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// currencyCode is the shape of an ISO 4217 code; ponytail: the code is not
// checked against the real list, and the decimal places of each currency (USD 2,
// VND 0, KWD 3) are unknown; one ISO 4217 table adds both when a wrong code costs money.
var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// validMoney accepts {"amount": <int64 minor units>, "currency": "USD"} and nothing else.
// Amounts may be negative (refunds, credits).
func validMoney(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 2 {
		return false
	}
	n, ok := m["amount"].(json.Number)
	if !ok {
		return false
	}
	if _, err := n.Int64(); err != nil {
		return false
	}
	c, ok := m["currency"].(string)
	return ok && currencyCode.MatchString(c)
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
