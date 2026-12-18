// Needs PostgreSQL like provider_policy_test.go (Z0_TEST_PG, default 127.0.0.1:5464); the test fails when none answers.
package main

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The gate of the scopes of the example (wave 5, story scope): the scopes its discovery document advertises are the ones z0 derives for its
// resources and the module's routes, no more and no fewer (a key's scopes, api_keys:create and the others, are core's like any resource's). The four OpenID names are the
// provider's own.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheDiscoveryOfTheExampleAdvertisesTheScopesZ0Derives(t *testing.T) {
	scopes, err := z0.Scopes(resources())
	if err != nil {
		t.Fatal(err)
	}
	r := newRigScopes(t, nil, scopes...) // the discovery is a Route of the module: asked of the assembled app
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/.well-known/openid-configuration", nil))
	var doc struct {
		Scopes []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != 200 {
		t.Fatalf("discovery: %d %s %v", w.Code, w.Body, err)
	}
	oidc := []string{"openid", "email", "profile", "offline_access"}
	got := slices.DeleteFunc(slices.Clone(doc.Scopes), func(s string) bool { return slices.Contains(oidc, s) })
	withPlugin, err := z0.Scopes(resources(), r.m.Plugin())
	if err != nil {
		t.Fatal(err)
	}
	// and the scopes of the module's routes behind the token (routes:userinfo...), which identity.New adds to WithScopes with its resources' names
	want := append(slices.Clone(scopes), slices.DeleteFunc(slices.Clone(withPlugin), func(s string) bool { return !strings.HasPrefix(s, "routes:") })...)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("scopes_supported minus the OpenID names:\n%v\nz0.Scopes:\n%v", got, want)
	}
	for _, name := range []string{"notes:read", "notes:list", "notes:create", "notes:update", "notes:patch", "notes:delete"} {
		if !slices.Contains(got, name) {
			t.Errorf("the discovery does not advertise %s", name)
		}
	}
	if slices.Contains(got, "notes:write") {
		t.Error("the discovery advertises notes:write, a name no operation has")
	}
	// the module's resources reach the app through its plugin (Plugin.Schemas): every name z0 derives for them is among the scopes main gives the
	// module, so a login carries it and a key or a client may (deferred "G7 P2–P4 leftovers"); a route's own name (routes:<ID>) is not a resource's
	for _, name := range withPlugin {
		if !strings.HasPrefix(name, "routes:") && !slices.Contains(scopes, name) {
			t.Errorf("the module's scope %s is not among the scopes the example derives", name)
		}
	}
	for _, name := range []string{"api_keys:create", "passkeys:delete", "sessions:list", "invitations:create", "login_identities:delete"} {
		if !slices.Contains(scopes, name) {
			t.Errorf("the example derives no %s", name)
		}
	}
}
