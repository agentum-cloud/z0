// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"slices"
	"sync"

	"github.com/agentum-cloud/z0"
)

type serverConfig struct {
	Resource string   `json:"resource"`
	Issuers  []string `json:"issuers"`
	Mounted  bool     `json:"mounted"`
	Provider string   `json:"provider,omitempty"`
	Scopes   []string `json:"scopes,omitempty"`
}

// Read provider metadata after all plugins have bound. The catalogue can include
// more operations than a particular issuer supports. Never contact external issuers.
func serverOf(h z0.Host) func() *serverConfig {
	c := serverConfig{Resource: h.Resource, Issuers: append([]string{}, h.AuthorizationServers...), Mounted: !h.MCPDisabled}
	type provider interface{ OAuthProvider() (string, []string) }
	var local provider
	for _, schema := range h.Schemas {
		if p, ok := schema.(provider); ok {
			local = p
			break
		}
	}
	return sync.OnceValue(func() *serverConfig {
		if c.Resource == "" {
			return nil
		}
		out := c
		if local != nil {
			out.Provider, out.Scopes = local.OAuthProvider()
			out.Scopes = slices.Sorted(slices.Values(out.Scopes))
		}
		return &out
	})
}
