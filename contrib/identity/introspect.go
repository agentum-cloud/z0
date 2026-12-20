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

// normalResource is s with its scheme and authority in lower case: they compare without case (RFC 3986 6.2.2.1), and the rest of s is
// kept. Every resource this server reads (a request's, the operator's, Config.Resource) passes here, so what follows compares bytes. Only
// ASCII letters change: no other byte may come to match one.
func normalResource(s string) string {
	i := strings.Index(s, "://")
	if i < 0 {
		return s
	}
	end := len(s)
	if j := strings.IndexAny(s[i+3:], "/?#"); j >= 0 {
		end = i + 3 + j
	}
	head := []byte(s[:end])
	for k, b := range head {
		if 'A' <= b && b <= 'Z' {
			head[k] = b + 'a' - 'A'
		}
	}
	return string(head) + s[end:]
}

// issuable says a token may be issued for aud: an audience of this server, or the resource of a live confidential client (a resource server).
func (m *Identity) issuable(ctx context.Context, q queryer, aud string) (ok bool, err error) {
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
// token that [Identity.Verify] accepts and whose audience holds the resource of the caller's row; every other token, and every token for a
// caller with no resource, is {"active":false} and nothing else. token_type_hint is not read: the prefix of a token says what it is.
func (m *Identity) introspect(w http.ResponseWriter, r *http.Request) {
	f, ok := form(w, r)
	if !ok || !checkForm(w, f, introspectForm) {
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
	p, err := m.principal(r.Context(), f.Get("token"))     // the scopes of the row: no derived route scope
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
		if amr, _ := p.Claims["amr"].([]string); len(amr) > 0 { // a login's token, not a key nor a client_credentials one (amr empty): what the login did and when (RFC 9470 7)
			out["amr"], out["auth_time"] = amr, p.Claims["auth_time"]
			if acr := acrOf(amr); acr != "" {
				out["acr"] = acr
			}
		}
	}
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, out)
}
