// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

var ann = z0.Principal{Actor: "ann", Kind: z0.KindPerson}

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

// A write that is run again after a 40001 leaves one row, of the run that committed, not one per run.
func TestARetriedWriteLeavesOneRow(t *testing.T) {
	t.Parallel()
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

// A Do's writes share one request id, never another Do's; a Do of a handler, and the write its Hook asks for, carry
// the handler and no actor; a delivery's write carries the request id of the event.
func TestADoAHookAndADeliveryLeaveTheRowsTheDesignSays(t *testing.T) {
	t.Parallel()
	var hd z0.Handler
	var opt z0.Option
	done := make(chan struct{}, 4)
	events := make(chan z0.Event, 8)
	hd, opt = z0.WithPlugin(z0.Plugin{Name: "deliver", Handler: z0.Handler{Resources: []string{"note"}, Func: func(ctx context.Context, api http.Handler, e z0.Event) error {
		events <- e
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
			req := httptest.NewRequestWithContext(z0.WithAuthority(ctx, z0.As(ann)), "POST", "/orders", strings.NewReader(`{"title":"by-api"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			if w.Code != 201 {
				return fmt.Errorf("handler api: %d %s", w.Code, w.Body)
			}
			done <- struct{}{}
		}
		return err
	}}})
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
	if code, body, _ := g.callAs("ann", "POST", "/notes", `{"title":"direct"}`); code != 201 {
		t.Fatal(code, body)
	}
	notes, orders := g.trail("note"), g.trail("order")
	for _, title := range []string{"a", "b"} {
		n, o := pick(t, notes, title), pick(t, orders, title)
		if n.RequestID == "" || n.RequestID != o.RequestID || n.By != "ann" || n.Handler != "application" || o.Handler != "application" {
			t.Errorf("a Do's two writes of %q: %+v and %+v", title, n, o)
		}
	}
	direct := pick(t, notes, "direct")
	if direct.By != "ann" || direct.Handler != "" {
		t.Error(direct)
	}
	for range 3 {
		select {
		case e := <-events:
			if e.Actor != "ann" || (e.RequestID == direct.RequestID && e.InternalBy != "") || (e.RequestID != direct.RequestID && e.InternalBy != "application") {
				t.Error(e)
			}
		case <-time.After(pgtest.Patience):
			t.Fatal("no event")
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
	case <-time.After(pgtest.Patience):
		t.Fatal("the handler did not write")
	}
	if row := pick(t, g.trail("order"), "by-api"); row.By != "ann" || row.Handler != "deliver" {
		t.Errorf("handler api: %+v", row)
	}
	n, o = pick(t, g.trail("note"), "deliver"), pick(t, g.trail("order"), "from-delivery")
	if n.RequestID == "" || o.RequestID != n.RequestID || o.Handler != "deliver" || n.Handler != "" {
		t.Errorf("a delivery's write: the note %+v, the order %+v", n, o)
	}
}

// The row's time is the instant the write stamped on the record (updated_at; deleted_at for a delete), not the transaction's now().
func TestARowIsTimedByTheStampOfItsWrite(t *testing.T) {
	t.Parallel()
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

// The announcement is for the one write. A raw statement of Tx.SQL after an engine write of the same Do is unannounced: names only, its
// op from deleted_at, never the create the setting still named.
func TestARawWriteAfterAnEngineWriteInOneDoIsUnannounced(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	err := z0.Do(g.app.Context(t.Context()), z0.As(ann), func(tx z0.Tx) error {
		rec, err := tx.Create("note", map[string]any{"title": "a"})
		if err != nil {
			return err
		}
		_, err = platform.SQL(tx).Exec(tx.Context(), `UPDATE notes SET body = 'RAW-VALUE-777' WHERE id = $1`, rec["id"])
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

// The function pins its search_path, so a temporary table named audits, made by a session, does not take the trail of its writes.
func TestATempTableNamedAuditsDoesNotTakeTheTrail(t *testing.T) {
	t.Parallel()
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

// A write of ANOTHER record of the same resource, made in the very statement of an announced write (a trigger of the app's own), is
// unannounced: the announcement names one record, and the audit trigger compares the id.
func TestAnotherRecordOfTheResourceWrittenInTheStatementIsUnannounced(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	g.create("/notes", `{"title":"victim","body":"before"}`)
	for _, q := range []string{
		`CREATE FUNCTION touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN UPDATE notes SET body = 'TRIGGERED-555' WHERE title = 'victim'; RETURN NULL; END $$`,
		`CREATE TRIGGER touch AFTER INSERT ON notes FOR EACH ROW WHEN (NEW.title = 'culprit') EXECUTE FUNCTION touch()`,
	} {
		if _, err := platformtest.Migrator(t, g.pool).Exec(t.Context(), q); err != nil {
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
