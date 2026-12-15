// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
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

// 18.37 L2: a Prefix on the path of a resource (/api_keys, the plural of the keys core serves) is refused at the start or starts; it never panics.
func TestAPrefixOnTheKeysPathNeverPanics(t *testing.T) {
	t.Parallel()
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("the start with the Prefix /api_keys panicked: %v", p)
		}
	}()
	pool := newDB(t, nil)
	m, err := New(context.Background(), pool, Config{Prefix: "/api_keys", Resource: "https://api.example.com", SignupOpen: true})
	if err != nil {
		return
	}
	t.Cleanup(m.Close)
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	app, err := z0.New(m.Resources(), m.Plugin(), z0.WithPool(pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"), z0.WithSeed([]byte(`[`+keyEntry(moduleKeyRow)+`]`)))
	if err == nil {
		app.Close()
	}
	t.Logf("the start with the Prefix /api_keys: %v", err)
}
