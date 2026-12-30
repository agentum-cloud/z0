// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"slices"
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
