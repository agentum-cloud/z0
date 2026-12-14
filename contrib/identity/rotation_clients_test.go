// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"
	"time"
)

// The schedule of the signing keys (the hourly prune, the setting identity.keys.rotate_every): 0 is off and changes nothing however old the active key is;
// a period the active key has passed makes a next key, and a later run moves it in once the horizon has passed.
func TestTheScheduleRotatesAnOldKeyOnlyWhenTheSettingIsOn(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithKeyEncryptionKey(kek(t)), WithJWKSMaxAge(0))
	ctx := appCtx(m)
	var first string
	if err := pool.QueryRow(ctx, `SELECT kid FROM signing_keys WHERE status = 'active'`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET created_at = now() - interval '2 hours'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "true") != 1 {
		t.Fatalf("rotate_every 0 made a key: %v, %d rows", err, keysWhere(t, pool, "true"))
	}
	m.keys.rotate = dur("identity.keys.rotate_every", "a test's period", time.Hour, 0, 3650*day)
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "status = 'next'") != 1 || keysWhere(t, pool, "status = 'active' AND kid = '"+first+"'") != 1 {
		t.Fatalf("a key past the period did not make the next key: %v", err)
	}
	time.Sleep(20 * time.Millisecond) // the next key may sign: the max-age is 0
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "status = 'active' AND kid <> '"+first+"'") != 1 || keysWhere(t, pool, "status = 'retired' AND kid = '"+first+"'") != 1 {
		t.Fatalf("the next key was not rotated in: %v", err)
	}
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "true") != 2 { // the new key is young: nothing more
		t.Errorf("a young key made another: %v, %d rows", err, keysWhere(t, pool, "true"))
	}
}
