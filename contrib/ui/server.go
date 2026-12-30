// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"

	"github.com/agentum-cloud/z0"
)

type keyIssuer interface {
	WebKeyReady() bool
	WebKey(http.ResponseWriter, *http.Request, http.Handler)
}

const scopePath = "/_scope_descriptions"

type scopeProvider interface {
	OAuthScopeDescriptions(context.Context, func(string, string, string))
}

type serverConfig struct {
	descriptions      scopeProvider
	ScopeDescriptions string `json:"scopeDescriptions,omitempty"`
	key               keyIssuer
	Activity          bool     `json:"activity,omitempty"`
	KeySession        string   `json:"keySession,omitempty"`
	WebKeys           bool     `json:"webKeys,omitempty"`
	Resource          string   `json:"resource"`
	Issuers           []string `json:"issuers"`
	Mounted           bool     `json:"mounted"`
	Provider          string   `json:"provider,omitempty"`
	Scopes            []string `json:"scopes,omitempty"`
}

// Read provider metadata after all plugins have bound. The catalogue can include
// more operations than a particular issuer supports. Never contact external issuers.
func serverOf(h z0.Host) func() *serverConfig {
	c := serverConfig{Resource: h.Resource, Issuers: append([]string{}, h.AuthorizationServers...), Mounted: !h.MCPDisabled}
	type provider interface{ OAuthProvider() (string, []string) }
	var local provider
	for _, schema := range h.Schemas {
		if k, ok := schema.(keyIssuer); ok && k.WebKeyReady() {
			c.key = k
		}
		if p, ok := schema.(provider); ok {
			local = p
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
			if d, ok := local.(scopeProvider); ok && out.Provider != "" {
				out.ScopeDescriptions, out.descriptions = scopePath, d
			}
		}
		return &out
	})
}

func serveMCPReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["before"]) > 1 || len(q["instance"]) > 1 || q.Has("instance") != q.Has("before") {
		http.Error(w, "bad cursor", http.StatusBadRequest)
		return
	}
	var cursor uint64
	if q.Has("before") {
		n, err := strconv.ParseUint(q.Get("before"), 10, 64)
		if err != nil || n == 0 || q.Get("instance") == "" {
			http.Error(w, "bad cursor", http.StatusBadRequest)
			return
		}
		cursor = n
	}
	page, err := z0.RecentMCP(r.Context(), cursor)
	switch {
	case errors.Is(err, z0.ErrForbidden):
		http.Error(w, "forbidden", http.StatusForbidden)
	case err != nil:
		http.Error(w, "report unavailable", http.StatusServiceUnavailable)
	case cursor != 0 && page.Instance != q.Get("instance"):
		http.Error(w, "different instance", http.StatusConflict)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	}
}

// The shared configuration holds only the path and provider. Render words
// for the current person even when no Z0-Person header was sent.
func serveScopeDescriptions(w http.ResponseWriter, r *http.Request, c *serverConfig) {
	w.Header().Set("Cache-Control", "no-store")
	if c == nil || c.descriptions == nil {
		http.NotFound(w, r)
		return
	}
	if _, ok := z0.PrincipalFrom(r.Context()); !ok || anothersPage(r) {
		refuseAnothersPage(w)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	type row struct {
		Code        string `json:"code"`
		Label       string `json:"label,omitempty"`
		Description string `json:"description,omitempty"`
	}
	scopes := make([]row, 0, len(c.Scopes))
	c.descriptions.OAuthScopeDescriptions(r.Context(), func(code, label, description string) {
		scopes = append(scopes, row{code, label, description})
	})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string][]row{"scopes": scopes})
}
