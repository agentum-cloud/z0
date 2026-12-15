// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A { or a } in the Prefix would be read as a wildcard of a pattern: Config.check refuses it (18.37).
func TestPrefixWithBracesRefused(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"/au{th}", "/auth/{id}", "/a}"} {
		if err := (Config{Prefix: p, Resource: "https://api.example.com"}).check(); err == nil {
			t.Errorf("Prefix %q accepted", p)
		}
	}
	if err := (Config{Prefix: "/auth", Resource: "https://api.example.com"}).check(); err != nil {
		t.Errorf("/auth refused: %v", err)
	}
}

// 18.37 L2: a Prefix on the path of a resource (/api_keys, the plural of the keys core serves) is a start error: the module's /api_keys/login
// would sit under core's /api_keys/{id}. The start refuses, names the route, and gives no app (nothing serves); it never panics.
func TestAPrefixOnTheKeysPathIsAStartError(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m, err := New(context.Background(), pool, Config{Prefix: "/api_keys", Resource: "https://api.example.com", SignupOpen: true})
	if err != nil {
		t.Fatalf("New with the Prefix /api_keys: %v", err)
	}
	t.Cleanup(m.Close)
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	app, err := z0.New(m.Resources(), m.Plugin(), z0.WithPool(pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"), z0.WithSeed([]byte(`[`+keyEntry(moduleKeyRow)+`]`)))
	if app != nil {
		app.Close()
	}
	if err == nil || app != nil || !strings.Contains(err.Error(), "/api_keys/login") || !strings.Contains(err.Error(), "not one a module may take") {
		t.Fatalf("the start with the Prefix /api_keys: app %v, error %v; want no app and the refusal of the route /api_keys/login", app != nil, err)
	}
}
