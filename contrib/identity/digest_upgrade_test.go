// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// The upgrade of docs/identity.md "Upgrading to the key digest column": a database as the release before it left it (the keys' digests in
// identity.key_digest, api_keys.digest empty) is refused at New; the file 20261220000000 applied moves every digest into api_keys.digest
// and drops the table; a key minted before verifies with its kind, RFC 7009 revoke ends it, a row with no digest row never verifies, and
// the stored form is core's: the lowercase hex of the SHA-256 of the whole key.
func TestAKeyMintedBeforeTheDigestColumnStillVerifies(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test applies the migrations of an upgrade
	ctx := context.Background()
	pool := newDBAt(t, nil, "testdata/schema_before_digest.sql", "20261219000003_identity_signing_key_declared.sql")
	const uid = "00000000-0000-4000-8000-0000000000a1"
	exec(t, pool, `INSERT INTO users (id, version, created_at, updated_at, email, email_key, email_verified_at) VALUES ($1, 1, now(), now(), 'old@example.com', 'old@example.com', now())`, uid)
	// a key as the old trigger path stored it: the Hook sent the hex digest, the trigger moved it into identity.key_digest and emptied the column
	old := func(name string, kind any) string {
		key, d := newToken(prefixKey)
		exec(t, pool, `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor, prefix, scopes, audience, kind, digest, minted_by_token)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, $3, 'notes:read', $4, $5, encode($6, 'hex'), '')`, name, uid, key[:10], tokResource, kind, d)
		return key
	}
	agent := old("agent", "agent")
	service := old("service", nil) // no kind on the key: the one of the digest row is kept (coalesce)
	exec(t, pool, `UPDATE identity.key_digest SET kind = 'service' WHERE key_id = (SELECT id FROM api_keys WHERE name = 'service')`)
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE digest = ''`); n != 2 {
		t.Fatalf("the old trigger left %d empty digests, want 2", n)
	}
	// a row with no digest row (made by the app's own SQL with the trigger off): it never verified
	exec(t, pool, `ALTER TABLE api_keys DISABLE TRIGGER api_keys_digest_move`)
	exec(t, pool, `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor, prefix, scopes, audience, digest, minted_by_token)
		VALUES (gen_random_uuid(), 1, now(), now(), 'bare', $1, 'z0k_bare00', 'notes:read', $2, '', '')`, uid, tokResource)
	exec(t, pool, `ALTER TABLE api_keys ENABLE TRIGGER api_keys_digest_move`)

	_, err := New(ctx, pool, Config{Prefix: "/auth", Resource: tokResource})
	if err == nil || !strings.Contains(err.Error(), keyDigestMigration) {
		t.Fatalf("New on the database before the migration: %v", err)
	}
	if !strings.Contains(err.Error(), "BEFORE z0 migrate diff") { // the message names the order
		t.Errorf("the refusal does not say to apply the file before migrate diff: %v", err)
	}
	// the order the docs forbid: what `migrate diff` writes for the two columns fails on the keys that exist, so the file goes first
	for _, stmt := range []string{`ALTER TABLE api_keys ADD COLUMN status text NOT NULL`, `CREATE UNIQUE INDEX api_keys_digest_key ON api_keys (digest) WHERE (deleted_at IS NULL)`} {
		if _, err := pool.Exec(ctx, stmt); err == nil {
			t.Fatalf("%q works on a database that holds keys: the file needs no order before diff", stmt)
		}
	}
	sql, err := migrations.ReadFile("migrations/" + keyDigestMigration)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, string(sql))
	exec(t, pool, `ALTER TABLE identity.mfa ADD COLUMN IF NOT EXISTS failed_at timestamptz NULL`) // a later file than the ones this test applies; New checks it
	marks, err := migrations.ReadFile("migrations/20261231000000_identity_user_marks.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, string(marks))
	sessions, err := migrations.ReadFile("migrations/20261231000002_identity_sessions.sql") // New checks it too (the session is a stored record)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, string(sessions))
	minter, err := migrations.ReadFile("migrations/" + keyMinterMigration) // New checks it too (the key's minter is a stored check)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, string(minter))
	for _, f := range []string{"20261231000005_identity_mfa_fields.sql", mfaFieldsMigration, loginMigration, signupMigration, doorProofMigration, edgesMigration, "20270101000004_identity_session_extend.sql", predicatesMigration} { // New checks them too (the second factor of a user is read from three columns; a sign-up's proof keeps its pair in two; a door's proof works once)
		mfaFields, err := migrations.ReadFile("migrations/" + f)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, pool, string(mfaFields))
	}
	// the columns are the ones diff writes (status NOT NULL, digest nullable), so diff has nothing left to add
	if n := count(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'api_keys' AND ((column_name = 'status' AND is_nullable = 'NO') OR (column_name = 'digest' AND is_nullable = 'YES'))`); n != 2 {
		t.Errorf("after the file the columns status and digest are not as diff writes them: %d of 2", n)
	}

	m := tokModule(t, pool)
	for key, kind := range map[string]z0.Kind{agent: z0.KindAgent, service: z0.KindService} {
		p, err := m.Verify(ctx, key)
		if err != nil || p.Kind != kind || p.Actor != uid {
			t.Errorf("the key made before: %+v %v, want kind %q", p, err, kind)
		}
		// the stored form is core's: lowercase hex of the SHA-256 of the whole key
		if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE digest = $1 AND status = 'active'`, hex.EncodeToString(digestOf(key))); n != 1 {
			t.Errorf("the digest of the key made before is not its hex SHA-256 with status active: %d", n)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE name = 'bare' AND digest IS NULL AND status = 'pending'`); n != 1 {
		t.Errorf("the row with no digest row is not a pending key with no digest: %d", n)
	}
	if n := count(t, pool, `SELECT (to_regclass('identity.key_digest') IS NOT NULL)::int + (to_regclass('public.api_keys_digest_key') IS NULL)::int`); n != 0 {
		t.Errorf("after the migration the table key_digest must be gone and the unique index of the digest there: %d", n)
	}
	// RFC 7009: the revoke of the key ends it (a soft delete), the other key is untouched; a digest that no key has changes nothing
	if code, _, _ := formPost(m, "/auth/revoke", "token", agent); code != 200 {
		t.Errorf("revoke of the key made before: %d", code)
	}
	if _, err := m.Verify(ctx, agent); err == nil {
		t.Error("a revoked key made before still verifies")
	}
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE name = 'agent' AND deleted_at IS NOT NULL`); n != 1 {
		t.Errorf("the revoked key is not deleted: %d", n)
	}
	if _, err := m.Verify(ctx, service); err != nil {
		t.Errorf("the other key after a revoke: %v", err)
	}
	if _, err := m.Verify(ctx, "z0k_"+strings.Repeat("a", 43)); err == nil {
		t.Error("a key nobody made verifies")
	}
}
