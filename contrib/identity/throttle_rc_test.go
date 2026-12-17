// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

// prunedOnce runs the prune loop until the key has no rows (the seeded old ones go; a younger one would stay) and stops it.
func prunedOnce(t *testing.T, m *Module, key string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); m.thr.prune(ctx, 10*time.Millisecond) }()
	deadline := time.Now().Add(pgtest.Patience)
	for attempts(t, m, key) != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if n := attempts(t, m, key); n != 0 {
		t.Fatalf("%d old rows left after the prune", n)
	}
}

// The writes of the throttle's table attempt (the insert of an attempt, the forgive of a success, the prune) run at READ COMMITTED, and the insert
// with synchronous_commit on even where the server's default is off (the law Throttle: a crash must not drop an acknowledged attempt). A trigger
// notes the isolation level and the setting of every change of the table, on connections whose default synchronous_commit is off and whose
// default_transaction_isolation is serializable (the writes name READ COMMITTED themselves). The insert reads nothing: the
// anomaly that SERIALIZABLE rules out, a read-then-write one, has nothing to rule out here; the cost of SERIALIZABLE there was unrelated writes
// aborted as pivots (SQLSTATE 40001) under a flood of attempts, while any long transaction was open (18.8-P1b).
func TestTheAttemptWritesRunAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes a setting of the database and adds a trigger
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	key := keyOf("rc-old")
	seed(t, m, key, 3, 3*time.Hour) // the rows of the prune, before the trigger
	for _, sql := range []string{
		`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET synchronous_commit = off', current_database()); END $$`,
		`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = serializable', current_database()); END $$`,
		`CREATE TABLE identity.iso_log (op text, iso text, sync text)`,
		`CREATE FUNCTION identity.iso_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO identity.iso_log VALUES (TG_OP, current_setting('transaction_isolation'), current_setting('synchronous_commit')); RETURN NULL; END $$`,
		`CREATE TRIGGER iso_note AFTER INSERT OR DELETE ON attempt FOR EACH ROW EXECUTE FUNCTION identity.iso_note()`,
	} {
		if _, err := m.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	m.pool.Reset() // the new connections take the database's default
	var def string
	if err := m.pool.QueryRow(ctx, `SHOW synchronous_commit`).Scan(&def); err != nil || def != "off" {
		t.Fatalf("the control: the connections' default synchronous_commit is %q (%v), want off", def, err)
	}
	if err := m.pool.QueryRow(ctx, `SHOW default_transaction_isolation`).Scan(&def); err != nil || def != "serializable" {
		t.Fatalf("the control: the connections' default_transaction_isolation is %q (%v), want serializable", def, err)
	}
	ok, _, ids, err := m.thr.passIDs(ctx, keyed{keyOf("rc"), rule{5, time.Minute}})
	if !ok || err != nil || len(ids) != 1 {
		t.Fatalf("an attempt: ok=%v ids=%v err=%v", ok, ids, err)
	}
	m.thr.forgive(ctx, ids)
	prunedOnce(t, m, key)
	rows, err := m.pool.Query(ctx, `SELECT op, iso, sync FROM identity.iso_log`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	inserts, deletes := 0, 0
	for rows.Next() {
		var op, iso, sync string
		if err := rows.Scan(&op, &iso, &sync); err != nil {
			t.Fatal(err)
		}
		if iso != "read committed" {
			t.Errorf("a %s of the attempts ran at %s, want read committed", op, iso)
		}
		if op == "INSERT" {
			inserts++
			if sync != "on" {
				t.Errorf("the insert of an attempt ran with synchronous_commit %s, want on", sync)
			}
		} else {
			deletes++
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if inserts != 1 || deletes != 1+3 { // the attempt; its forgive and the three old rows of the prune
		t.Errorf("%d inserts and %d deletes noted, want 1 and 4", inserts, deletes)
	}
}

// No SERIALIZABLE transaction reads attempt (Calvin 2026-12-17, as z0_outbox): the throttle writes it at READ COMMITTED and counts it at REPEATABLE
// READ READ ONLY, which are not serialized with the others, so no other code may read it at SERIALIZABLE and no write of this table may depend on
// a SERIALIZABLE read. While a SERIALIZABLE transaction of the app stays open, an attempt, its forgive and the prune leave no predicate lock on
// the table or its indexes, which a SERIALIZABLE read of it does (the control: without it a missing lock would prove nothing).
func TestNoSerializableTransactionReadsTheAttempts(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	app, err := m.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Rollback(ctx) }()
	if _, err := app.Exec(ctx, `SELECT txid_current()`); err != nil { // a snapshot and a read-write transaction, so the locks of the others stay
		t.Fatal(err)
	}
	locks := func() (n int) {
		if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE l.mode = 'SIReadLock' AND c.relname LIKE 'attempt%' AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	key := keyOf("fence-old")
	seed(t, m, key, 3, 3*time.Hour)
	ok, _, ids, err := m.thr.attempt(ctx, "login", "ann@example.com", "192.0.2.1", true)
	if !ok || err != nil || len(ids) != 3 {
		t.Fatalf("an attempt: ok=%v ids=%v err=%v", ok, ids, err)
	}
	m.thr.forgive(ctx, ids)
	prunedOnce(t, m, key)
	if n := locks(); n != 0 {
		t.Errorf("the throttle left %d SIRead locks on the attempts while a SERIALIZABLE transaction was open: something reads the table at SERIALIZABLE", n)
	}
	var n int
	if err := app.QueryRow(ctx, `SELECT count(*) FROM attempt WHERE key = $1`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if locks() == 0 {
		t.Error("the control: a SERIALIZABLE read of the attempts left no SIRead lock, so the test above proves nothing")
	}
}
