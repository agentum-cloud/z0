// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The first sight of the max-age (after the upgrade that makes the table) starts the horizon at then plus the value seen, not at none: an
// answer the module sent before the table existed announced it too.
func TestTheFirstSightStartsTheHorizon(t *testing.T) {
	r, _, _ := keysRig(t)
	if c, _, h := r.do(t, "GET", "/.well-known/jwks.json", "", ""); c != 200 || h.Get("Cache-Control") != "public, max-age=600" {
		t.Fatalf("the JWKS: %d %q", c, h.Get("Cache-Control"))
	}
	if n := r.count(t, `SELECT count(*) FROM identity.signing_horizon WHERE max_age_ms = 600000 AND horizon BETWEEN now() + interval '590 seconds' AND now() + interval '601 seconds'`); n != 1 {
		t.Errorf("the first sight left no horizon of now plus the max-age")
	}
}

// Rotate asks the horizon again in its own transaction: a next key past its not_before still waits for a horizon that is later.
func TestRotateWaitsForTheHorizon(t *testing.T) {
	r, _, _ := keysRig(t)
	ctx := context.Background()
	if _, err := r.m.AddNextKey(ctx, "RS256"); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET not_before = now() - interval '1 second' WHERE status = 'next'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if _, err := r.m.Rotate(ctx, "RS256"); !errors.Is(err, identity.ErrKeyNotPublished) {
		t.Fatalf("rotate before the horizon: %v, want ErrKeyNotPublished", err)
	}
	r.exec(t, `UPDATE identity.signing_horizon SET horizon = now() - interval '1 second'`)
	if _, err := r.m.Rotate(ctx, "RS256"); err != nil {
		t.Fatalf("rotate after the horizon: %v", err)
	}
}

// A client that fetched the JWKS while max-age was 100 s may hold it for 100 s after, whatever the setting says since: a key made after the
// lowering to 10 s must wait for the end of that answer (the horizon), not 10 s. Once the horizon has passed the lowered value rules. The
// row is lowered and the key made at once, so the snapshot of this instance (a second behind the stored row) cannot be what the create reads.
func TestAKeyMadeAfterALoweringWaitsForTheAnswersStillCached(t *testing.T) {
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
	if c, _, h := r.do(t, "GET", "/.well-known/jwks.json", "", ""); c != 200 || h.Get("Cache-Control") != "public, max-age=100" {
		t.Fatalf("the first answer: %d %q", c, h.Get("Cache-Control"))
	}
	set("10000")
	create := func() {
		t.Helper()
		if c, nxt, _ := r.do(t, "POST", "/signing_keys", s(tk, "access_token"), `{"alg":"RS256"}`); c != 201 {
			t.Fatalf("create: %d %v", c, nxt)
		}
	}
	waits := func(from, to string) {
		t.Helper()
		if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'next' AND not_before - now() BETWEEN interval '`+from+`' AND interval '`+to+`'`); n != 1 {
			t.Errorf("not_before is not between %s and %s from now", from, to)
		}
	}
	create()
	waits("90 seconds", "101 seconds") // the old answer is held until 100 s after it was sent
	if _, _, h := r.do(t, "GET", "/.well-known/jwks.json", "", ""); h.Get("Cache-Control") != "public, max-age=10" {
		t.Errorf("the JWKS announces %q, want the stored 10 s", h.Get("Cache-Control"))
	}
	if _, err := pool.Exec(ctx, `UPDATE identity.signing_horizon SET horizon = now() - interval '1 second'; ALTER TABLE signing_keys DISABLE TRIGGER USER; DELETE FROM signing_keys WHERE status = 'next'; ALTER TABLE signing_keys ENABLE TRIGGER USER`); err != nil {
		t.Fatal(err)
	}
	create()
	waits("5 seconds", "12 seconds") // no answer of 100 s is held any more
}
