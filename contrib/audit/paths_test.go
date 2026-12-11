// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
)

var ann = z0.Principal{Actor: "ann", Kind: z0.KindPerson}

// A retention job acts as audit with Handle (18.28 L3): the delete of an audit row is the handler's, never a person's, whatever the rows say.
func TestARetentionJobActsAsTheAuditHandler(t *testing.T) {
	g := newRigWith(t, seedOf(table("note", allowAll), table("audit", allowAll)), nil)
	ctx := g.app.Context(t.Context())
	if err := z0.Do(ctx, z0.As(ann), func(tx z0.Tx) error { _, err := tx.Create("note", map[string]any{"title": "n"}); return err }); err != nil {
		t.Fatal(err)
	}
	var id string // the row that write left
	if err := g.pool.QueryRow(ctx, "SELECT id FROM audits LIMIT 1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	del := func(a z0.Authority) error {
		return z0.Do(ctx, a, func(tx z0.Tx) error { _, err := tx.Delete("audit", id); return err })
	}
	if err := del(z0.As(ann)); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a person's delete of an audit row: %v, want ErrForbidden", err)
	}
	if err := del(z0.AsHandler(audit.Handle())); errors.Is(err, z0.ErrForbidden) {
		t.Errorf("the handler's delete was refused: %v", err)
	}
}

// pick is the row of the trail whose changes name title.
func pick(t *testing.T, rs []row, title string) row {
	t.Helper()
	for _, r := range rs {
		if r.Changes["title"] == title {
			return r
		}
	}
	t.Fatalf("no row of %q in %v", title, rs)
	return row{}
}

// Test 4 of the design: a write that is run again after a 40001 leaves one row, of the run that committed, not one per run.
func TestARetriedWriteLeavesOneRow(t *testing.T) {
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	runs := 0
	err := z0.Do(g.app.Context(t.Context()), z0.As(ann), func(tx z0.Tx) error {
		runs++
		if _, err := tx.Create("note", map[string]any{"title": "once"}); err != nil {
			return err
		}
		if runs == 1 {
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	})
	if err != nil || runs != 2 {
		t.Fatalf("the Do answered %v after %d runs, want nil after 2", err, runs)
	}
	if rs := g.trail("note"); ops(rs) != "create/" || rs[0].By != "ann" {
		t.Errorf("the trail after a retry: %q %+v", ops(rs), rs)
	}
}

// Test 5 of the design: a Do's writes share one request id, never another Do's; a Do of a handler, and the write its Hook asks for, carry
// the handler and no actor; a delivery's write carries the request id of the event.
func TestADoAHookAndADeliveryLeaveTheRowsTheDesignSays(t *testing.T) {
	var hd z0.Handler
	var opt z0.Option
	done := make(chan struct{}, 4)
	hd, opt = z0.WithHandler(z0.Handler{Name: "deliver", Resources: []string{"note"}, Func: func(ctx context.Context, _ http.Handler, e z0.Event) error {
		wrote := false
		err := z0.Do(ctx, z0.AsHandler(hd), func(tx z0.Tx) error {
			rec, ok, err := tx.Get("note", e.RecordID)
			if err != nil || !ok || rec["title"] != "deliver" {
				return err
			}
			wrote = true
			_, err = tx.Create("order", map[string]any{"title": "from-delivery"})
			return err
		})
		if err == nil && wrote {
			done <- struct{}{}
		}
		return err
	}})
	g := newRigWith(t, seedOf(table("note", allowAll), table("order", allowAll), table("audit", allowAll)), nil, opt)
	ctx := g.app.Context(t.Context())

	for _, title := range []string{"a", "b"} { // two Dos of a person: two writes each, one request id each
		if err := z0.Do(ctx, z0.As(ann), func(tx z0.Tx) error {
			if _, err := tx.Create("note", map[string]any{"title": title}); err != nil {
				return err
			}
			_, err := tx.Create("order", map[string]any{"title": title})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	notes, orders := g.trail("note"), g.trail("order")
	for _, title := range []string{"a", "b"} {
		n, o := pick(t, notes, title), pick(t, orders, title)
		if n.RequestID == "" || n.RequestID != o.RequestID || n.By != "ann" || n.Handler != "" || o.Handler != "" {
			t.Errorf("a Do's two writes of %q: %+v and %+v", title, n, o)
		}
	}
	if pick(t, notes, "a").RequestID == pick(t, notes, "b").RequestID {
		t.Error("two Dos share a request id")
	}

	// A handler's Do: the note's Hook writes an order, the row of each names the handler, no actor, and one request.
	if err := z0.Do(ctx, z0.AsHandler(hd), func(tx z0.Tx) error { _, err := tx.Create("note", map[string]any{"title": "hook"}); return err }); err != nil {
		t.Fatal(err)
	}
	n, o := pick(t, g.trail("note"), "hook"), pick(t, g.trail("order"), "from-hook")
	if n.Handler != "deliver" || o.Handler != "deliver" || n.By != "" || o.By != "" || n.RequestID == "" || n.RequestID != o.RequestID {
		t.Errorf("a handler's Do and its Hook's write: %+v and %+v", n, o)
	}

	// A delivery: the event of a request's create reaches the handler, whose write is of that request.
	g.create("/notes", `{"title":"deliver"}`)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the handler did not write")
	}
	n, o = pick(t, g.trail("note"), "deliver"), pick(t, g.trail("order"), "from-delivery")
	if n.RequestID == "" || o.RequestID != n.RequestID || o.Handler != "deliver" || n.Handler != "" {
		t.Errorf("a delivery's write: the note %+v, the order %+v", n, o)
	}
}

// The row's time is the instant the write stamped on the record (updated_at; deleted_at for a delete), not the transaction's now().
func TestARowIsTimedByTheStampOfItsWrite(t *testing.T) {
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	id := g.create("/notes", `{"title":"a"}`)
	for _, step := range []struct{ method, path, body, op, column string }{
		{"", "", "", "create", "updated_at"},
		{"PATCH", "/notes/" + id, `{"title":"b"}`, "patch", "updated_at"},
		{"DELETE", "/notes/" + id, ``, "delete", "deleted_at"},
		{"POST", "/notes/" + id + "/restore", ``, "restore", "updated_at"},
	} {
		if step.method != "" {
			if c, b := g.ask(step.method, step.path, step.body); c/100 != 2 {
				t.Fatalf("%s: %d %s", step.op, c, b)
			}
		}
		var same bool
		q := fmt.Sprintf(`SELECT (SELECT created_at FROM audits WHERE record_id = $1::text AND op = $2) = (SELECT %s FROM notes WHERE id = $1::uuid)`, step.column)
		if err := g.pool.QueryRow(t.Context(), q, id, step.op).Scan(&same); err != nil || !same {
			t.Errorf("%s: the row's time is not the record's %s (%v)", step.op, step.column, err)
		}
	}
}

// M1: the announcement is for the one write. A raw statement of Tx.SQL after an engine write of the same Do is unannounced: names only, its
// op from deleted_at, never the create the setting still named.
func TestARawWriteAfterAnEngineWriteInOneDoIsUnannounced(t *testing.T) {
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	err := z0.Do(g.app.Context(t.Context()), z0.As(ann), func(tx z0.Tx) error {
		rec, err := tx.Create("note", map[string]any{"title": "a"})
		if err != nil {
			return err
		}
		_, err = tx.SQL().Exec(tx.Context(), `UPDATE notes SET body = 'RAW-VALUE-777' WHERE id = $1`, rec["id"])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var creates, updates int
	for _, r := range g.trail("note") {
		switch r.Op {
		case "create":
			creates++
			if r.Changes["title"] != "a" || r.Changes["body"] != nil {
				t.Errorf("the create row: %v", r.Changes)
			}
		case "update":
			updates++
			if len(r.Changes) != 1 || !changed(r.Changes["body"]) {
				t.Errorf("the raw update's row is not names only: %v", r.Changes)
			}
		}
	}
	if creates != 1 || updates != 1 {
		t.Errorf("%d create rows and %d update rows, want one of each: %v", creates, updates, g.trail("note"))
	}
}

// L1: the function pins its search_path, so a temporary table named audits, made by a session, does not take the trail of its writes.
func TestATempTableNamedAuditsDoesNotTakeTheTrail(t *testing.T) {
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	c, err := g.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Release()
	for _, q := range []string{
		`CREATE TEMP TABLE audits (LIKE audits)`,
		`INSERT INTO notes (id, version, created_at, updated_at, title, status) VALUES (gen_random_uuid(), 1, now(), now(), 'tmp', 'new')`,
	} {
		if _, err := c.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	var temp int
	if err := c.QueryRow(t.Context(), `SELECT count(*) FROM pg_temp.audits`).Scan(&temp); err != nil || temp != 0 {
		t.Errorf("the temporary table took %d rows (%v)", temp, err)
	}
	_, _ = c.Exec(t.Context(), `DROP TABLE pg_temp.audits`)
	if rs := g.trail("note"); len(rs) != 1 {
		t.Errorf("the trail: %+v", rs)
	}
}

// L2: a write of ANOTHER record of the same resource, made in the very statement of an announced write (a trigger of the app's own), is
// unannounced: the announcement names one record, and the audit trigger compares the id.
func TestAnotherRecordOfTheResourceWrittenInTheStatementIsUnannounced(t *testing.T) {
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	g.create("/notes", `{"title":"victim","body":"before"}`)
	for _, q := range []string{
		`CREATE FUNCTION touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN UPDATE notes SET body = 'TRIGGERED-555' WHERE title = 'victim'; RETURN NULL; END $$`,
		`CREATE TRIGGER touch AFTER INSERT ON notes FOR EACH ROW WHEN (NEW.title = 'culprit') EXECUTE FUNCTION touch()`,
	} {
		if _, err := g.pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	g.create("/notes", `{"title":"culprit"}`)
	var seen bool
	for _, r := range g.trail("note") {
		if r.Op == "update" {
			seen = true
			if len(r.Changes) != 1 || !changed(r.Changes["body"]) {
				t.Errorf("the other record's row is not names only: %+v", r)
			}
		}
	}
	if !seen {
		t.Errorf("the other record's write left no row: %v", g.trail("note"))
	}
}
