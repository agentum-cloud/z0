// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

type localProvider struct {
	z0.Schema
	scopes []string
}

func (*localProvider) Fields() []z0.Field { return nil }

func (p *localProvider) OAuthProvider() (string, []string) {
	return "https://issuer.example/tenant", p.scopes
}

func TestSetupUsesProviderScopesAfterBind(t *testing.T) {
	t.Parallel()
	p := &localProvider{}
	host := z0.Host{Resource: "https://api.example/branch", AuthorizationServers: []string{"https://issuer.example/tenant"}, Scopes: []string{"notes:delete"}, Schemas: []z0.Interface{p}}
	read := serverOf(host)
	p.scopes = []string{"openid", "email"}
	config := read()
	if config == nil || config.Resource != host.Resource || !config.Mounted || !slices.Equal(config.Scopes, []string{"email", "openid"}) || p.scopes[0] != "openid" || config.Provider != host.AuthorizationServers[0] {
		t.Fatalf("provider after bind: %+v", config)
	}
	host.Schemas = nil
	host.MCPDisabled = true
	if config := serverOf(host)(); config == nil || config.Mounted || config.Provider != "" || len(config.Scopes) != 0 || !slices.Equal(config.Issuers, host.AuthorizationServers) {
		t.Errorf("external provider with MCP off: %+v", config)
	}
	if serverOf(z0.Host{})() != nil {
		t.Error("no configured audience")
	}
}

type describedProvider struct{ *localProvider }

func (p describedProvider) OAuthScopeDescriptions(_ context.Context, yield func(string, string, string)) {
	yield("notes:read", "View note", "Private note description")
}

func TestScopeDescriptionsRequireAPersonAndStayOutOfConfig(t *testing.T) {
	t.Parallel()
	p := &localProvider{scopes: []string{"notes:read"}}
	host := z0.Host{Resource: "https://api.example/branch", Schemas: []z0.Interface{p}}
	if serverOf(host)().ScopeDescriptions != "" {
		t.Fatal("an older provider advertised the read")
	}
	host.Schemas = []z0.Interface{describedProvider{p}}
	c := serverOf(host)()
	b, err := json.Marshal(c)
	if err != nil || c.ScopeDescriptions != scopePath || strings.Contains(string(b), "Private note") {
		t.Fatal("shared configuration exposed text or omitted the path")
	}
	for _, mark := range []string{"", "someone"} {
		r := httptest.NewRequest(http.MethodGet, "/shop/app/api"+scopePath, nil)
		if mark != "" {
			r.Header.Set(personHeader, mark)
		}
		w := httptest.NewRecorder()
		serveScopeDescriptions(w, r, c)
		if w.Code != http.StatusUnauthorized || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "Private note") {
			t.Errorf("anonymous read with mark %q: status %d", mark, w.Code)
		}
	}
}
