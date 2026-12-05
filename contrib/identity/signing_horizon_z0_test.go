// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// A client may hold the JWKS for the max-age the JWKS announced, and a key made after a lowering of that setting must wait for what was
// announced, not for what this instance's snapshot (a second behind the stored row) still says. The row is lowered from 100 s to 10 s
// and the key made at once: its not_before and the Cache-Control of the JWKS both follow the stored row, in the transaction of the write.
// (When the poll happens to run between the update and the create the snapshot has caught up and the test cannot tell: it never fails
// by chance, and fails nearly every run against a create that reads the snapshot.)
func TestAKeyMadeAfterALoweringWaitsForTheStoredMaxAge(t *testing.T) {
	pool := identity.NewDB(t, nil)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE setting_rows (id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
		created_by text, created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text, key text NOT NULL, value text NOT NULL, status text NOT NULL);
		CREATE UNIQUE INDEX setting_rows_key_key ON setting_rows (key) WHERE deleted_at IS NULL;
		CREATE TABLE z0_operator_log (id uuid PRIMARY KEY, at timestamptz NOT NULL, actor text NOT NULL, kind text NOT NULL, action text NOT NULL, key text NOT NULL,
			old_digest text, new_digest text, reason text NOT NULL, request_id text);
		CREATE TABLE notes (id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
		created_by text, created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text, name text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	set := func(ms string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO setting_rows (id, version, created_at, updated_at, key, value, status)
			VALUES (gen_random_uuid(), 1, now(), now(), 'identity.keys.jwks_max_age', $1, 'active')
			ON CONFLICT (key) WHERE deleted_at IS NULL DO UPDATE SET value = $1`, ms); err != nil {
			t.Fatal(err)
		}
	}
	set("100000")
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	m, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true, Issuer: "http://localhost"},
		identity.WithScopes("notes:read", "notes:write"), identity.WithKeyEncryptionKey(kek))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	rows := &keyRows{}
	rows.create.Store(true)
	app, err := z0.New(append(m.Resources(), Note{}, SettingRow{}),
		append(m.Options(), z0.WithPool(pool), z0.WithRules(rows.rules), z0.WithSettingsResource("setting_rows"), z0.WithAuth(resource, m.Verify, m.Issuer()))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	r := &tokRig{pool: pool, m: m, srv: httptest.NewServer(app)}
	t.Cleanup(r.srv.Close)
	_, tk := r.user(t, "ann@example.com")
	settle() // the snapshot holds 100 s
	set("10000")
	c, nxt, _ := r.do(t, "POST", "/signing_keys", s(tk, "access_token"), `{"alg":"RS256"}`)
	if c != 201 {
		t.Fatalf("create: %d %v", c, nxt)
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'next' AND not_before - now() BETWEEN interval '5 seconds' AND interval '12 seconds'`); n != 1 {
		t.Errorf("not_before is not the stored 10 s from now")
	}
	if _, _, h := r.do(t, "GET", "/.well-known/jwks.json", "", ""); h.Get("Cache-Control") != "public, max-age=10" {
		t.Errorf("the JWKS announces %q, want the stored 10 s", h.Get("Cache-Control"))
	}
}
