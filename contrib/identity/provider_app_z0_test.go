// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// providerApp starts a z0 app with the provider on, and returns a getter that goes through the app's real server.
func providerApp(t *testing.T, issuer string) (m *identity.Module, get func(path string) (int, string, http.Header)) {
	t.Helper()
	r := buildRig(t, rigSpec{bare: true, edit: func(c *identity.Config) { c.Issuer = issuer }, opts: []identity.Option{newKEK()}})
	return r.m, func(path string) (int, string, http.Header) {
		req, _ := http.NewRequest("GET", r.srv.URL, nil)
		req.URL.Opaque = path // sent as it is: no cleaning of a dot-dot by the client
		req.Host = "localhost"
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.Header
	}
}

func TestTheProviderDocumentsAreServedByTheRealApp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		issuer string
		meta   []string
	}{
		{"http://localhost", []string{"/.well-known/oauth-authorization-server"}},
		{"http://localhost/tenant/a", []string{"/.well-known/oauth-authorization-server/tenant/a", "/tenant/a/.well-known/oauth-authorization-server"}},
	} {
		m, get := providerApp(t, tc.issuer)
		code, body, _ := get("/.well-known/jwks.json")
		if code != 200 || !strings.Contains(body, `"keys"`) || strings.Contains(body, `"d":`) {
			t.Fatalf("%s: jwks %d %s", tc.issuer, code, body)
		}
		for _, p := range tc.meta {
			code, body, h := get(p)
			var doc map[string]any
			if code != 200 || json.Unmarshal([]byte(body), &doc) != nil || doc["issuer"] != tc.issuer || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
				t.Errorf("%s: %s: %d %s", tc.issuer, p, code, body)
			}
		}
		// the RFC 9728 document of z0 is still z0's and names the issuer of the module
		code, body, _ = get("/.well-known/oauth-protected-resource")
		var pr struct {
			Servers []string `json:"authorization_servers"`
		}
		if code != 200 || json.Unmarshal([]byte(body), &pr) != nil || len(pr.Servers) != 1 || pr.Servers[0] != m.Issuer() || m.Issuer() != tc.issuer {
			t.Errorf("%s: 9728 %d %s", tc.issuer, code, body)
		}
		// only the exact paths are the module's: nothing below, beside or cleaned into them
		for _, p := range []string{"/.well-known/jwks.json/x", "/.well-known/jwks.json/", "/.well-known/../x", "/.well-known/./jwks.json", "/.well-known/JWKS.json", "/.well-known/oauth-authorization-server/x/y/z", "/jwks.json"} {
			if code, body, _ := get(p); code == 200 {
				t.Errorf("%s: %s is served: %s", tc.issuer, p, body)
			}
		}
	}
}
