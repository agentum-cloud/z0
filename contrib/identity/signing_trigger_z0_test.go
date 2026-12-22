// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
	"testing"
)

// The database keeps what the rows of the API do not: a key row is never deleted nor soft-deleted (a client may hold a JWKS that lists it), and a
// published_until, once set, never changes, whatever writes to the table.
func TestTheTriggerKeepsTheKeyRowsAndTheirEnd(t *testing.T) {
	t.Parallel()
	r, _, _ := keysRig(t)
	ctx := context.Background()
	refused := func(what, q, want string) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, q); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want a refusal that says %q", what, err, want)
		}
	}
	refused("a raw delete", `DELETE FROM signing_keys WHERE status = 'active'`, "never deleted")
	refused("a delete of every row", `DELETE FROM signing_keys`, "never deleted")
	r.exec(t, `UPDATE signing_keys SET status = 'retired', published_until = now() + interval '1 hour' WHERE status = 'active'`)
	refused("a later published_until", `UPDATE signing_keys SET published_until = now() + interval '2 hours' WHERE status = 'retired'`, "never changes")
	refused("a published_until taken away", `UPDATE signing_keys SET published_until = NULL WHERE status = 'retired'`, "published_until for a retired key only")
	refused("a soft delete", `UPDATE signing_keys SET deleted_at = now() WHERE status = 'retired'`, "never deleted")
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'retired'`); n != 1 {
		t.Errorf("the retired key is gone or changed: %d", n)
	}
}

// The database gives a next key its not_before on its own clock, whatever the inserter says: the later of now() plus the max-age last seen
// and the horizon; and it makes no key active before the later of its not_before and the horizon.
func TestTheTriggerGivesTheNotBeforeAndHoldsTheRotate(t *testing.T) {
	t.Parallel()
	r, _, _ := keysRig(t)
	ctx := context.Background()
	r.exec(t, `INSERT INTO signing_horizon (singleton, max_age_ms, horizon) VALUES ('one', 100000, now() - interval '1 hour')`)
	ins := `INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
		SELECT gen_random_uuid(), 1, now(), now(), 'k-' || gen_random_uuid(), 'RS256', public_jwk, private_enc, 'next', now() - interval '1 day'
		FROM signing_keys WHERE status = 'active'`
	r.exec(t, ins)
	waits := func(what, from, to string) {
		t.Helper()
		if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'next' AND not_before - now() BETWEEN interval '`+from+`' AND interval '`+to+`'`); n != 1 {
			t.Errorf("%s: not_before is not between %s and %s from now", what, from, to)
		}
	}
	waits("a next key inserted with a not_before of yesterday", "95 seconds", "100 seconds") // now() plus the 100 s last seen
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET not_before = now() - interval '1 second' WHERE status = 'next';
		ALTER TABLE signing_keys ENABLE TRIGGER USER; UPDATE signing_horizon SET horizon = now() + interval '1 hour'`)
	rotate := `UPDATE signing_keys SET status = 'retired', published_until = now() WHERE status = 'active'; UPDATE signing_keys SET status = 'active' WHERE status = 'next'`
	if _, err := r.pool.Exec(ctx, rotate); err == nil || !strings.Contains(err.Error(), "not been published") {
		t.Errorf("a key made active before the horizon: %v", err)
	}
	r.exec(t, `DELETE FROM signing_horizon; ALTER TABLE signing_keys DISABLE TRIGGER USER; DELETE FROM signing_keys WHERE status = 'next'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	r.exec(t, strings.Replace(ins, "now() - interval '1 day'", "now() + interval '42 seconds'", 1))
	waits("with no sight yet, the not_before the inserter proposes", "37 seconds", "42 seconds")
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET not_before = now() + interval '1 hour' WHERE status = 'next'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if _, err := r.pool.Exec(ctx, rotate); err == nil || !strings.Contains(err.Error(), "not been published") {
		t.Errorf("a key made active before its not_before: %v", err)
	}
}

// The trigger reads the clock at the insert, not at the start of its transaction: the API create draws its RSA key inside the
// transaction, and a JWKS answer serialized before the insert may be cached max-age from then.
func TestTheTriggerTakesTheClockAtTheInsert(t *testing.T) {
	t.Parallel()
	r, _, _ := keysRig(t)
	r.exec(t, `INSERT INTO signing_horizon (singleton, max_age_ms, horizon) VALUES ('one', 100000, now() - interval '1 hour')`)
	// One implicit transaction: created_at is its start, the insert comes half a second later.
	r.exec(t, `SELECT pg_sleep(0.5); INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
		SELECT gen_random_uuid(), 1, now(), now(), 'k-' || gen_random_uuid(), 'RS256', public_jwk, private_enc, 'next', now()
		FROM signing_keys WHERE status = 'active'`)
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'next' AND not_before >= created_at + interval '100.5 seconds'`); n != 1 {
		t.Error("the not_before was taken from the start of the transaction, not the insert")
	}
}
