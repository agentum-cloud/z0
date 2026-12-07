// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SET2 S10: z0.Wrote leaves the outbox rows of a write a module made with its own SQL, in that module's transaction.

// A Beacon is a resource a module writes by its own SQL in these tests. Its pin is a Secret; title and pin are Optional (NULL when an insert
// leaves them out), rank has a Default and label is required with none.
type Beacon struct{ Schema }

func (Beacon) Fields() []Field {
	return []Field{String("title").Optional(), String("pin").Secret().Optional(), Int("rank").Default(7), String("label"), String("stamp").Generated()}
}

// stampDefault gives the generated stamp of a Beacon its value in the database, as a trigger or a column default does.
const stampDefault = `ALTER TABLE beacons ALTER COLUMN stamp SET DEFAULT 'db'`

// stmtCount counts the statements one connection (the one of the transaction under test) starts.
type stmtCount struct {
	pid atomic.Uint32
	n   atomic.Int64
}

func (c *stmtCount) TraceQueryStart(ctx context.Context, conn *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if p := c.pid.Load(); p != 0 && conn.PgConn().PID() == p {
		c.n.Add(1)
	}
	return ctx
}

func (*stmtCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// wroteApp is an App of the Beacon resource on a scratch PostgreSQL database, with the outbox when opts hold a handler, and the pool it runs on.
func wroteApp(t *testing.T, opts ...Option) (*App, *pgxpool.Pool, *stmtCount) {
	t.Helper()
	u := scratch(t)
	schemas := []Interface{Beacon{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowAllSeed(schemas), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	exec(t, u, stampDefault)
	cfg, err := pgxpool.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	count := &stmtCount{}
	cfg.ConnConfig.Tracer = count
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(allowAllSeed(schemas), append([]Option{WithPool(pool), quick}, opts...)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, pool, count
}

// inTx runs fn in a transaction of pool, which it commits, or rolls back when commit is false; it returns what fn returned.
func inTx(t *testing.T, pool *pgxpool.Pool, commit bool, fn func(tx pgx.Tx) error) error {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = fn(tx)
	if commit && err == nil {
		if cerr := tx.Commit(t.Context()); cerr != nil {
			t.Fatal(cerr)
		}
		return nil
	}
	_ = tx.Rollback(t.Context())
	return err
}

const (
	putBeacon  = `INSERT INTO beacons (id, version, created_at, updated_at, title, pin, rank, label) VALUES ($1, 1, now(), now(), $2, 'p1', 3, 'l')`
	putBlank   = `INSERT INTO beacons (id, version, created_at, updated_at, rank, label) VALUES ($1, 1, now(), now(), 3, 'l')` // title and pin stay NULL
	editBeacon = `UPDATE beacons SET version = version + 1, updated_at = now(), title = $2 WHERE id = $1`
)

func outboxRows(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// recording is a handler of the beacon that selects every write and keeps the request its Match was given.
func recording(seen *matchSeen, s *sink) Option {
	return WithHandler(Handler{Name: "rec", Func: s.handle, Resources: []string{"beacon"}, Match: func(_ context.Context, r Request) []string { seen.add(r); return []string{"seen"} }})
}

// Two handlers of the beacon, one that selects the write: one row, and the handler gets an Event of the resource, the op and the record.
func TestWroteOneRowPerHandler(t *testing.T) {
	hit, miss := &sink{}, &sink{}
	a, pool, _ := wroteApp(t,
		WithHandler(Handler{Name: "hit", Func: hit.handle, Resources: []string{"beacon"}, Match: func(context.Context, Request) []string { return []string{"yes"} }}),
		WithHandler(Handler{Name: "miss", Func: miss.handle, Match: func(context.Context, Request) []string { return nil }}))
	id := model.NewID()
	ctx := a.carry(model.WithRequestID(t.Context(), "req-1"))
	err := inTx(t, pool, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
			return err
		}
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}, Actor: "ann"})
	})
	if err != nil {
		t.Fatal(err)
	}
	es := hit.ops(t, "create")
	if e := es[0]; e.Resource != "beacon" || e.RecordID != id || e.Version != 1 || e.Actor != "ann" || e.RequestID != "req-1" || len(e.Tags) != 1 || e.Tags[0] != "yes" || e.At.IsZero() {
		t.Errorf("event %+v", e)
	}
	if n := outboxRows(t, pool); n != 1 {
		t.Errorf("%d rows, want 1", n)
	}
	miss.ops(t)
}

// A transaction rolled back leaves no row and calls no handler.
func TestWroteRolledBack(t *testing.T) {
	hit := &sink{}
	a, pool, _ := wroteApp(t, WithHandler(Handler{Name: "hit", Func: hit.handle, Resources: []string{"beacon"}}))
	ctx := a.carry(t.Context())
	lost, kept := model.NewID(), model.NewID()
	for id, commit := range map[string]bool{lost: false, kept: true} {
		if err := inTx(t, pool, commit, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
				return err
			}
			return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	if es := hit.ops(t, "create"); es[0].RecordID != kept {
		t.Errorf("the handler heard %s, want only %s", es[0].RecordID, kept)
	}
	if n := outboxRows(t, pool); n != 1 {
		t.Errorf("%d rows, want 1", n)
	}
}

// Match is given the record before and after as core gives them, without the Secret and without a key the module added.
func TestWroteMatchSeesOldNew(t *testing.T) {
	var seen matchSeen
	a, pool, _ := wroteApp(t, recording(&seen, &sink{}))
	ctx := a.carry(t.Context())
	id := model.NewID()
	if err := inTx(t, pool, true, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, putBeacon, id, "a"); return err }); err != nil {
		t.Fatal(err)
	}
	var updated time.Time
	err := inTx(t, pool, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, editBeacon, id, "b"); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT updated_at FROM beacons WHERE id = $1`, id).Scan(&updated); err != nil {
			return err
		}
		old := map[string]any{"id": id, "version": int64(1), "title": "a", "pin": "p1", "hash": "H", "z0_writers": []any{}}
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpPatch, Old: old, Actor: "ann"})
	})
	if err != nil {
		t.Fatal(err)
	}
	rs := seen.all()
	if len(rs) != 1 {
		t.Fatalf("%d requests", len(rs))
	}
	r := rs[0]
	if r.Resource != "beacon" || r.Op != OpPatch || r.Actor != "ann" || r.Kind != KindPerson {
		t.Errorf("request %+v", r)
	}
	if r.Old["title"] != "a" || r.Old["id"] != id || model.Version(r.Old) != 1 || r.New["title"] != "b" || model.Version(r.New) != 2 {
		t.Errorf("old %v, new %v", r.Old, r.New)
	}
	for _, rec := range []map[string]any{r.Old, r.New} {
		for _, k := range []string{"pin", "hash", "z0_writers"} {
			if _, has := rec[k]; has {
				t.Errorf("Match sees %q in %v", k, rec)
			}
		}
	}
	if !r.At.Equal(updated.Truncate(time.Microsecond)) {
		t.Errorf("At %v, want the row's updated_at %v", r.At, updated)
	}
}

// What a module gives as New is not read: Match sees the stored record.
func TestWroteReadsNew(t *testing.T) {
	var seen matchSeen
	a, pool, _ := wroteApp(t, recording(&seen, &sink{}))
	ctx := a.carry(t.Context())
	id := model.NewID()
	err := inTx(t, pool, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putBeacon, id, "real"); err != nil {
			return err
		}
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id, "title": "lie", "version": int64(99), "hash": "H"}})
	})
	if err != nil {
		t.Fatal(err)
	}
	r := seen.all()[0]
	if r.New["title"] != "real" || model.Version(r.New) != 1 || r.New["hash"] != nil {
		t.Errorf("Match sees %v, want the stored record", r.New)
	}
}

// An Old that is not the record before the write is an error and leaves nothing: another version, none, another record, a create with an Old.
func TestWroteOldVersion(t *testing.T) {
	var seen matchSeen
	a, pool, _ := wroteApp(t, recording(&seen, &sink{}))
	ctx := a.carry(t.Context())
	other := model.NewID()
	for name, c := range map[string]struct {
		edited bool // the record is at version 2 (an update was made), else at 1
		req    func(id string) Request
	}{
		"the version of New": {true, func(id string) Request {
			return Request{Op: OpPatch, Old: map[string]any{"id": id, "version": int64(2)}}
		}},
		"a version after New": {true, func(id string) Request {
			return Request{Op: OpPatch, Old: map[string]any{"id": id, "version": int64(3)}}
		}},
		"no version":     {true, func(id string) Request { return Request{Op: OpPatch, Old: map[string]any{"id": id}} }},
		"a text version": {true, func(id string) Request { return Request{Op: OpPatch, Old: map[string]any{"id": id, "version": "1"}} }},
		"another record": {true, func(id string) Request {
			return Request{Op: OpPatch, Old: map[string]any{"id": other, "version": int64(1)}, New: map[string]any{"id": id}}
		}},
		"no Old": {true, func(id string) Request { return Request{Op: OpDelete, New: map[string]any{"id": id}} }},
		"a create with an Old": {false, func(id string) Request {
			return Request{Op: OpCreate, Old: map[string]any{"id": id, "version": int64(1)}}
		}},
		"a create at version 2": {true, func(id string) Request { return Request{Op: OpCreate, New: map[string]any{"id": id}} }},
	} {
		id := model.NewID()
		err := inTx(t, pool, true, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
				return err
			}
			if c.edited {
				if _, err := tx.Exec(ctx, editBeacon, id, "b"); err != nil {
					return err
				}
			}
			req := c.req(id)
			req.Resource = "beacon"
			return Wrote(ctx, tx, req)
		})
		if err == nil || !strings.Contains(err.Error(), "z0.Wrote") {
			t.Errorf("%s: %v, want a z0.Wrote error", name, err)
		}
	}
	// the one right Old: the record before, at version 1, of a record now at 2
	id := model.NewID()
	if err := inTx(t, pool, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, editBeacon, id, "b"); err != nil {
			return err
		}
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpPatch, Old: map[string]any{"id": id, "version": int64(1)}})
	}); err != nil {
		t.Errorf("the right Old: %v", err)
	}
	if n, got := outboxRows(t, pool), len(seen.all()); n != 1 || got != 1 {
		t.Errorf("%d rows, %d Match calls, want the one of the right Old", n, got)
	}
}

// Core's own fields are not the module's to set: the request id, the actor of ctx, Internal, Handler, Outer, Move and At.
func TestWroteOverridesWhatCoreKnows(t *testing.T) {
	var seen matchSeen
	a, pool, _ := wroteApp(t, recording(&seen, &sink{}))
	ctx := model.WithActor(a.carry(model.WithRequestID(t.Context(), "req-1")), model.Actor{ID: "bob", Via: "agent-7", Kind: KindAgent})
	id := model.NewID()
	forged := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	err := inTx(t, pool, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
			return err
		}
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}, Actor: "mallory", Anonymous: true, Via: "x", Kind: KindPerson,
			ID: "forged", Internal: true, Handler: "x", IncludeDeleted: true, Outer: &Request{Resource: "beacon"}, Writers: []model.Author{{Actor: "m"}}, Move: "forged", At: forged})
	})
	if err != nil {
		t.Fatal(err)
	}
	r := seen.all()[0]
	if r.Actor != "bob" || r.Via != "agent-7" || r.Kind != KindAgent || r.Anonymous || r.ID != "req-1" || r.Internal || r.Handler != "" || r.IncludeDeleted || r.Outer != nil || len(r.Writers) != 0 || r.Move != "" || r.At.Equal(forged) {
		t.Errorf("Match is given %+v", r)
	}
	var actor *string
	if err := pool.QueryRow(t.Context(), `SELECT actor FROM z0_outbox`).Scan(&actor); err != nil || actor == nil || *actor != "bob" {
		t.Errorf("the row's actor %v (%v), want bob", actor, err)
	}
}

// A resource the app does not have, an Op that is no write, a context that is no app's, a record that is not in tx: an error, nothing written.
func TestWroteRefusesUnknownResource(t *testing.T) {
	var seen matchSeen
	a, pool, _ := wroteApp(t, recording(&seen, &sink{}))
	ctx := a.carry(t.Context())
	id := model.NewID()
	for name, c := range map[string]struct {
		ctx context.Context
		req Request
	}{
		"a resource the app has not": {ctx, Request{Resource: "nobody", Op: OpCreate, New: map[string]any{"id": id}}},
		"a get":                      {ctx, Request{Resource: "beacon", Op: OpGet, New: map[string]any{"id": id}}},
		"a list":                     {ctx, Request{Resource: "beacon", Op: OpList}},
		"no id":                      {ctx, Request{Resource: "beacon", Op: OpCreate}},
		"an id that is no uuid":      {ctx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": "7"}}},
		"a record that is not there": {ctx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}}},
		"a context of no app":        {t.Context(), Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}}},
	} {
		if err := inTx(t, pool, true, func(tx pgx.Tx) error { return Wrote(c.ctx, tx, c.req) }); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if n, got := outboxRows(t, pool), len(seen.all()); n != 0 || got != 0 {
		t.Errorf("%d rows, %d Match calls, want none", n, got)
	}
}

// An app with no handler: nil, nothing written, not even a table for it.
func TestWroteNoHandlers(t *testing.T) {
	a, pool, _ := wroteApp(t)
	ctx := a.carry(t.Context())
	id := model.NewID()
	if err := inTx(t, pool, true, func(tx pgx.Tx) error {
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
	}); err != nil {
		t.Errorf("no handler: %v", err)
	}
	var has bool
	if err := pool.QueryRow(t.Context(), `SELECT to_regclass('z0_outbox') IS NOT NULL`).Scan(&has); err != nil || has {
		t.Errorf("the outbox table exists: %v (%v)", has, err)
	}
}

// A Match that panics, or answers a tag that cannot be stored, does not fail Wrote: the module's own write is not refused for a handler's fault
// (a signup would then answer 500 for a new address only, which tells a new address from a taken one). The handler gets ONE row, born dead
// ("match_failed", no tags, in the same single INSERT, so an operator sees it in the dead list and the handler never runs on it); the other
// handlers get theirs. A write of core is unchanged: its Match that panics fails the write, logged once (internal/rest TestAFailingMatchIsLoggedOnceWithoutAppData).
func TestWroteMatchPanics(t *testing.T) {
	var ran atomic.Int32 // how many times a handler of a failed Match was run
	bad := func(name string, m func(context.Context, Request) []string) Option {
		return WithHandler(Handler{Name: name, Func: func(context.Context, http.Handler, Event) error { ran.Add(1); return nil }, Resources: []string{"beacon"}, Match: m})
	}
	good := &sink{}
	a, pool, count := wroteApp(t,
		bad("bad", func(_ context.Context, r Request) []string { _ = r.Old["title"].(string); return nil }),
		bad("badtag", func(context.Context, Request) []string { return []string{"a\x00b"} }),
		WithHandler(Handler{Name: "good", Func: good.handle, Resources: []string{"beacon"}, Match: func(context.Context, Request) []string { return []string{"ok"} }}))
	ctx := a.carry(t.Context())
	id := model.NewID()
	var statements int64
	err := inTx(t, pool, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
			return err
		}
		count.pid.Store(tx.Conn().PgConn().PID())
		count.n.Store(0)
		defer func() { statements = count.n.Load(); count.pid.Store(0) }()
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
	})
	if err != nil {
		t.Fatalf("Wrote: %v, want nil: the handlers' Match does not fail the module's write", err)
	}
	if statements != 2 {
		t.Errorf("%d statements, want 2 (the read and the one insert) as for a Match that does not fail", statements)
	}
	good.ops(t, "create")
	rows, err := pool.Query(t.Context(), `SELECT handler, status, last_error, tags, attempts FROM z0_outbox ORDER BY handler`)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		handler, status string
		lerr            *string
		tags            []string
		attempts        int
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.handler, &r.status, &r.lerr, &r.tags, &r.attempts); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d rows %+v, want one per handler", len(got), got)
	}
	for _, r := range got[:2] { // bad, badtag
		if r.status != model.MsgDead || r.lerr == nil || *r.lerr != "match_failed" || len(r.tags) != 0 || r.attempts != 0 {
			t.Errorf("the row of %s is %+v, want dead, match_failed, no tags, no attempt", r.handler, r)
		}
	}
	if g := got[2]; g.handler != "good" || len(g.tags) != 1 || g.tags[0] != "ok" || g.lerr != nil {
		t.Errorf("the row of good is %+v", g)
	}
	time.Sleep(300 * time.Millisecond) // the runners poll quickly in a test: a dead row must stay unclaimed
	if n := ran.Load(); n != 0 {
		t.Errorf("a handler ran %d times on a row born dead", n)
	}
}

// PadWrote runs the Matches of a create that was not made as Wrote runs those of one that was, so a Match that reads from the transaction
// reads here as it does there: the statements are equal for 0, 1 and 3 reads of a Match, the Match is given a made-up record (a new id, version
// 1, the fields of New), and nothing is left in the outbox. Counted, never timed.
func TestPadWroteIssuesWhatWroteIssues(t *testing.T) {
	var reads atomic.Int32 // how many times a Match reads from the transaction
	var seen matchSeen
	reader := WithHandler(Handler{Name: "reader", Func: (&sink{}).handle, Resources: []string{"beacon"}, Match: func(ctx context.Context, r Request) []string {
		seen.add(r)
		for range reads.Load() {
			if _, err := ReaderFrom(ctx).List("beacon", 1); err != nil {
				panic(err)
			}
		}
		return []string{"read"}
	}})
	a, pool, count := wroteApp(t, reader)
	ctx := a.carry(t.Context())
	statements := func(call func(tx pgx.Tx) error) (n int64, rows int) {
		before := outboxRows(t, pool)
		err := inTx(t, pool, true, func(tx pgx.Tx) error {
			count.pid.Store(tx.Conn().PgConn().PID())
			count.n.Store(0)
			defer func() { n = count.n.Load(); count.pid.Store(0) }()
			return call(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n, outboxRows(t, pool) - before
	}
	for _, n := range []int32{0, 1, 3} {
		reads.Store(n)
		id := model.NewID()
		real, rows := statements(func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
				return err
			}
			count.n.Store(0) // the module's own INSERT is not Wrote's
			return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
		})
		if rows != 1 {
			t.Fatalf("%d reads: Wrote left %d rows, want 1", n, rows)
		}
		padded, rows := statements(func(tx pgx.Tx) error {
			return PadWrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id, "title": "a"}})
		})
		if rows != 0 {
			t.Errorf("%d reads: PadWrote left %d rows, want none", n, rows)
		}
		if padded != real {
			t.Errorf("%d reads in a Match: Wrote issued %d statements, PadWrote %d", n, real, padded)
		}
	}
	got := seen.all()[len(seen.all())-1]
	if got.Op != OpCreate || got.Old != nil || got.New["title"] != "a" || got.New["id"] == nil || got.New["id"] == "" || fmt.Sprint(got.New["version"]) != "1" {
		t.Errorf("the Match of the padded create was given %+v", got)
	}
	err := inTx(t, pool, false, func(tx pgx.Tx) error { return PadWrote(ctx, tx, Request{Resource: "beacon", Op: OpUpdate}) })
	if err == nil || !strings.Contains(err.Error(), "PadWrote") {
		t.Errorf("PadWrote of an update: %v, want an error", err)
	}
}

// A Match that reads from the transaction only when an Optional field is NULL (req.New["title"] == nil) does the same work for a padded create
// as for a real one: PadWrote gives the record the shape a stored row has, so an Optional field with no Default has no key (as a NULL column
// has none), a field with a Default has it, a required one has a placeholder of its type, and what the request names is taken as it is (a nil
// meaning NULL). Counted, never timed.
func TestPadWroteGivesTheShapeOfARow(t *testing.T) {
	var seen matchSeen
	titled := WithHandler(Handler{Name: "titled", Func: (&sink{}).handle, Resources: []string{"beacon"}, Match: func(ctx context.Context, r Request) []string {
		seen.add(r)
		if r.New["title"] == nil { // one statement more only when the field is NULL
			if _, err := ReaderFrom(ctx).List("beacon", 1); err != nil {
				panic(err)
			}
		}
		return []string{"t"}
	}})
	a, pool, count := wroteApp(t, titled)
	ctx := a.carry(t.Context())
	statements := func(call func(tx pgx.Tx) error) (n int64) {
		err := inTx(t, pool, true, func(tx pgx.Tx) error {
			count.pid.Store(tx.Conn().PgConn().PID())
			count.n.Store(0)
			defer func() { n = count.n.Load(); count.pid.Store(0) }()
			return call(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	wrote := func(put string, args ...any) int64 { // the module's own INSERT, then Wrote, counted from Wrote on
		id := model.NewID()
		return statements(func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, put, append([]any{id}, args...)...); err != nil {
				return err
			}
			count.n.Store(0)
			return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
		})
	}
	blank, titled1 := wrote(putBlank), wrote(putBeacon, "a")
	if blank == titled1 {
		t.Fatalf("the Match does the same work for a NULL title and a set one (%d statements): the test shows nothing", blank)
	}
	for _, c := range []struct {
		name  string
		req   Request
		want  int64 // the statements of the real write it stands for
		label any   // the label the Match must see
	}{
		{"no field named", Request{Resource: "beacon", Op: OpCreate}, blank, ""},
		{"an other field", Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"label": "mine"}}, blank, "mine"},
		{"the key, no value", Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"title": nil}}, blank, ""},
		{"a field named", Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"title": "mine"}}, titled1, ""},
	} {
		if padded := statements(func(tx pgx.Tx) error { return PadWrote(ctx, tx, c.req) }); padded != c.want {
			t.Errorf("%s: Wrote issued %d statements, PadWrote %d", c.name, c.want, padded)
		}
		all := seen.all()
		got := all[len(all)-1].New
		if _, has := got["title"]; has != (c.req.New["title"] != nil) {
			t.Errorf("%s: the Match was given %+v: the title key is %v", c.name, got, has)
		}
		if _, has := got["pin"]; has || fmt.Sprint(got["rank"]) != "7" || got["label"] != c.label {
			t.Errorf("%s: the Match was given %+v, want no pin, the Default rank 7 and the label %q", c.name, got, c.label)
		}
	}
}

// A Generated field has the value the database gave it in the record a real Match sees, so PadWrote gives it a value of its type, never none: a
// Match that reads from the transaction only when the field is NULL does the same work for a padded create as for a real one. Counted.
func TestPadWroteGivesAGeneratedFieldAValue(t *testing.T) {
	var seen matchSeen
	stamped := WithHandler(Handler{Name: "stamped", Func: (&sink{}).handle, Resources: []string{"beacon"}, Match: func(ctx context.Context, r Request) []string {
		seen.add(r)
		if r.New["stamp"] == nil { // one statement more only when the generated field is NULL
			if _, err := ReaderFrom(ctx).List("beacon", 1); err != nil {
				panic(err)
			}
		}
		return []string{"s"}
	}})
	a, pool, count := wroteApp(t, stamped)
	ctx := a.carry(t.Context())
	statements := func(call func(tx pgx.Tx) error) (n int64) {
		err := inTx(t, pool, true, func(tx pgx.Tx) error {
			count.pid.Store(tx.Conn().PgConn().PID())
			count.n.Store(0)
			defer func() { n = count.n.Load(); count.pid.Store(0) }()
			return call(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	id := model.NewID()
	real := statements(func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putBlank, id); err != nil {
			return err
		}
		count.n.Store(0)
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
	})
	if got := seen.all()[len(seen.all())-1].New["stamp"]; got != "db" {
		t.Fatalf("the real Match was given the stamp %v, want the database's db: the test shows nothing", got)
	}
	padded := statements(func(tx pgx.Tx) error {
		return PadWrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"label": "mine"}})
	})
	if padded != real {
		t.Errorf("Wrote issued %d statements, PadWrote %d: the Match told a generated field from a stored one", real, padded)
	}
	if got := seen.all()[len(seen.all())-1].New; got["stamp"] == nil {
		t.Errorf("the padded Match was given %+v, want a value for the generated stamp", got)
	}
}

// putOwned is an INSERT that stamps the creator as the store (and the sign-up of identity) does: created_by and created_kind are set, created_via is not.
const putOwned = `INSERT INTO beacons (id, version, created_at, updated_at, created_by, created_kind, rank, label) VALUES ($1, 1, now(), now(), 'ann', 'person', 3, 'l')`

// A real record has created_by, created_kind (and created_via when an agent made it) as the store stamps a create, so a Match that reads from
// the transaction only when the creator is there does the same work for a padded create as for a real one: PadWrote stamps the actor that
// Wrote takes (ctx's, else req.Actor as a person). Counted.
func TestPadWroteStampsTheCreator(t *testing.T) {
	var seen matchSeen
	owned := WithHandler(Handler{Name: "owned", Func: (&sink{}).handle, Resources: []string{"beacon"}, Match: func(ctx context.Context, r Request) []string {
		seen.add(r)
		if r.New["created_by"] != nil { // one statement more only when the creator is there
			if _, err := ReaderFrom(ctx).List("beacon", 1); err != nil {
				panic(err)
			}
		}
		return []string{"o"}
	}})
	a, pool, count := wroteApp(t, owned)
	ctx := a.carry(t.Context())
	statements := func(call func(tx pgx.Tx) error) (n int64) {
		err := inTx(t, pool, true, func(tx pgx.Tx) error {
			count.pid.Store(tx.Conn().PgConn().PID())
			count.n.Store(0)
			defer func() { n = count.n.Load(); count.pid.Store(0) }()
			return call(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	id := model.NewID()
	real := statements(func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putOwned, id); err != nil {
			return err
		}
		count.n.Store(0)
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}, Actor: "ann"})
	})
	if got := seen.all()[len(seen.all())-1].New; got["created_by"] != "ann" || got["created_kind"] != "person" || got["created_via"] != nil {
		t.Fatalf("the real Match was given %+v: the test shows nothing", got)
	}
	padded := statements(func(tx pgx.Tx) error {
		return PadWrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"label": "mine"}, Actor: "ann"})
	})
	if padded != real {
		t.Errorf("Wrote issued %d statements, PadWrote %d: the Match told a stored creator from a padded one", real, padded)
	}
	if got := seen.all()[len(seen.all())-1].New; got["created_by"] != "ann" || got["created_kind"] != "person" || got["created_via"] != nil {
		t.Errorf("the padded Match was given %+v, want created_by ann and created_kind person, no created_via", got)
	}
	// the principal of ctx, an agent acting for a person: its kind and its Via are stamped, and a member of New still wins
	agent := model.WithActor(ctx, model.Actor{ID: "bob", Via: "agent-7", Kind: KindAgent})
	if err := inTx(t, pool, false, func(tx pgx.Tx) error {
		return PadWrote(agent, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"created_kind": "robot"}, Actor: "mallory"})
	}); err != nil {
		t.Fatal(err)
	}
	if got := seen.all()[len(seen.all())-1].New; got["created_by"] != "bob" || got["created_kind"] != "robot" || got["created_via"] != "agent-7" {
		t.Errorf("the padded Match of an agent was given %+v, want created_by bob, created_kind robot (New's), created_via agent-7", got)
	}
}

// What Wrote costs does not say how many handlers selected the write: the statements it issues and nothing else of its time depend on the
// rows (one statement for 0, 1 or 3 rows), so a signup of a new address cannot be told from its handlers. Counted, never timed.
func TestWroteStatementsDoNotTellTheMatches(t *testing.T) {
	var matching atomic.Int32 // how many of the three handlers select the write
	h := func(name string, rank int32) Option {
		return WithHandler(Handler{Name: name, Func: (&sink{}).handle, Resources: []string{"beacon"}, Match: func(context.Context, Request) []string {
			if matching.Load() > rank {
				return []string{"t"}
			}
			return nil
		}})
	}
	a, pool, count := wroteApp(t, h("h0", 0), h("h1", 1), h("h2", 2))
	ctx := a.carry(t.Context())
	var statements []int64
	for _, rows := range []int32{0, 1, 3, 2} {
		matching.Store(rows)
		id := model.NewID()
		before := outboxRows(t, pool)
		err := inTx(t, pool, true, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
				return err
			}
			count.pid.Store(tx.Conn().PgConn().PID())
			count.n.Store(0)
			err := Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
			statements = append(statements, count.n.Load())
			count.pid.Store(0)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := outboxRows(t, pool) - before; got != int(rows) {
			t.Errorf("%d handlers select: %d rows written", rows, got)
		}
	}
	for _, n := range statements {
		if n != statements[0] || n != 2 { // the read of the record and the one insert
			t.Errorf("statements of Wrote by case: %v, want 2 each", statements)
			break
		}
	}
}
