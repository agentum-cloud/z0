// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// MCP-auth-sec-16, MCP-auth-sec-19, RFC 8252 8.6: a client a person, an agent or a service created through the API is not the operator's: the Hook writes
// the source api whatever the body says (static is the operator's alone, dynamic is made by POST /register), and the consent page presents such a client
// as one that made itself known; a client of the operator is presented as the operator's. Either has the warning when every redirect address is on the device.
func TestAClientCreatedThroughTheAPIIsPresentedAsMadeByItself_Spec_MCPauthsec19(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{}.Hook()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	made := func(kind z0.Kind, body map[string]any, redirects ...string) cfx {
		t.Helper()
		list := make([]any, len(redirects))
		for i, r := range redirects {
			list[i] = r
		}
		rec := map[string]any{"name": "Notes", "redirect_uris": list, "allowed_scopes": "notes:read", "token_endpoint_auth_method": authNone, "kind_ceiling": "agent", "trusted": false, "pkce_required": true, "signup_mode": signupModeClosed}
		for k, v := range body {
			rec[k] = v
		}
		if err := hook(context.Background(), z0.Request{Op: z0.OpCreate, Kind: kind, Actor: "u"}, rec); err != nil {
			t.Fatal(err)
		}
		source, _ := rec["source"].(string)
		if source != sourceAPI {
			t.Fatalf("a client of %s with a body %v has the source %q", kind, body, source)
		}
		return newClient(t, pool, func(o *cOpts) { o.source, o.redirects, o.ceiling, o.name = source, redirects, "agent", "Notes" })
	}
	for _, kind := range []z0.Kind{z0.KindPerson, z0.KindAgent, z0.KindService} {
		for _, body := range []map[string]any{nil, {"source": sourceStatic}, {"source": sourceDynamic}, {"source": "operator"}} {
			made(kind, body, cb)
		}
	}
	body := consentPage(t, m, made(z0.KindPerson, map[string]any{"source": sourceStatic}, cb))
	if !strings.Contains(body, `id="self_registered"`) || strings.Contains(body, `id="local_only"`) {
		t.Errorf("a client of a person with a web redirect address: %s", body)
	}
	body = consentPage(t, m, made(z0.KindPerson, map[string]any{"source": sourceStatic}, "http://127.0.0.1/cb"), "redirect_uri", "http://127.0.0.1:5000/cb")
	if !strings.Contains(body, `id="self_registered"`) || !strings.Contains(body, `id="local_only"`) || !strings.Contains(body, "Another program on this device") {
		t.Errorf("a client of a person with only a loopback redirect address: %s", body)
	}
	operator := newClient(t, pool, func(o *cOpts) { o.redirects = []string{"http://127.0.0.1/cb"} })
	body = consentPage(t, m, operator, "redirect_uri", "http://127.0.0.1:5000/cb")
	if strings.Contains(body, `id="self_registered"`) || !strings.Contains(body, `id="local_only"`) {
		t.Errorf("a client of the operator: %s", body)
	}
}

// With the module's own table of consents a person says yes to an assistant that the deploy or an owner added, and to none that is known by its document alone.
func TestADocumentClientGetsNoConsentByTheModulesTable(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true, func(string) z0.Option {
		return platformtest.Fixture([]byte(strings.Replace(RigSeed(nil, nil), RigEntry("oauth_grant"), grantTable(), 1)))
	})
	signed(t, r.m, "ann@example.com", goodPassword, true)
	_, chal := pkce()
	if code, w := newAgent(t, r.m).code(r.client(), "ann@example.com", chal); code != "" || w.Code != http.StatusForbidden || countWhere(t, r.pool, "oauth_grants", "true") != 0 {
		t.Errorf("a client known by its document: %d %v", w.Code, w.Header())
	}
	for _, source := range []string{sourceStatic, sourceAPI, sourceDynamic} {
		c := newClient(t, r.pool, func(o *cOpts) { o.source, o.ceiling = source, "agent" })
		exec(t, r.pool, `UPDATE oauth_clients SET created_kind = 'person' WHERE client_id = $1`, c.id)
		if code, w := newAgent(t, r.m).code(c, "ann@example.com", chal); (code != "") != (source != sourceDynamic) {
			t.Errorf("a client that is %s: %q %d %v", source, code, w.Code, w.Header())
		}
	}
}
