package z0

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const maxBody = 1 << 20

// Handler serves the CRUD routes of rs over store, matching OpenAPI(rs).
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
		mux.HandleFunc("DELETE "+base+"/{id}", h.delete)
	}
	return mux, nil
}

type resourceHandler struct {
	r     Resource
	store Store
}

func (h resourceHandler) list(w http.ResponseWriter, req *http.Request) {
	recs, err := h.store.List(h.r.Name)
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, http.StatusOK, recs)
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

// body reads and checks the request body; it answers 400 itself on failure.
func (h resourceHandler) body(w http.ResponseWriter, req *http.Request) (Record, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxBody))
	dec.UseNumber()
	var rec Record
	if err := dec.Decode(&rec); err != nil {
		problem(w, http.StatusBadRequest, "body must be a JSON object")
		return nil, false
	}
	delete(rec, "id") // read-only, set by the store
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

func typeOK(t Type, v any) bool {
	switch t {
	case String:
		_, ok := v.(string)
		return ok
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
	case Time:
		s, ok := v.(string)
		if !ok {
			return false
		}
		_, err := time.Parse(time.RFC3339, s)
		return err == nil
	case Email:
		s, ok := v.(string)
		return ok && validEmail(s)
	case Phone:
		s, ok := v.(string)
		return ok && e164.MatchString(s)
	case URL:
		s, ok := v.(string)
		return ok && validURL(s)
	case Domain:
		s, ok := v.(string)
		return ok && validDomain(s)
	case Money:
		return validMoney(v)
	}
	return false
}

// validEmail accepts a bare address (RFC 5322, 254 bytes at most), not "Name <a@b.c>".
func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= 254
}

// e164 is the international phone format: "+" and up to 15 digits, no spaces.
var e164 = regexp.MustCompile(`^\+[1-9][0-9]{1,14}$`)

// validURL accepts absolute http and https URLs with a host, 2048 bytes at most.
func validURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(s) <= 2048
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validDomain accepts a lowercase ASCII (punycode for IDN) domain name of at
// least two labels, 253 bytes at most, whose last label is not all digits.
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
// checked against the real list, add the table when a wrong code costs money.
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
