// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"
	"time"
)

// A retired key keeps the end it was given, and no key row is ever deleted (the keys of a JWKS in a cache must stay known).
func TestARetiredKeyKeepsItsEndAndNoKeyIsDeleted(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithJWKSMaxAge(0), WithRetiredKeyWindow(time.Hour))
	ctx := appCtx(m)
	if _, err := m.AddNextKey(ctx, "RS256"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Rotate(ctx, "RS256"); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`UPDATE signing_keys SET published_until = published_until + interval '1 year' WHERE status = 'retired'`,
		`UPDATE signing_keys SET published_until = now() WHERE status = 'retired'`,
		`DELETE FROM signing_keys WHERE status = 'retired'`,
		`DELETE FROM signing_keys WHERE status = 'active'`,
	} {
		if _, err := pool.Exec(ctx, sql); err == nil {
			t.Errorf("%s was accepted", sql)
		}
	}
}
