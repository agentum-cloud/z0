// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestTheMetadataSaysWhatIsTrueAndEveryAddressAnswers(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithScopes("notes:read"))
	w := get(m, "/.well-known/oauth-authorization-server")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	var doc map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["issuer"] != "https://id.example.com" || doc["jwks_uri"] != "https://id.example.com/.well-known/jwks.json" {
		t.Errorf("%v", doc)
	}
	if _, ok := doc["registration_endpoint"]; ok {
		t.Error("registration_endpoint is promised and registration is off")
	}
	want := map[string]string{
		"authorization_endpoint": `"https://id.example.com/authorize"`, "end_session_endpoint": `"https://id.example.com/end_session"`, "token_endpoint": `"https://id.example.com/token"`,
		"response_types_supported": `["code"]`, "grant_types_supported": `["authorization_code","refresh_token","client_credentials"]`,
		"code_challenge_methods_supported":               `["S256"]`,
		"token_endpoint_auth_methods_supported":          `["none","client_secret_basic","client_secret_post"]`,
		"authorization_response_iss_parameter_supported": `true`,
		"revocation_endpoint":                            `"https://id.example.com/revoke"`,
		"revocation_endpoint_auth_methods_supported":     `["none","client_secret_basic","client_secret_post"]`,
		"introspection_endpoint":                         `"https://id.example.com/introspect"`, // RFC8414-2-9
		"introspection_endpoint_auth_methods_supported":  `["client_secret_basic","client_secret_post"]`,
		// OpenID Connect Discovery 3 (rows OIDC-Disc-3-4, -3-9 to -3-14, -3-17, Core-8-1): every field true, the defaults that would claim too much written out
		"userinfo_endpoint": `"https://id.example.com/userinfo"`, "subject_types_supported": `["public"]`, "id_token_signing_alg_values_supported": `["RS256"]`,
		"response_modes_supported": `["query"]`, "claims_parameter_supported": `false`, "request_parameter_supported": `false`, "request_uri_parameter_supported": `false`,
		"claims_supported": `["sub","iss","aud","exp","iat","auth_time","nonce","at_hash","amr","acr","sid","email","email_verified"]`,
		// RFC 9470 6.2, OIDC-Disc-3: the one acr a login can meet; a provider always has a KEK (New refuses an Issuer without one), which the factor needs
		"acr_values_supported": `["http://schemas.openid.net/pape/policies/2007/06/multi-factor"]`,
		// Back-Channel Logout 2.1 (row OIDC-BCL-2.1): a client may register a backchannel_logout_uri, and every logout token carries sid
		"backchannel_logout_supported": `true`, "backchannel_logout_session_supported": `true`,
	}
	for k, v := range want {
		if b, _ := json.Marshal(doc[k]); string(b) != v {
			t.Errorf("%s = %s, want %s", k, b, v)
		}
	}
	// openid is supported (OIDC-Disc-3-7); identity:keys never; the module's own names (api_keys:create, routes:userinfo...) are New's, beside WithScopes
	own, err := m.ownScopes()
	if err != nil {
		t.Fatal(err)
	}
	scopes := append([]string{"email", "notes:read", "offline_access", "openid", "profile"}, own...)
	slices.Sort(scopes)
	got, _ := json.Marshal(doc["scopes_supported"])
	wantJSON, _ := json.Marshal(scopes)
	if s, w := string(got), string(wantJSON); s != w || !strings.Contains(s, `"api_keys:create"`) || !strings.Contains(s, `"routes:userinfo"`) || strings.Contains(s, "identity:keys") {
		t.Errorf("scopes %s, want %s", s, w)
	}
	// every URL the document names answers, not 404
	for k, v := range doc {
		s, ok := v.(string)
		if !ok || k == "issuer" || !strings.HasPrefix(s, "https://id.example.com") {
			continue
		}
		u, _ := url.Parse(s)
		if c := get(m, u.Path).Code; c == 404 && k != "userinfo_endpoint" { // /userinfo is a route behind WithAuth, not of this handler: the OIDC tests reach it
			t.Errorf("%s: %s answers 404", k, s)
		}
	}
	// both documents are public cross-origin routes of the module
	for _, p := range []string{"/.well-known/jwks.json", "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		if !documentRoute(m, p) {
			t.Errorf("%s is not a public cross-origin route", p)
		}
	}
	if m.Issuer() != "https://id.example.com" {
		t.Errorf("Issuer %s", m.Issuer())
	}
	// OIDC-Disc-4-1, OIDC-Core-16.15-1: the OpenID document is the same document, and its issuer is the iss of the ID tokens
	if a, b := get(m, "/.well-known/openid-configuration").Body.String(), w.Body.String(); a != b {
		t.Errorf("the two well-known names differ:\n%s\n%s", a, b)
	}
}

func TestAnIssuerWithAPathServesItsPlacements(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://example.com/tenant/a")
	want := []string{"/.well-known/jwks.json", "/.well-known/oauth-authorization-server/tenant/a", "/tenant/a/.well-known/oauth-authorization-server",
		"/.well-known/openid-configuration/tenant/a", "/tenant/a/.well-known/openid-configuration"} // OIDC-Disc-4-1: appended; the inserted one is what an MCP client also tries
	for _, p := range want {
		if !documentRoute(m, p) {
			t.Errorf("%s is not a public cross-origin route", p)
		}
		w := get(m, p)
		if w.Code != 200 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	// the bare well-known name is not this issuer's document
	if get(m, "/.well-known/oauth-authorization-server").Code == 200 {
		t.Error("the root placement answers for an issuer with a path")
	}
	var doc map[string]any
	_ = json.Unmarshal(get(m, want[1]).Body.Bytes(), &doc)
	if doc["issuer"] != "https://example.com/tenant/a" || doc["jwks_uri"] != "https://example.com/.well-known/jwks.json" {
		t.Errorf("%v", doc)
	}
}

func TestTheIssuerOfAModuleWithoutTheProviderIsTheOldOne(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	w := httptest.NewRecorder() // the module alone: an assembled app answers this path itself
	publicApp(m).ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	if m.Issuer() != "https://api.example.com/auth" || w.Code != 404 {
		t.Error("the module served the provider's documents without being asked to")
	}
}

// Spec CIMD-32, RFC 8414 3.2: the registration endpoint and the support of client metadata documents are said only while the settings are on,
// and follow them at run time.
func TestTheMetadataFollowsTheRegistrationSettings_Spec_CIMD32(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com")
	read := func() map[string]any {
		var doc map[string]any
		if err := json.Unmarshal(get(m, "/.well-known/oauth-authorization-server").Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	for _, c := range []struct{ dcr, cimd bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		m.reg.dcr.Default, m.reg.cimd.Default = c.dcr, c.cimd
		doc := read()
		ep, has := doc["registration_endpoint"]
		if has != c.dcr || has && ep != "https://id.example.com/register" {
			t.Errorf("dcr %v: registration_endpoint %v", c.dcr, ep)
		}
		sup, has := doc["client_id_metadata_document_supported"]
		if has != c.cimd || has && sup != true {
			t.Errorf("cimd %v: client_id_metadata_document_supported %v", c.cimd, sup)
		}
	}
}
