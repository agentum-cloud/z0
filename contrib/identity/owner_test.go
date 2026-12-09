// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"
)

// `init --owner` (15.7 S34): an unknown address makes a user with a verified address; a verified user, by address or by id, is the owner as
// it is; an unverified, a disabled or an unknown one is refused, and nothing is made for a refusal.
func TestOwnerLookup(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ctx := context.Background()

	id, created, err := m.ownerLookup(ctx, "Ann@Example.com")
	if err != nil || !created || id == "" {
		t.Fatalf("an unknown address: %q %v %v", id, created, err)
	}
	a, hash, ok, err := m.account(ctx, "ann@example.com")
	if err != nil || !ok || a.ID != id || a.EmailVerifiedAt == nil || hash != "" {
		t.Fatalf("the user made: %+v hash %q %v %v (verified, no password)", a, hash, ok, err)
	}
	if again, created, err := m.ownerLookup(ctx, "ann@example.com"); err != nil || created || again != id {
		t.Errorf("the verified user by address: %q %v %v, want %q", again, created, err, id)
	}
	if byID, created, err := m.ownerLookup(ctx, id); err != nil || created || byID != id {
		t.Errorf("the verified user by id: %q %v %v, want %q", byID, created, err, id)
	}

	u, err := m.CreateUser(appCtx(m), "bob@example.com", false)
	if err != nil {
		t.Fatal(err)
	}
	for name, arg := range map[string]string{"unverified by address": "bob@example.com", "unverified by id": u.ID} {
		if got, _, err := m.ownerLookup(ctx, arg); err == nil || got != "" || !strings.Contains(err.Error(), "not verified") {
			t.Errorf("%s: %q %v, want a refusal", name, got, err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ownerLookup(ctx, "ann@example.com"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("a disabled user: %v", err)
	}
	for name, arg := range map[string]string{"an id nobody has": "00000000-0000-4000-8000-000000000000", "not an address": "not an id", "a bad address": "a@b"} {
		if got, created, err := m.ownerLookup(ctx, arg); err == nil || got != "" || created {
			t.Errorf("%s: %q %v %v, want a refusal", name, got, created, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil || n != 2 {
		t.Errorf("users after the refusals: %d %v, want 2", n, err)
	}
}
