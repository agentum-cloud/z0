// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/pgtest"
)

// z0.Do, the one transaction in which a module writes core's resources and its own tables.

// A DoNote is the resource a Do writes; a note whose body is "line" has its Hook write a DoLine, one whose body is "do" has its Hook try a Do.
type DoNote struct{ Schema }

func (DoNote) Fields() []Field {
	return []Field{String("body").MaxLen(40).Default(""), Enum("status").Values("open", "done").Default("open")}
}
func (DoNote) Actions() []Action { return []Action{Act("finish").Sets("status", "done").From("open")} }
func (DoNote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action != "" {
			doSeen.mu.Lock()
			doSeen.moves = append(doSeen.moves, req.Action)
			doSeen.mu.Unlock()
		}
		if req.Op != OpCreate {
			return nil
		}
		switch rec["body"] {
		case "line":
			_, err := WriterFrom(ctx).Create("do_line", map[string]any{"memo": "from the hook"})
			return err
		case "do":
			err := Do(ctx, As(Principal{Actor: "ann"}), func(Tx) error { return nil })
			doSeen.mu.Lock()
			doSeen.inHook = err
			doSeen.mu.Unlock()
		}
		return nil
	}
}

type DoLine struct{ Schema }

func (DoLine) Fields() []Field { return []Field{String("memo").MaxLen(20).Default("")} }
func (DoLine) Hook() Hook {
	return func(_ context.Context, req Request, _ map[string]any) error {
		doSeen.mu.Lock()
		doSeen.lines = append(doSeen.lines, req)
		doSeen.mu.Unlock()
		return nil
	}
}

var doSeen struct {
	mu     sync.Mutex
	lines  []Request // the requests the Hook of a DoLine was given
	inHook error     // what a Do inside a Hook answered
	asked  []asking  // what the rule of a DoNote was asked, and the principal of its context
	moves  []string  // the moves the Hook of a DoNote was told
}

type asking struct {
	req Request
	p   Principal
	ok  bool
}

func init() {
	rowsOf[reflect.TypeOf(DoNote{})] = noDeleteRows // a delete is refused: the row the refusals below meet
	rowsOf[reflect.TypeOf(DoLine{})] = "[" + allowRow + "]"
	spyOf[reflect.TypeOf(DoNote{})] = func(ctx context.Context, req Request) {
		p, ok := PrincipalFrom(ctx)
		doSeen.mu.Lock()
		doSeen.asked = append(doSeen.asked, asking{req, p, ok})
		doSeen.mu.Unlock()
	}
}

// doApp is an App of DoNote and DoLine on a scratch PostgreSQL database, with a private table the module writes by its own SQL, and its pool.
func doApp(t *testing.T, opts ...Option) (*App, *pgxpool.Pool) {
	t.Helper()
	doSeen.mu.Lock()
	doSeen.lines, doSeen.inHook, doSeen.asked, doSeen.moves = nil, nil, nil, nil
	doSeen.mu.Unlock()
	schemas := []Interface{DoNote{}, DoLine{}, DoKey{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowAllSeed(schemas), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String(), `CREATE TABLE do_private (id text PRIMARY KEY)`)
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := newEnv(processEnv(opts), schemas, append(allowAllSeed(schemas), append([]Option{WithPool(pool), quick}, opts...)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, pool
}

func rowsIn(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	q := `SELECT count(*) FROM ` + table
	if table == "z0_outbox" { // the test's own events: not the seeds' (the decision tables the start puts in force)
		q += ` WHERE resource NOT LIKE 'decision%'`
	}
	var n int
	if err := pool.QueryRow(t.Context(), q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var ann = Principal{Actor: "ann", Kind: KindPerson}

func privateRow(tx Tx) error {
	_, err := tx.SQL().Exec(tx.Context(), `INSERT INTO do_private (id) VALUES ('x')`)
	return err
}

// A refused write rolls back the private row written before it, and fails the Do even when fn swallows the error. An absent
// record and an invalid body are the public errors, and fail it too.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoARefusedWriteRollsBackThePrivateRow(t *testing.T) {
	a, pool := doApp(t, withHandler(Handler{Name: "rec", Func: (&sink{}).handle}))
	ctx := a.carry(t.Context())
	var id string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, err := tx.Create("do_note", map[string]any{"body": "kept"})
		id, _ = rec["id"].(string)
		return err
	}); err != nil || id == "" {
		t.Fatalf("a create: %v (id %q)", err, id)
	}
	notes, rows := rowsIn(t, pool, "do_notes"), rowsIn(t, pool, "z0_outbox")
	for name, fn := range map[string]func(Tx) error{
		"returned": func(tx Tx) error {
			if err := privateRow(tx); err != nil {
				return err
			}
			_, err := tx.Delete("do_note", id) // the table refuses a delete
			return err
		},
		"swallowed": func(tx Tx) error {
			if _, err := tx.Create("do_note", map[string]any{"body": "lost"}); err != nil {
				return err
			}
			if err := privateRow(tx); err != nil {
				return err
			}
			if _, err := tx.Delete("do_note", id); !errors.Is(err, ErrForbidden) {
				t.Errorf("delete answered %v", err)
			}
			return nil // fn goes on as if it were fine
		},
	} {
		if err := Do(ctx, As(ann), fn); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: the Do answered %v, want ErrForbidden", name, err)
		}
		if n := rowsIn(t, pool, "do_private"); n != 0 {
			t.Errorf("%s: %d private rows committed", name, n)
		}
		if n, r := rowsIn(t, pool, "do_notes"), rowsIn(t, pool, "z0_outbox"); n != notes || r != rows {
			t.Errorf("%s: %d notes and %d outbox rows, want %d and %d", name, n, r, notes, rows)
		}
	}
	for name, c := range map[string]struct {
		do   func(Tx) error
		want error
	}{
		"absent": {func(tx Tx) error {
			_, err := tx.Patch("do_note", "00000000-0000-4000-8000-000000000001", map[string]any{"body": "x"})
			return err
		}, ErrNotFound},
		"invalid": {func(tx Tx) error { _, err := tx.Create("do_note", map[string]any{"nope": 1}); return err }, ErrInvalid},
	} {
		err := Do(ctx, As(ann), func(tx Tx) error {
			if err := privateRow(tx); err != nil {
				return err
			}
			_ = c.do(tx) // swallowed
			return nil
		})
		if !errors.Is(err, c.want) || rowsIn(t, pool, "do_private") != 0 {
			t.Errorf("%s: the Do answered %v (%d private rows), want %v and none", name, err, rowsIn(t, pool, "do_private"), c.want)
		}
	}
}

// A write a Hook queues inside a Do runs as the Do's authority, one level down, with Outer, and has its own outbox row.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoAHookWriteRunsAsTheAuthorityWithOuter(t *testing.T) {
	a, pool := doApp(t, withHandler(Handler{Name: "rec", Func: (&sink{}).handle}))
	by := Principal{Actor: "ann", Via: "bot", Kind: KindAgent}
	if err := Do(a.carry(t.Context()), As(by), func(tx Tx) error {
		_, err := tx.Create("do_note", map[string]any{"body": "line"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	doSeen.mu.Lock()
	defer doSeen.mu.Unlock()
	if len(doSeen.lines) != 1 {
		t.Fatalf("the Hook of the line was called %d times", len(doSeen.lines))
	}
	l := doSeen.lines[0]
	if l.Actor != "ann" || l.Via != "bot" || l.Kind != KindAgent || l.Handler != "" {
		t.Errorf("the line was written as %+v", l)
	}
	if l.Outer == nil || l.Outer.Resource != "do_note" || l.Outer.Op != OpCreate {
		t.Errorf("the line's Outer is %+v", l.Outer)
	}
	if n, r := rowsIn(t, pool, "do_lines"), rowsIn(t, pool, "z0_outbox"); n != 1 || r != 2 {
		t.Errorf("%d lines and %d outbox rows, want 1 and 2 (the note's and the line's)", n, r)
	}
}

// A forced 40001 leaves the outbox rows of the last run only, and every run stamps the one instant z0.At gives.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoARerunLeavesTheOutboxOnceAndOneInstant(t *testing.T) {
	a, pool := doApp(t, withHandler(Handler{Name: "rec", Func: (&sink{}).handle}))
	var ats []time.Time
	runs := 0
	err := Do(a.carry(t.Context()), As(ann), func(tx Tx) error {
		runs++
		ats = append(ats, At(tx.Context()))
		if _, err := tx.Create("do_note", map[string]any{"body": "once"}); err != nil {
			return err
		}
		if runs == 1 {
			time.Sleep(3 * time.Millisecond)
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	})
	if err != nil || runs != 2 {
		t.Fatalf("the Do answered %v after %d runs, want nil after 2", err, runs)
	}
	if n, r := rowsIn(t, pool, "do_notes"), rowsIn(t, pool, "z0_outbox"); n != 1 || r != 1 {
		t.Errorf("%d notes and %d outbox rows, want 1 and 1", n, r)
	}
	if !ats[0].Equal(ats[1]) {
		t.Errorf("the runs saw two instants: %v and %v", ats[0], ats[1])
	}
	var created time.Time
	if err := pool.QueryRow(t.Context(), `SELECT created_at FROM do_notes`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if d := created.Sub(ats[0]).Abs(); d > time.Microsecond {
		t.Errorf("created_at %v is %v from z0.At %v", created, d, ats[0])
	}
}

// As(p) is the request the API builds for p, the one z0.Allowed asks: the same Actor, Via, Kind, Internal, Handler and token.
// z0.Allowed inside fn reads this transaction.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoAsIsTheRequestAllowedBuilds(t *testing.T) {
	a, _ := doApp(t)
	ctx := a.carry(t.Context())
	for name, p := range map[string]Principal{
		"person":  ann,
		"agent":   {Actor: "ann", Via: "bot", Kind: KindAgent, Scopes: []string{"do_notes:create"}, CheckScopes: true},
		"unknown": {Actor: "ann", Kind: "wizard"},
	} {
		doSeen.mu.Lock()
		doSeen.asked = nil
		doSeen.mu.Unlock()
		if err := Allowed(ctx, Request{Resource: "do_note", Op: OpCreate, New: map[string]any{"body": "q"}}, p); err != nil {
			t.Fatalf("%s: Allowed: %v", name, err)
		}
		if err := Do(ctx, As(p), func(tx Tx) error {
			if err := Allowed(tx.Context(), Request{Resource: "do_note", Op: OpCreate, New: map[string]any{"body": "q"}}, p); err != nil {
				return err
			}
			_, err := tx.Create("do_note", map[string]any{"body": "w"})
			return err
		}); err != nil {
			t.Fatalf("%s: Do: %v", name, err)
		}
		doSeen.mu.Lock()
		got := doSeen.asked
		doSeen.mu.Unlock()
		if len(got) != 3 { // Allowed, Allowed inside fn, the create
			t.Fatalf("%s: the rule was asked %d times", name, len(got))
		}
		q, w := got[0], got[2]
		if q.req.Actor != w.req.Actor || q.req.Via != w.req.Via || q.req.Kind != w.req.Kind || q.req.Anonymous != w.req.Anonymous ||
			q.req.Handler != w.req.Handler || w.req.Handler != "" ||
			q.ok != w.ok || !reflect.DeepEqual(q.p, w.p) {
			t.Errorf("%s: Allowed asked %+v as %+v, the Do wrote as %+v as %+v", name, q.req, q.p, w.req, w.p)
		}
	}
}

// A version activated after an Allowed answer decides the Do: the judge reads the policy in the Do's own transaction.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoAVersionActivatedAfterAnAllowedDecidesTheDo(t *testing.T) {
	a, pool := doApp(t, owned)
	ctx := a.carry(t.Context())
	req := Request{Resource: "do_note", Op: OpCreate, New: map[string]any{"body": "q"}}
	if err := Allowed(ctx, req, ann); err != nil {
		t.Fatalf("before: %v", err)
	}
	activate(t, a, "", DoNote{}, denyAction("create"))
	err := Do(ctx, As(ann), func(tx Tx) error {
		_, err := tx.Create("do_note", map[string]any{"body": "late"})
		return err
	})
	if !errors.Is(err, ErrForbidden) || rowsIn(t, pool, "do_notes") != 0 {
		t.Errorf("the Do answered %v with %d notes, want ErrForbidden and none", err, rowsIn(t, pool, "do_notes"))
	}
}

// A Do inside a Hook, a question or a Do is refused; the one inside a Do fails the outer Do even when fn swallows its error.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestADoInsideAHookAQuestionOrADoIsRefused(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	nothing := func(Tx) error { return nil }

	err := Do(ctx, As(ann), func(tx Tx) error {
		if err := privateRow(tx); err != nil {
			return err
		}
		if inner := Do(tx.Context(), As(ann), nothing); inner == nil {
			t.Error("a Do inside a Do ran")
		}
		return nil // swallowed
	})
	if err == nil || rowsIn(t, pool, "do_private") != 0 {
		t.Errorf("the outer Do answered %v with %d private rows, want an error and none", err, rowsIn(t, pool, "do_private"))
	}

	qctx, ok := questionAs(ctx, ann)
	if !ok {
		t.Fatal("no question context")
	}
	if err := Do(qctx, As(ann), nothing); err == nil {
		t.Error("a Do inside a question ran")
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/do_notes", strings.NewReader(`{"body":"do"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if w := httptest.NewRecorder(); func() int { a.ServeHTTP(w, req); return w.Code }() != http.StatusCreated {
		t.Fatalf("the create the Hook ran in did not go through")
	}
	doSeen.mu.Lock()
	defer doSeen.mu.Unlock()
	if doSeen.inHook == nil || !strings.Contains(doSeen.inHook.Error(), "Hook") {
		t.Errorf("a Do inside a Hook answered %v", doSeen.inHook)
	}
}

// Every write of a Tx is the operation a client's is: update, patch, a move (the Hook is told its name), delete and restore, and reads see them.
// A record is written once in a Do.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoWritesEveryOperationOfAClient(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	one := func(f func(tx Tx) (map[string]any, error)) map[string]any {
		t.Helper()
		var out map[string]any
		if err := Do(ctx, As(ann), func(tx Tx) (err error) { out, err = f(tx); return err }); err != nil {
			t.Fatal(err)
		}
		return out
	}
	note := one(func(tx Tx) (map[string]any, error) { return tx.Create("do_note", map[string]any{"body": "m"}) })
	id, _ := note["id"].(string)
	if r := one(func(tx Tx) (map[string]any, error) { return tx.Update("do_note", id, map[string]any{"body": "u"}) }); r["body"] != "u" {
		t.Errorf("update: %v", r)
	}
	if r := one(func(tx Tx) (map[string]any, error) { return tx.Patch("do_note", id, map[string]any{"body": "p"}) }); r["body"] != "p" {
		t.Errorf("patch: %v", r)
	}
	if r := one(func(tx Tx) (map[string]any, error) { return tx.Action("do_note", id, "finish", nil) }); r["status"] != "done" {
		t.Errorf("move: %v", r)
	}
	doSeen.mu.Lock()
	moves := append([]string(nil), doSeen.moves...)
	doSeen.mu.Unlock()
	if len(moves) != 1 || moves[0] != "finish" {
		t.Errorf("the Hook was told the moves %v, want [finish]", moves)
	}
	line := one(func(tx Tx) (map[string]any, error) { return tx.Create("do_line", map[string]any{"memo": "l"}) })
	lid, _ := line["id"].(string)
	one(func(tx Tx) (map[string]any, error) { return tx.Delete("do_line", lid) })
	if n := rowsIn(t, pool, "do_lines WHERE deleted_at IS NOT NULL"); n != 1 {
		t.Errorf("%d deleted lines", n)
	}
	one(func(tx Tx) (map[string]any, error) { return tx.Restore("do_line", lid) })
	err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Patch("do_note", id, map[string]any{"body": "1"}); err != nil {
			return err
		}
		got, ok, err := tx.Get("do_note", id)
		if err != nil || !ok || got["body"] != "1" {
			t.Errorf("a read sees the write: %v %v %v", got, ok, err)
		}
		if recs, err := tx.List("do_note", 10); err != nil || len(recs) != 1 {
			t.Errorf("list: %v %v", recs, err)
		}
		_, err = tx.Patch("do_note", id, map[string]any{"body": "2"}) // the same record again
		return err
	})
	if err == nil || rowsIn(t, pool, "do_notes WHERE body = '1'") != 0 {
		t.Errorf("a record written twice in a Do: %v", err)
	}
}

// A Do on a context that is not an app's, with the zero Authority, read-only or at READ COMMITTED (its judge reads the table in force:
// SERIALIZABLE, never lower), is refused with a plain error, and fn never runs.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoRefusesWhatItCannotRun(t *testing.T) {
	a, _ := doApp(t)
	ran := false
	nothing := func(Tx) error { ran = true; return nil }
	for name, err := range map[string]error{
		"no app":         Do(t.Context(), As(ann), nothing),
		"zero auth":      Do(a.carry(t.Context()), Authority{}, nothing),
		"read only":      Do(a.carry(t.Context()), As(ann), nothing, ReadOnlyTx()),
		"read committed": Do(a.carry(t.Context()), As(ann), nothing, ReadCommittedTx()),
		"bad principal":  Do(a.carry(t.Context()), As(Principal{Kind: KindAgent}), nothing),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if ran {
		t.Error("fn ran in a Do that was refused")
	}
}

// AllowedIn refuses a transaction Serializable began with ReadCommittedTx (a question read there could decide a write that a concurrent writer
// made stale) with an error that matches ErrForbidden; the same question in a SERIALIZABLE and in a ReadOnlyTx transaction is a yes.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestAllowedInRefusesAReadCommittedTransaction(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	req := Request{Resource: "do_note", Op: OpCreate, New: map[string]any{"body": "q"}}
	for name, c := range map[string]struct {
		opts []TxOption
		yes  bool
	}{
		"serializable":   {nil, true},
		"read only":      {[]TxOption{ReadOnlyTx()}, true},
		"read committed": {[]TxOption{ReadCommittedTx()}, false},
	} {
		var asked error
		if err := Serializable(ctx, pool, func(tx pgx.Tx) error { asked = AllowedIn(ctx, tx, req, ann); return nil }, c.opts...); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.yes != (asked == nil) || !c.yes && !errors.Is(asked, ErrForbidden) {
			t.Errorf("%s: AllowedIn answered %v, want yes %v (a no matching ErrForbidden)", name, asked, c.yes)
		}
	}
	// the level is asked of the database, never read from the Go type of tx (W6-ISO part 2, DL1): a savepoint of a READ COMMITTED transaction,
	// and a transaction the app began on the pool with pgx at READ COMMITTED or at REPEATABLE READ that writes, are refused; the app's own
	// SERIALIZABLE one is a yes
	var asked error
	if err := Serializable(ctx, pool, func(tx pgx.Tx) error {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = sp.Rollback(ctx) }()
		asked = AllowedIn(ctx, sp, req, ann)
		return nil
	}, ReadCommittedTx()); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(asked, ErrForbidden) {
		t.Errorf("a savepoint of a ReadCommittedTx transaction: AllowedIn answered %v, want a no matching ErrForbidden", asked)
	}
	for name, c := range map[string]struct {
		opts pgx.TxOptions
		yes  bool
	}{
		"own read committed":  {pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, false},
		"own repeatable read": {pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, false},
		"own serializable":    {pgx.TxOptions{IsoLevel: pgx.Serializable}, true},
	} {
		tx, err := pool.BeginTx(ctx, c.opts)
		if err != nil {
			t.Fatal(err)
		}
		asked := AllowedIn(ctx, tx, req, ann)
		_ = tx.Rollback(ctx)
		if c.yes != (asked == nil) || !c.yes && !errors.Is(asked, ErrForbidden) {
			t.Errorf("%s: AllowedIn answered %v, want yes %v (a no matching ErrForbidden)", name, asked, c.yes)
		}
	}
}

// A read of a Tx that fails (an unknown resource, a field the resource has not) fails the Do whatever fn does with the error, and commits no
// private row written before it.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoAReadThatFailsFailsTheDo(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	for name, read := range map[string]func(tx Tx) error{
		"get":  func(tx Tx) error { _, _, err := tx.Get("nothing", "00000000-0000-4000-8000-000000000001"); return err },
		"list": func(tx Tx) error { _, err := tx.List("nothing", 5); return err },
	} {
		var swallowed error
		err := Do(ctx, As(ann), func(tx Tx) error {
			if err := privateRow(tx); err != nil {
				return err
			}
			swallowed = read(tx)
			return nil // fn goes on as if it were fine
		})
		if swallowed == nil || err == nil || rowsIn(t, pool, "do_private") != 0 {
			t.Errorf("%s: the read answered %v, the Do %v with %d private rows, want an error from both and none", name, swallowed, err, rowsIn(t, pool, "do_private"))
		}
	}
}

// A 40001 that fn swallowed (the read of z0.Allowed, or a statement of its own) still aborts the transaction: the Do is run again, not
// answered with "commit unexpectedly resulted in rollback". The table of the notes is put behind a view whose WHERE raises 40001 once.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestASwallowedSerializationFailureIsRetried(t *testing.T) {
	pgtest.Own(t) // the test puts a view in place of a table
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	var note map[string]any
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { note, err = tx.Create("do_note", map[string]any{"body": "peer"}); return }); err != nil {
		t.Fatal(err)
	}
	failing(t, pool, "once", 1)
	for _, s := range []string{`ALTER TABLE do_notes RENAME TO do_notes_base`, `CREATE VIEW do_notes AS SELECT * FROM do_notes_base WHERE once()`} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	for name, swallow := range map[string]func(tx Tx){
		"allowed": func(tx Tx) {
			_ = Allowed(tx.Context(), Request{Resource: "do_note", Op: OpGet, Old: note}, ann)
		},
		"sql": func(tx Tx) { _, _ = tx.SQL().Exec(tx.Context(), "SELECT once()") },
	} {
		if _, err := pool.Exec(t.Context(), "SELECT setval('once_calls', 1, false); DELETE FROM do_private"); err != nil {
			t.Fatal(err)
		}
		runs := 0
		err := Do(ctx, As(ann), func(tx Tx) error {
			runs++
			if err := privateRow(tx); err != nil {
				return err
			}
			swallow(tx)
			return nil
		})
		if err != nil || runs != 2 || rowsIn(t, pool, "do_private") != 1 {
			t.Errorf("%s: the Do answered %v after %d runs with %d private rows, want nil after 2 and 1", name, err, runs, rowsIn(t, pool, "do_private"))
		}
	}
}

// A create of an id that exists (23505) is run again once and then fails; a list-then-delete that a concurrent delete overtakes (40001) runs
// again and sees no vanished row.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestDoRerunsOnADuplicateOnceAndOnAVanishedRow(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	id := "00000000-0000-4000-8000-0000000000aa"
	runs := 0
	create := func(tx Tx) error {
		runs++
		_, err := tx.Create("do_note", map[string]any{"id": id, "body": "dup"})
		return err
	}
	if err := Do(ctx, As(ann), create); err != nil || runs != 1 {
		t.Fatalf("the first create: %v after %d runs", err, runs)
	}
	runs = 0
	if err := Do(ctx, As(ann), create); err == nil || runs != 2 || rowsIn(t, pool, "do_notes") != 1 {
		t.Errorf("the second create of one id answered %v after %d runs with %d notes, want an error after 2 runs and 1 note", err, runs, rowsIn(t, pool, "do_notes"))
	}

	if err := Do(ctx, As(ann), func(tx Tx) error {
		_, err := tx.Create("do_line", map[string]any{"id": id, "memo": "gone"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	runs = 0
	var deleted int
	err := Do(ctx, As(ann), func(tx Tx) error {
		runs++
		deleted = 0
		recs, err := tx.List("do_line", 10)
		if err != nil {
			return err
		}
		if runs == 1 { // a concurrent delete commits after the list
			if _, err := pool.Exec(t.Context(), `UPDATE do_lines SET deleted_at = now() WHERE id = $1`, id); err != nil {
				return err
			}
		}
		for _, r := range recs {
			if _, err := tx.Delete("do_line", r["id"].(string)); err != nil {
				return err
			}
			deleted++
		}
		return nil
	})
	if err != nil || runs != 2 || deleted != 0 {
		t.Errorf("a list-then-delete overtaken by a delete: %v after %d runs deleting %d, want nil after 2 runs deleting none", err, runs, deleted)
	}
}
