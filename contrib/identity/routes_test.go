// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "testing"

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
