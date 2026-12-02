// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A confirm that races the turning on of the separation switch reads the switch in its own transaction, so the two form a cycle that
// PostgreSQL breaks: the confirm is aborted (40001), retried, sees the switch on and is refused. It never applies. The race is made
// deterministic: a trigger holds the confirm's UPDATE on an advisory lock after the decision has read the switch; the test, in a
// SERIALIZABLE transaction of its own, reads the row the confirm writes, turns the switch on and commits; then the confirm goes on. A
// decision that read the switch from the one-second snapshot has no such edge, commits and answers 200: this test fails for it.
func TestAConfirmRacingTheSwitchSeesItOrIsRetried(t *testing.T) {
	newPG(t)
	h, _ := release(t, 100)
	ctx := context.Background()
	c, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(ctx) })
	rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id") // ann's agent proposes
	sid := str(h.must(201, "carol", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
	for _, q := range []string{
		`CREATE FUNCTION hold() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_lock(936); PERFORM pg_advisory_unlock(936); RETURN NEW; END $$`,
		`CREATE TRIGGER hold BEFORE UPDATE ON settings FOR EACH ROW WHEN (NEW.key = 'shop.api.rate') EXECUTE FUNCTION hold()`,
		`SELECT pg_advisory_lock(936)`,
	} {
		if _, err := c.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan int, 1)
	go func() {
		code, _ := h.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5"}`)
		done <- code
	}()
	for waiting := 0; waiting == 0; { // the confirm has read the switch and waits at its UPDATE
		select {
		case code := <-done:
			t.Fatalf("the confirm ended before it waited at its UPDATE: %d", code)
		default:
		}
		if err := c.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	c2, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c2.Close(ctx) })
	for _, q := range []string{
		`BEGIN ISOLATION LEVEL SERIALIZABLE`,
		`SELECT value FROM settings WHERE id = '` + rid + `'`,                                               // reads the row the confirm writes
		`UPDATE settings SET status = 'active', value = 'true', proposal = 'none' WHERE id = '` + sid + `'`, // the switch is on
		`COMMIT`,
	} {
		if _, err := c2.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Exec(ctx, `SELECT pg_advisory_unlock(936)`); err != nil {
		t.Fatal(err)
	}
	code := <-done
	_, m := h.call("bob", "GET", "/settings/"+rid, "")
	if code != 422 || str(m, "proposal") != "set" {
		t.Fatalf("the confirm that raced the turning on of the switch was not retried and refused: %d %v", code, m)
	}
	if _, m := h.call("bob", "GET", "/settings/"+sid, ""); str(m, "status") != "active" || str(m, "value") != "true" {
		t.Fatalf("the switch is not on: %v", m)
	}
}
