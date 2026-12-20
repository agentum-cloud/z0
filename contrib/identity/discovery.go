// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	jwksPath     = "/.well-known/jwks.json"
	metadataPath = "/.well-known/oauth-authorization-server"
)

// checkIssuer refuses an issuer that RFC 8414 does not allow: it is an https URL (http only for localhost, 127.0.0.1 and ::1, for
// development) with a host, no user, no query and no fragment, and an empty or clean path with no trailing slash.
func checkIssuer(s string) error {
	u, err := url.Parse(s)
	bad := err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.ContainsAny(s, "#?{}%\\") || strings.HasSuffix(u.Path, "/") || u.Path != "" && !strings.HasPrefix(u.Path, "/") ||
		strings.Contains(u.Path, "//") || strings.Contains(u.Path, "/./") || strings.Contains(u.Path, "/../")
	if !bad {
		switch u.Scheme {
		case "https":
		case "http":
			bad = !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
		default:
			bad = true
		}
	}
	if bad {
		return errors.New("identity: Config.Issuer must be an https URL with a host, no user, query or fragment, and no trailing slash, such as https://id.example.com or https://example.com/auth (http is allowed for localhost, 127.0.0.1 and ::1)")
	}
	return nil
}

// origin is the scheme and host of the issuer, and path what follows (empty or starting with a slash).
func (m *Identity) origin() (origin, path string) {
	u, _ := url.Parse(m.cfg.Issuer)
	return u.Scheme + "://" + u.Host, u.Path
}

// Issuer is the address of the authorization server: Config.Issuer when the provider is on, otherwise Resource + Prefix. Give it to
// z0.WithAuth: the RFC 9728 document names it in authorization_servers, and a client reads the RFC 8414 document from it.
func (m *Identity) Issuer() string {
	if m.provider() {
		return m.cfg.Issuer
	}
	return m.cfg.Resource + m.cfg.Prefix
}

func (m *Identity) provider() bool { return m.cfg.Issuer != "" }

// metadata is the RFC 8414 document, made for each request. It says only what a client can use now: the endpoints of the authorization
// code grant (at the root of the host), the response, grant and PKCE methods, the client authentication methods, the keys and the scopes an
// application declared (and the OIDC ones); the registration endpoint only while dynamic registration is on, and the support of client metadata documents only
// while those are on (both settings change at run time); introspection, for confidential clients only. It is also the OpenID Connect Discovery document (the same members, served at both
// well-known names).
func (m *Identity) metadata(ctx context.Context) []byte {
	origin, _ := m.origin()
	methods := []string{"none", "client_secret_basic", "client_secret_post"}
	doc := map[string]any{
		"issuer": m.cfg.Issuer, "jwks_uri": origin + jwksPath,
		"authorization_endpoint": origin + authorizePath, "token_endpoint": origin + tokenPath,
		"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token", "client_credentials"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          methods,
		"authorization_response_iss_parameter_supported": true,
		"revocation_endpoint":                            origin + revokePath, "revocation_endpoint_auth_methods_supported": methods,
		"introspection_endpoint": origin + introspectPath, "introspection_endpoint_auth_methods_supported": []string{authBasic, authPost},
		// OpenID Connect Discovery 3: the ID token is RS256 (and ES256 when the application added it), subjects are public (no pairwise), the code
		// answer is in the query, and the claims, request and request_uri parameters are not supported. Only claims the module really emits are listed.
		"userinfo_endpoint": origin + userinfoPath, "end_session_endpoint": origin + endSessionPath, "subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": m.algs(),
		"response_modes_supported": []string{"query"}, "claims_supported": []string{"sub", "iss", "aud", "exp", "iat", "auth_time", "nonce", "at_hash", "amr", "acr", "sid", "email", "email_verified"},
		// RFC 9470 6.2: the one acr a login meets; a provider always has the key encryption key its factor needs (New refuses an Issuer without one)
		"acr_values_supported":       []string{acrMFA},
		"claims_parameter_supported": false, "request_parameter_supported": false, "request_uri_parameter_supported": false,
		// Back-Channel Logout 2.1: a client may register a backchannel_logout_uri, and every logout token carries sid
		"backchannel_logout_supported": true, "backchannel_logout_session_supported": true,
	}
	if m.reg.dcr.Get(ctx) {
		doc["registration_endpoint"] = origin + registerPath
	}
	if m.reg.cimd.Get(ctx) {
		doc["client_id_metadata_document_supported"] = true
	}
	if scopes := slices.Sorted(slices.Values(m.declaredScopes())); len(scopes) > 0 {
		doc["scopes_supported"] = scopes
	}
	b, _ := json.Marshal(doc)
	return b
}

// providerPaths are the exact paths of the provider's public documents: the JWKS at the root of the host, and the RFC 8414 document where
// RFC 8414 section 3 puts it for this issuer (the well-known name inserted between the host and the path of the issuer; for an issuer
// without a path, the one path) and, for an issuer with a path, where older clients look (the well-known name appended to the issuer).
func (m *Identity) providerPaths() []string {
	if !m.provider() {
		return nil
	}
	_, path := m.origin()
	paths := []string{jwksPath}
	for _, name := range []string{metadataPath, openidMetadataName} { // RFC 8414 and OpenID Connect Discovery name the same document
		paths = append(paths, name+path)
		if path != "" {
			paths = append(paths, path+name)
		}
	}
	return paths
}

func (m *Identity) serveMetadata(w http.ResponseWriter, r *http.Request) {
	doc := m.metadata(r.Context())
	{
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(doc)
	}
}
