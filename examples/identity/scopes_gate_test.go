// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Needs PostgreSQL like provider_policy_test.go (Z0_TEST_PG, default 127.0.0.1:5464); the test fails when none answers.
package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The gate of the scopes of the example, which gives none by hand: the scopes its discovery document advertises are the ones z0 derives for its own
// resources and those of its modules, no more and no fewer. The three OpenID names are the provider's own.
func TestTheDiscoveryOfTheExampleAdvertisesTheScopesZ0Derives(t *testing.T) {
	t.Parallel()
	opts, err := options("http://localhost:8080", "")
	if err != nil {
		t.Fatal(err)
	}
	scopes, err := z0.Scopes(types, opts...)
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(types, append(opts, z0.WithPool(migrated(t)), z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/.well-known/openid-configuration", nil))
	var doc struct {
		Scopes []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != 200 {
		t.Fatalf("discovery: %d %s %v", w.Code, w.Body, err)
	}
	got := slices.DeleteFunc(slices.Clone(doc.Scopes), func(s string) bool { return slices.Contains([]string{"openid", "email", "offline_access"}, s) })
	want := slices.DeleteFunc(slices.Clone(scopes), func(s string) bool { return strings.HasPrefix(s, "routes:userinfo") }) // who holds openid has them
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("scopes_supported minus the OpenID names:\n%v\nz0.Scopes:\n%v", got, want)
	}
	for _, name := range []string{"notes:read", "notes:list", "notes:create", "notes:update", "notes:patch", "notes:delete",
		"flow_versions:requirements", "flow_versions:preview", "flow_versions:skips", "api_keys:create", "passkeys:delete", "sessions:list", "invitations:create", "login_identities:delete"} {
		if !slices.Contains(got, name) {
			t.Errorf("the discovery does not advertise %s", name)
		}
	}
	if slices.Contains(got, "notes:write") {
		t.Error("the discovery advertises notes:write, a name no operation has")
	}
}
