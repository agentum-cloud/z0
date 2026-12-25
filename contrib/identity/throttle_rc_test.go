// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// prunedOnce runs the prune loop until the key has no rows (the seeded old ones go; a younger one would stay) and stops it.
func prunedOnce(t *testing.T, m *Identity, key string) {
	t.Helper()
	served(m) // the prune asks the settings of an app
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
// aborted as pivots (SQLSTATE 40001) under a flood of attempts, while any long transaction was open.
func TestTheAttemptWritesRunAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes a setting of the database and adds a trigger
	m := newModule(t, newDB(t, nil), nil)
	served(m)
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

// No SERIALIZABLE transaction reads attempt (as z0_outbox): the throttle writes it at READ COMMITTED and counts it at REPEATABLE
// READ READ ONLY, which are not serialized with the others, so no other code may read it at SERIALIZABLE and no write of this table may depend on
// a SERIALIZABLE read. While a SERIALIZABLE transaction of the app stays open, an attempt, its forgive and the prune leave no predicate lock on
// the table or its indexes, which a SERIALIZABLE read of it does (the control: without it a missing lock would prove nothing).
func TestNoSerializableTransactionReadsTheAttempts(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	served(m)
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

// The fence of attempt, structurally: no other statement of the module names the table (a read of it inside a
// SERIALIZABLE write would decide by rows the READ COMMITTED inserts change unseen, a write skew on a rate counter), the module's SQL file names
// it nowhere, and core refuses a read of it through the engine: a Do's Get and List (the Reader a Hook and a rule read through answers the same,
// engine reader.peer: a Private table is read by its module's SQL alone).
func TestOnlyTheThrottleNamesTheAttempts(t *testing.T) {
	t.Parallel()
	names := regexp.MustCompile(`(?i)\b(from|into|update|join|table)\s+(public\.)?"?attempt"?\b`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && names.MatchString(lit.Value) {
				seen++
				if f != "throttle.go" {
					t.Errorf("%s names the table attempt: only the throttle's statements may (they run at READ COMMITTED or REPEATABLE READ READ ONLY)", fset.Position(lit.Pos()))
				}
			}
			return true
		})
	}
	if seen != 4 { // the insert, the count, the forgive and the prune
		t.Errorf("the throttle names the table attempt in %d statements, want 4: a new statement on it is fenced here first", seen)
	}
	if names.MatchString(identitySQL) {
		t.Error("identity.sql names the table attempt")
	}
	m := newModule(t, newDB(t, nil), nil)
	for name, read := range map[string]func(z0.Tx) error{
		"get":  func(tx z0.Tx) error { _, _, e := tx.Get("attempt", newUUID()); return e },
		"list": func(tx z0.Tx) error { _, e := tx.List("attempt", 1); return e },
	} {
		if err := z0.Do(appCtx(m), z0.AsHandler(m.self), read); err == nil || !strings.Contains(err.Error(), "Private") {
			t.Errorf("a Do's %s of attempt: %v, want the refusal of a Private table", name, err)
		}
	}
}
