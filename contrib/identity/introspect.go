// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

const maxResource = 255

// resourceURI says s can be the address of a resource server (RFC 8707 2): an absolute https URI of printable ASCII with no fragment and no
// user (an audience is stored in a list separated by spaces).
func resourceURI(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= maxResource && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		!strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' || r == '#' })
}

// issuable says a token may be issued for aud: an audience of this server, or the resource of a live confidential client (a resource server).
func (m *Module) issuable(ctx context.Context, q queryer, aud string) (ok bool, err error) {
	if slices.Contains(m.audiences(), aud) {
		return true, nil
	}
	if !resourceURI(aud) { // no row holds it, and the database is not asked with bytes it cannot read
		return false, nil
	}
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM oauth_clients WHERE resource = $1 AND deleted_at IS NULL AND token_endpoint_auth_method <> 'none')`, aud).Scan(&ok)
	return ok, err
}

// introspect is POST /introspect (RFC 7662). The caller is a confidential client, authenticated as at /token. The answer is active only for a
// token that [Module.Verify] accepts and whose audience holds the resource of the caller's row; every other token, and every token for a
// caller with no resource, is {"active":false} and nothing else. token_type_hint is not read: the prefix of a token says what it is.
func (m *Module) introspect(w http.ResponseWriter, r *http.Request) {
	f, ok := form(w, r)
	if !ok {
		return
	}
	c, ok := m.authenticate(w, r, f, "introspect")
	if !ok {
		return
	}
	if c == nil || c.method == authNone {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	if len(f["token"]) != 1 || f.Get("token") == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	p, err := m.Verify(r.Context(), f.Get("token"))
	if err != nil && !errors.Is(err, z0.ErrInvalidToken) { // a database that cannot answer is never "inactive"
		unavailable(w, err)
		return
	}
	out := map[string]any{"active": false}
	if err == nil && c.resource != "" && slices.Contains(p.Audience, c.resource) {
		out = map[string]any{"active": true, "scope": strings.Join(p.Scopes, " "), "sub": p.Actor, "aud": c.resource, "iss": m.cfg.Issuer, "token_type": "Bearer"}
		if id, _ := p.Claims["client_id"].(string); id != "" {
			out["client_id"] = id
		}
		if exp, ok := p.Claims["exp"]; ok {
			out["exp"] = exp
		}
	}
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, out)
}
