// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestTheMetadataSaysWhatIsTrueAndEveryAddressAnswers(t *testing.T) {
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
	for _, f := range []string{"registration_endpoint", "userinfo_endpoint", "introspection_endpoint", "end_session_endpoint"} {
		if _, ok := doc[f]; ok {
			t.Errorf("%s is promised and nothing serves it yet", f)
		}
	}
	want := map[string]string{
		"authorization_endpoint": `"https://id.example.com/authorize"`, "token_endpoint": `"https://id.example.com/token"`,
		"response_types_supported": `["code"]`, "grant_types_supported": `["authorization_code","refresh_token"]`,
		"code_challenge_methods_supported":               `["S256"]`,
		"token_endpoint_auth_methods_supported":          `["none","client_secret_basic","client_secret_post"]`,
		"authorization_response_iss_parameter_supported": `true`,
		"revocation_endpoint":                            `"https://id.example.com/revoke"`,
		"revocation_endpoint_auth_methods_supported":     `["none","client_secret_basic","client_secret_post"]`,
	}
	for k, v := range want {
		if b, _ := json.Marshal(doc[k]); string(b) != v {
			t.Errorf("%s = %s, want %s", k, b, v)
		}
	}
	if s, _ := json.Marshal(doc["scopes_supported"]); string(s) != `["notes:read"]` {
		t.Errorf("scopes %s", s)
	}
	// every URL the document names answers, not 404
	for k, v := range doc {
		s, ok := v.(string)
		if !ok || k == "issuer" || !strings.HasPrefix(s, "https://id.example.com") {
			continue
		}
		u, _ := url.Parse(s)
		if c := get(m, u.Path).Code; c == 404 {
			t.Errorf("%s: %s answers 404", k, s)
		}
	}
	// both documents are public paths of the module
	for _, p := range []string{"/.well-known/jwks.json", "/.well-known/oauth-authorization-server"} {
		if !slices.Contains(m.PublicPaths(), p) {
			t.Errorf("%s is not a public path", p)
		}
	}
	if m.Issuer() != "https://id.example.com" {
		t.Errorf("Issuer %s", m.Issuer())
	}
}

func TestAnIssuerWithAPathServesItsPlacements(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://example.com/tenant/a")
	want := []string{"/.well-known/jwks.json", "/.well-known/oauth-authorization-server/tenant/a", "/tenant/a/.well-known/oauth-authorization-server"}
	for _, p := range want {
		if !slices.Contains(m.PublicPaths(), p) {
			t.Errorf("%s is not a public path", p)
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
	m := newModule(t, newDB(t, nil), nil)
	if m.Issuer() != "https://api.example.com/auth" || get(m, "/.well-known/jwks.json").Code != 404 {
		t.Error("the module served the provider's documents without being asked to")
	}
}

// Spec CIMD-32, RFC 8414 3.2: the registration endpoint and the support of client metadata documents are said only while the settings are on,
// and follow them at run time.
func TestTheMetadataFollowsTheRegistrationSettings_Spec_CIMD32(t *testing.T) {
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
