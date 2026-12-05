// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/idna"
)

// Browser clients (docs/identity.md). CORS says which script may READ an answer; it protects nothing from a program, which sends the Origin
// it likes: a code is protected by PKCE, a client by its secret, a token by itself. No endpoint here reads a cookie, and none ever answers
// Access-Control-Allow-Credentials.

// publicDocument lets a script of any origin read a public document (discovery, the JWKS).
func publicDocument(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		h(w, r)
	}
}

// preflight answers an OPTIONS. It names no client, so every origin may SEND the request; who may read the answer, and whether /token and
// /revoke take it at all, is decided on the request itself, by its client.
func preflight(methods, headers string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", methods)
		h.Set("Access-Control-Allow-Headers", headers)
		w.WriteHeader(http.StatusNoContent)
	}
}

// webOrigin is the Origin a browser sends for a page at the address uri: scheme and host in lower case, a name that is not ASCII in its
// ASCII form, no default port. "" for an address that is no web page (a private-use scheme).
func webOrigin(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ""
	}
	host := u.Hostname()
	if strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) { // only then: the profile refuses a "_" browsers take
		if host, err = idna.Lookup.ToASCII(host); err != nil {
			return ""
		}
	}
	host = strings.ToLower(host)
	if strings.Contains(host, ":") { // IPv6
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && p != map[string]string{"https": "443", "http": "80"}[u.Scheme] {
		host += ":" + p
	}
	return u.Scheme + "://" + host
}

// readable lets the script of the request's Origin read the answer when the client id registered a redirect address at exactly that origin,
// and says whether it did. An error is the database's.
func (m *Module) readable(w http.ResponseWriter, r *http.Request, id string) (bool, error) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false, nil
	}
	w.Header().Add("Vary", "Origin")
	there := func(redirects []string) bool {
		return slices.ContainsFunc(redirects, func(u string) bool { return webOrigin(u) == origin })
	}
	if isClientURL(id) {
		// The document held decides first, however old: a script of an origin it does not name, or of a document not held, fetches nothing
		// and writes nothing. A browser client was at /authorize before it calls here, so its document is held.
		var held []byte
		var redirects []string
		err := m.pool.QueryRow(r.Context(), `SELECT redirect_uris FROM identity.client_metadata WHERE url = $1`, id).Scan(&held)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil || json.Unmarshal(held, &redirects) != nil || !there(redirects) {
			return false, err
		}
		var fe *fetchError
		if err := m.refreshClient(r.Context(), r, id); err != nil && !errors.As(err, &fe) { // it may have expired
			return false, err
		}
	}
	c, found, err := m.client(r.Context(), m.pool, id)
	if err != nil || !found || !there(c.redirects) {
		return false, err
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Expose-Headers", "Retry-After, WWW-Authenticate")
	return true, nil
}

// registeredOrigin stands where CrossOriginProtection stood on /token and /revoke: a request of the same origin, and one of a program, go on
// as before; a script of another origin goes on only when the client_id of its form registered a redirect address at that origin, and is
// otherwise refused before anything is fetched, written or counted for it.
func (m *Module) registeredOrigin(cop *http.CrossOriginProtection, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cop.Check(r) != nil {
			f, ok := form(w, r)
			if !ok {
				return
			}
			switch ok, err := m.readable(w, r, f.Get("client_id")); { // authClient refuses a Basic header that names another client
			case err != nil:
				unavailable(w, err)
				return
			case !ok:
				oauthError(w, http.StatusBadRequest, "invalid_request") // RFC 6749 5.2
				return
			}
		}
		h(w, r)
	}
}
