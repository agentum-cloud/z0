// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// The module has no rule of its own: with no policy the settings are closed over every road, a token with every scope included, so that
// who may read, propose, confirm or reveal is only ever the rows of a policy.
func TestWithNoPolicyTheSettingsAreClosed(t *testing.T) {
	app, err := z0.New([]z0.Interface{settings.Setting{}},
		append(settings.Options(), z0.WithSettings(maxPage), z0.InMemory(), z0.WithAuth(aud, verifyAll, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/settings", ""}, {"GET", "/settings/" + id, ""},
		{"POST", "/settings", `{"key":"shop.api.max_page","value":"60"}`},
		{"PATCH", "/settings/" + id, `{"proposal":"none","proposed_value":"60"}`}, // a confirm
		{"PATCH", "/settings/" + id, `{"proposal":"rejected"}`},                   // a reject
		{"DELETE", "/settings/" + id, ""},
		{"POST", "/batch", `{"operations":[{"resource":"settings","op":"create","body":{"key":"shop.api.max_page","value":"60"}}]}`},
	} {
		for _, tok := range []string{"admin", "reveal"} {
			if code, body := do(t, ts.URL, tok, c.method, c.path, c.body); code != 403 && code != 404 && code != 428 || strings.Contains(body, `"id":"`) {
				t.Errorf("%s %s as %s: %d %s, want a refusal (428: a write names an ETag first; no record can exist, the create is closed)", c.method, c.path, tok, code, body)
			}
		}
	}
	if get := maxPage.Get(t.Context()); get != 50 {
		t.Errorf("the setting is %d, want the default", get)
	}
}
