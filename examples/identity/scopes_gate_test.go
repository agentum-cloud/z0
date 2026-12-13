// Needs PostgreSQL like provider_policy_test.go (Z0_TEST_PG, default 127.0.0.1:5464); the test fails when none answers.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The gate of the scopes of the example (wave 5, story scope): the scopes its discovery document advertises are the ones z0 derives for its
// resources, no more and no fewer. The four OpenID names are the provider's own, and identity:keys is declared by identity.APIKey and is never
// advertised to a client.
func TestTheDiscoveryOfTheExampleAdvertisesTheScopesZ0Derives(t *testing.T) {
	t.Parallel()
	scopes, err := z0.Scopes(resources())
	if err != nil {
		t.Fatal(err)
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	m, err := identity.New(context.Background(), newDatabase(t), identity.Config{Prefix: "/auth", Resource: apiAudience, Issuer: "http://localhost"},
		identity.WithKeyEncryptionKey(kek), identity.WithScopes(scopes...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	w := httptest.NewRecorder()
	m.Public().ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/openid-configuration", nil))
	var doc struct {
		Scopes []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != 200 {
		t.Fatalf("discovery: %d %s %v", w.Code, w.Body, err)
	}
	oidc := []string{"openid", "email", "profile", "offline_access"}
	got := slices.DeleteFunc(slices.Clone(doc.Scopes), func(s string) bool { return slices.Contains(oidc, s) })
	want := slices.DeleteFunc(slices.Clone(scopes), func(s string) bool { return s == "identity:keys" })
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("scopes_supported minus the OpenID names:\n%v\nz0.Scopes minus identity:keys:\n%v", got, want)
	}
	for _, name := range []string{"notes:read", "notes:list", "notes:create", "notes:update", "notes:patch", "notes:delete"} {
		if !slices.Contains(got, name) {
			t.Errorf("the discovery does not advertise %s", name)
		}
	}
	if slices.Contains(got, "notes:write") {
		t.Error("the discovery advertises notes:write, a name no operation has")
	}
}
