// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/engine"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- do ----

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
	after(t, pool.Close)
	a, err := newEnv(processEnv(opts), schemas, append(allowAllSeed(schemas), append([]Option{WithPool(pool), quick}, opts...)...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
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
	_, err := tx.raw.Exec(tx.Context(), `INSERT INTO do_private (id) VALUES ('x')`)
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
			if mark := model.InternalFrom(tx.Context()); mark != "" {
				t.Errorf("%s: code attribution was used as handler authority: %q", name, mark)
			}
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
		"read only":      Do(a.carry(t.Context()), As(ann), nothing, readOnlyTx()),
		"read committed": Do(a.carry(t.Context()), As(ann), nothing, readCommittedTx()),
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

// AllowedIn refuses a transaction Serializable began with readCommittedTx (a question read there could decide a write that a concurrent writer
// made stale) with an error that matches ErrForbidden; the same question in a SERIALIZABLE and in a readOnlyTx transaction is a yes.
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
		"read only":      {[]TxOption{readOnlyTx()}, true},
		"read committed": {[]TxOption{readCommittedTx()}, false},
	} {
		var asked error
		if err := serializable(ctx, pool, func(tx pgx.Tx) error { asked = allowedIn(ctx, tx, req, ann); return nil }, c.opts...); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.yes != (asked == nil) || !c.yes && !errors.Is(asked, ErrForbidden) {
			t.Errorf("%s: AllowedIn answered %v, want yes %v (a no matching ErrForbidden)", name, asked, c.yes)
		}
	}
	// the level is asked of the database, never read from the Go type of tx: a savepoint of a READ COMMITTED transaction,
	// and a transaction the app began on the pool with pgx at READ COMMITTED or at REPEATABLE READ that writes, are refused; the app's own
	// SERIALIZABLE one is a yes
	var asked error
	if err := serializable(ctx, pool, func(tx pgx.Tx) error {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = sp.Rollback(ctx) }()
		asked = allowedIn(ctx, sp, req, ann)
		return nil
	}, readCommittedTx()); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(asked, ErrForbidden) {
		t.Errorf("a savepoint of a readCommittedTx transaction: AllowedIn answered %v, want a no matching ErrForbidden", asked)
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
		asked := allowedIn(ctx, tx, req, ann)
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
		"sql": func(tx Tx) { _, _ = tx.raw.Exec(tx.Context(), "SELECT once()") },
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

// ---- do_absent ----

// tx.CreateIfAbsent: a create that makes the record only when no live record holds its unique key, in one statement, the same statements for a
// taken and a free key.

// AbsentUser has one unique key, the email. Its Hook counts its calls and asks for a write when the note says so; its table refuses a service.
type AbsentUser struct{ Schema }

func (AbsentUser) Fields() []Field {
	return []Field{String("email").MaxLen(40).Unique(), String("note").MaxLen(40).Default("")}
}

func (AbsentUser) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		absentHooks.Add(1)
		if rec["note"] == "write" && req.Op == OpCreate {
			_, err := WriterFrom(ctx).Create("absent_user", map[string]any{"email": "from-the-hook"})
			return err
		}
		return nil
	}
}

// AbsentSeat holds its key (the seat) only while it is not released: a partial unique index.
type AbsentSeat struct{ Schema }

func (AbsentSeat) Fields() []Field {
	return []Field{String("seat").MaxLen(20), Time("released_at").Optional()}
}
func (AbsentSeat) Indexes() []Index { return []Index{Unique("seat").WhereNull("released_at")} }

// AbsentNone declares no unique key, AbsentTwo two.
type (
	AbsentNone struct{ Schema }
	AbsentTwo  struct{ Schema }
)

func (AbsentNone) Fields() []Field { return []Field{String("name").MaxLen(20).Default("")} }
func (AbsentTwo) Fields() []Field {
	return []Field{String("a").MaxLen(20).Unique(), String("b").MaxLen(20).Unique()}
}

var absentHooks atomic.Int64

const absentUserRows = `[{"key":"no-svc","when":{"field":"$request.kind","eq":"service"},"then":{"effect":"deny"}},` + allowRow + `]`

// sqlLog keeps the text of every statement the connection of the transaction under test starts.
type sqlLog struct {
	pid atomic.Uint32
	mu  sync.Mutex
	sql []string
}

func (l *sqlLog) TraceQueryStart(ctx context.Context, conn *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if p := l.pid.Load(); p != 0 && conn.PgConn().PID() == p {
		l.mu.Lock()
		l.sql = append(l.sql, d.SQL)
		l.mu.Unlock()
	}
	return ctx
}

func (*sqlLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// a write rides a batch (an announcement and the write): each statement of it is kept too
func (*sqlLog) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (l *sqlLog) TraceBatchQuery(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchQueryData) {
	l.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: d.SQL})
}
func (*sqlLog) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// absentApp is an App of the Absent resources on a scratch PostgreSQL database, with a trigger that counts every UPDATE of a user, and the
// log of the statements.
func absentApp(t *testing.T, opts ...Option) (*App, *pgxpool.Pool, *sqlLog) {
	t.Helper()
	schemas := []Interface{AbsentUser{}, AbsentSeat{}, AbsentNone{}, AbsentTwo{}}
	seed := seedTables(table{AbsentUser{}, absentUserRows}, table{AbsentSeat{}, "[" + allowRow + "]"}, table{AbsentNone{}, "[" + allowRow + "]"}, table{AbsentTwo{}, "[" + allowRow + "]"})
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(slices.Clone(seed), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String(), `CREATE TABLE absent_audit (n int)`,
		`CREATE FUNCTION absent_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO absent_audit VALUES (1); RETURN NEW; END $$`,
		`CREATE TRIGGER absent_upd BEFORE UPDATE ON absent_users FOR EACH ROW EXECUTE FUNCTION absent_note()`)
	cfg, err := pgxpool.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	log := &sqlLog{}
	cfg.ConnConfig.Tracer = log
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(seed, append([]Option{WithPool(pool), quick}, opts...)...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a, pool, log
}

func absentCreate(ctx context.Context, t *testing.T, auth Authority, resource string, rec map[string]any) (id string, made bool, err error) {
	t.Helper()
	err = Do(ctx, auth, func(tx Tx) (err error) { id, made, err = tx.CreateIfAbsent(resource, rec); return err })
	return id, made, err
}

// A free key makes the record and answers its id; a taken key makes nothing and answers the id of the record that holds it: the store is as it
// was (one row, version 1, no UPDATE trigger fired, one outbox row), the body of the second call is not kept, and a key held only by a deleted
// record is free.
//
//testhygiene:serial writes absentHooks, package state other tests share
func TestCreateIfAbsentMakesOnceAndAnswersTheHolder(t *testing.T) {
	a, pool, _ := absentApp(t, withHandler(Handler{Name: "rec", Func: (&sink{}).handle}))
	ctx := a.carry(t.Context())
	id, made, err := absentCreate(ctx, t, As(ann), "absent_user", map[string]any{"email": "a@x", "note": "first"})
	if err != nil || !made || id == "" {
		t.Fatalf("a free key: %q %v %v", id, made, err)
	}
	again, made, err := absentCreate(ctx, t, As(ann), "absent_user", map[string]any{"email": "a@x", "note": "second"})
	if err != nil || made || again != id {
		t.Fatalf("a taken key: %q %v %v, want the id %q and made false", again, made, err, id)
	}
	var version int
	var note string
	if err := pool.QueryRow(t.Context(), `SELECT version, note FROM absent_users WHERE id = $1`, id).Scan(&version, &note); err != nil || version != 1 || note != "first" {
		t.Errorf("the record: version %d note %q (%v), want 1 and first", version, note, err)
	}
	if n, rows, audit := rowsIn(t, pool, "absent_users"), rowsIn(t, pool, "z0_outbox"), rowsIn(t, pool, "absent_audit"); n != 1 || rows != 1 || audit != 0 {
		t.Errorf("%d users, %d outbox rows, %d updates: want 1, 1 and 0", n, rows, audit)
	}

	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("absent_user", id); return err }); err != nil {
		t.Fatal(err)
	}
	fresh, made, err := absentCreate(ctx, t, As(ann), "absent_user", map[string]any{"email": "a@x"})
	if err != nil || !made || fresh == id {
		t.Errorf("a key held by a deleted record: %q %v %v, want a new record", fresh, made, err)
	}
}

// A partial unique key (live rows and the tuple's own condition): the conflict target and the look for the holder both name it, so a seat that
// is released is free, and a seat that is held answers its holder.
//
//testhygiene:serial writes absentHooks, package state other tests share
func TestCreateIfAbsentGoesByThePartialIndex(t *testing.T) {
	a, _, _ := absentApp(t)
	ctx := a.carry(t.Context())
	id, made, err := absentCreate(ctx, t, As(ann), "absent_seat", map[string]any{"seat": "s1"})
	if err != nil || !made {
		t.Fatalf("free seat: %v %v", made, err)
	}
	if held, made, err := absentCreate(ctx, t, As(ann), "absent_seat", map[string]any{"seat": "s1"}); err != nil || made || held != id {
		t.Fatalf("held seat: %q %v %v, want %q", held, made, err, id)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error {
		_, err := tx.Patch("absent_seat", id, map[string]any{"released_at": "2026-01-01T00:00:00Z"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if again, made, err := absentCreate(ctx, t, As(ann), "absent_seat", map[string]any{"seat": "s1"}); err != nil || !made || again == id {
		t.Errorf("released seat: %q %v %v, want a new record", again, made, err)
	}
}

// What the call issues to the database does not tell whether the key was taken: the same statements in the same order, the one insert-or-select
// statement and the one outbox statement in both, whatever the Match reads; and the rows are not the same only where they must be: one outbox
// row for the free key, none for the taken one.
//
//testhygiene:serial writes absentHooks, package state other tests share
func TestCreateIfAbsentIssuesTheSameStatementsForATakenAndAFreeKey(t *testing.T) {
	var reads atomic.Int32
	a, pool, log := absentApp(t, withHandler(Handler{Name: "rec", Func: (&sink{}).handle, Resources: []string{"absent_user"}, Match: func(ctx context.Context, _ Request) []string {
		for range reads.Load() {
			if _, err := ReaderFrom(ctx).List("absent_user", 1); err != nil {
				panic(err)
			}
		}
		return []string{"m"}
	}}))
	ctx := a.carry(t.Context())
	statements := func(email string) (sql []string, rows int) {
		before := rowsIn(t, pool, "z0_outbox")
		err := Do(ctx, As(ann), func(tx Tx) error {
			log.pid.Store(tx.raw.Conn().PgConn().PID())
			log.mu.Lock()
			log.sql = nil
			log.mu.Unlock()
			_, _, err := tx.CreateIfAbsent("absent_user", map[string]any{"email": email})
			log.mu.Lock()
			sql = slices.Clone(log.sql)
			log.mu.Unlock()
			log.pid.Store(0)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return sql, rowsIn(t, pool, "z0_outbox") - before
	}
	for _, n := range []int32{0, 1, 3} {
		reads.Store(n)
		email := "same" + string(rune('0'+n))
		free, freeRows := statements(email)
		taken, takenRows := statements(email)
		if freeRows != 1 || takenRows != 0 {
			t.Errorf("%d reads: %d outbox rows for the free key and %d for the taken, want 1 and 0", n, freeRows, takenRows)
		}
		if !slices.Equal(free, taken) {
			t.Errorf("%d reads: the free key issued\n%q\nthe taken key\n%q", n, free, taken)
		}
		for name, sql := range map[string][]string{"free": free, "taken": taken} {
			var ins, out, upd int
			for _, s := range sql {
				switch {
				case strings.Contains(s, "ON CONFLICT"):
					ins++
				case strings.Contains(s, "z0_outbox"):
					out++
				case strings.HasPrefix(s, "UPDATE"):
					upd++
				}
			}
			if ins != 1 || out != 1 || upd != 0 {
				t.Errorf("%d reads, %s key: %d insert-or-select, %d outbox and %d update statements, want 1, 1 and 0 in %q", n, name, ins, out, upd, sql)
			}
			if strings.Contains(strings.Join(sql, ";"), "DO UPDATE") {
				t.Errorf("%s key: the statement updates a taken record", name)
			}
		}
	}
}

// The judge and the Hook come first for a taken key as for a free one; a resource with no unique key, with two (the call names none) and a Hook
// that asks for a write (the record may not be made) are refused loudly, and each fails the Do.
//
//testhygiene:serial writes absentHooks, package state other tests share
func TestCreateIfAbsentRefusals(t *testing.T) {
	a, _, _ := absentApp(t)
	ctx := a.carry(t.Context())
	svc := Principal{Actor: "key", Kind: KindService}
	if _, _, err := absentCreate(ctx, t, As(ann), "absent_user", map[string]any{"email": "taken"}); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"taken", "free"} {
		if _, _, err := absentCreate(ctx, t, As(svc), "absent_user", map[string]any{"email": email}); !errors.Is(err, ErrForbidden) {
			t.Errorf("a service on the %s key: %v, want ErrForbidden", email, err)
		}
	}
	hooks := absentHooks.Load()
	for _, email := range []string{"taken", "free"} {
		_, _, err := absentCreate(ctx, t, As(ann), "absent_user", map[string]any{"email": email, "note": "write"})
		if err == nil || !strings.Contains(err.Error(), "asked for a write") {
			t.Errorf("a Hook that asks for a write, %s key: %v, want a refusal", email, err)
		}
	}
	if n := absentHooks.Load() - hooks; n != 2 {
		t.Errorf("the Hook ran %d times for two calls: it must run for a taken key as for a free one", n)
	}
	for resource, want := range map[string]string{"absent_none": "no unique key", "absent_two": "2 unique keys"} {
		if _, _, err := absentCreate(ctx, t, As(ann), resource, map[string]any{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want a refusal that says %q", resource, err, want)
		}
	}
}

// A resource with two unique keys: CreateIfAbsentOn goes by the one it names (a key of its own, in any order of a tuple's columns), answers the holder of
// that key whatever the other key says, refuses a name that is none of its keys with the ones it has, and a record whose other key is taken ends the Do.
//
//testhygiene:serial writes absentHooks, package state other tests share
func TestCreateIfAbsentOnNamesTheKey(t *testing.T) {
	a, _, _ := absentApp(t)
	ctx := a.carry(t.Context())
	on := func(key string, rec map[string]any) (id string, made bool, err error) {
		err = Do(ctx, As(ann), func(tx Tx) (err error) { id, made, err = tx.CreateIfAbsentOn("absent_two", key, rec); return err })
		return id, made, err
	}
	first, made, err := on("a", map[string]any{"a": "1", "b": "x"})
	if err != nil || !made {
		t.Fatalf("a free key a: %q %v %v", first, made, err)
	}
	if id, made, err := on("a", map[string]any{"a": "1", "b": "y"}); err != nil || made || id != first {
		t.Errorf("the key a taken: %q %v %v, want %q and made false", id, made, err, first)
	}
	if id, made, err := on("b", map[string]any{"a": "2", "b": "x"}); err != nil || made || id != first {
		t.Errorf("the key b taken: %q %v %v, want %q and made false (the key b, not a)", id, made, err, first)
	}
	if id, made, err := on("b", map[string]any{"a": "2", "b": "y"}); err != nil || !made || id == first {
		t.Errorf("a free key b: %q %v %v", id, made, err)
	}
	if _, _, err := on("b", map[string]any{"a": "1", "b": "z"}); err == nil {
		t.Error("the key b free and the key a taken: want the unique violation of a")
	}
	for _, key := range []string{"", "c", "a,b"} {
		if _, _, err := on(key, map[string]any{"a": "9", "b": "9"}); err == nil || !strings.Contains(err.Error(), "unique key") {
			t.Errorf("the key %q: %v, want a refusal that names the keys", key, err)
		}
	}
}

// Two Dos that make the same key: the second one waits for the first, and when the first commits it ends in 40001 and runs again, and its
// second run finds the key taken (made false, the first one's id).
//
//testhygiene:serial writes absentHooks, package state other tests share
func TestCreateIfAbsentTwoTransactionsOneKey(t *testing.T) {
	a, pool, _ := absentApp(t)
	ctx := a.carry(t.Context())
	var (
		inserted, release = make(chan struct{}), make(chan struct{})
		once              sync.Once
		firstID           string
		firstMade         bool
		firstErr, secErr  error
		runs              atomic.Int32
		secID             string
		secMade           bool
		wg                sync.WaitGroup
	)
	wg.Go(func() {
		firstErr = Do(ctx, As(ann), func(tx Tx) (err error) {
			firstID, firstMade, err = tx.CreateIfAbsent("absent_user", map[string]any{"email": "race"})
			once.Do(func() { close(inserted) })
			<-release
			return err
		})
	})
	<-inserted
	wg.Go(func() {
		secErr = Do(ctx, As(ann), func(tx Tx) (err error) {
			runs.Add(1)
			secID, secMade, err = tx.CreateIfAbsent("absent_user", map[string]any{"email": "race"})
			return err
		})
	})
	deadline := time.Now().Add(pgtest.Patience)
	for { // the second insert waits for the first one's lock
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE 'WITH ins AS%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("the second insert never waited for the first")
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	if firstErr != nil || secErr != nil {
		t.Fatalf("the Dos ended with %v and %v", firstErr, secErr)
	}
	if !firstMade || secMade || secID != firstID || runs.Load() != 2 {
		t.Errorf("first made %v; second made %v id %q (first %q) after %d runs, want true, false, the same id and 2 runs", firstMade, secMade, secID, firstID, runs.Load())
	}
	if n := rowsIn(t, pool, "absent_users"); n != 1 {
		t.Errorf("%d users, want 1", n)
	}
}

// ---- do_digest ----

// A DoKey holds a Digest field: z0 draws its value and a Do's write of it answers the value once, to a person with no Via.
type DoKey struct{ Schema }

func (DoKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active").Default("pending").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (DoKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending"), Act("rename").Input("name")}
}

// doKeyRow is the stored digest and hint of the key named name (nil for none).
func doKeyRow(t *testing.T, pool *pgxpool.Pool, name string) (token, hint *string) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT token, hint FROM do_keys WHERE name = $1`, name).Scan(&token, &hint); err != nil {
		t.Fatal(err)
	}
	return token, hint
}

// SecretDigest.persons: a Do's create of a Digest resource answers the value, under the digest field's name, to a person with no Via
// only, as REST's create does; the value hashes to the stored digest. Every other principal gets a pending record (no value, no digest, no
// hint), and no principal is refused (400 generated) and makes no row.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestADoIsShownTheValueOnlyAsAPersonWithNoVia(t *testing.T) {
	m, opt := plugHandler(Handler{Name: "do_mod"})
	a, pool := doApp(t, opt)
	ctx := a.carry(t.Context())
	var made map[string]any
	if err := Do(ctx, As(ann), func(tx Tx) (err error) {
		made, err = tx.Create("do_key", map[string]any{"name": "ann"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	val, _ := made["token"].(string)
	token, hint := doKeyRow(t, pool, "ann")
	switch {
	case !keyShape.MatchString(val):
		t.Fatalf("the answer holds token %q, want p_ and 43 characters", val)
	case token == nil || *token != model.DigestHex(val):
		t.Errorf("stored digest %v, want the hex SHA-256 of the value", token)
	case hint == nil || *hint != val[:6] || made["hint"] != val[:6]:
		t.Errorf("hint stored %v, answered %v, want %q", hint, made["hint"], val[:6])
	case made["status"] != "active":
		t.Errorf("status %v, want the create judged as the activate too: active", made["status"])
	}
	pending := map[string]Authority{
		"agent":                As(Principal{Actor: "bot", Kind: KindAgent}),
		"service":              As(Principal{Actor: "job", Kind: KindService}),
		"unknown kind":         As(Principal{Actor: "x"}),
		"person via an agent":  As(Principal{Actor: "ann", Kind: KindPerson, Via: "bot"}),
		"person via a person":  As(Principal{Actor: "ann", Kind: KindPerson, Via: "bob"}),
		"handler for agent":    AsHandlerFor(m, Principal{Actor: "bot", Kind: KindAgent}),
		"handler for a person": AsHandlerFor(m, ann), // module code acting for a person is not the person: a service via a person (SecretDigest)
	}
	for name, auth := range pending {
		var rec map[string]any
		if err := Do(ctx, auth, func(tx Tx) (err error) {
			rec, err = tx.Create("do_key", map[string]any{"name": name})
			return err
		}); err != nil {
			t.Errorf("%s: %v, want a pending record", name, err)
			continue
		}
		if _, has := rec["token"]; has || rec["hint"] != nil {
			t.Errorf("%s: the answer holds a value or a hint: %v", name, rec)
		}
		if token, hint := doKeyRow(t, pool, name); token != nil || hint != nil {
			t.Errorf("%s: a pending row holds a digest or a hint", name)
		}
	}
	rows := rowsIn(t, pool, "do_keys")
	for name, auth := range map[string]Authority{"no principal": As(Principal{}), "a handler with no principal": AsHandler(m)} {
		err := Do(ctx, auth, func(tx Tx) error { _, err := tx.Create("do_key", map[string]any{"name": name}); return err })
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "signed-in caller") || rowsIn(t, pool, "do_keys") != rows {
			t.Errorf("%s: %v (%d rows, was %d), want the generated refusal and no row", name, err, rowsIn(t, pool, "do_keys"), rows)
		}
	}
}

// The value is in no log, outbox row or error text; a Do that fails leaves no value in its error.
//
//testhygiene:serial slog.SetDefault: it reads the process log; writes doSeen, package state other tests share
func TestADoNeverLeaksTheValue(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	var logs syncBuffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(was) })
	var made map[string]any
	err := Do(ctx, As(ann), func(tx Tx) (err error) {
		if made, err = tx.Create("do_key", map[string]any{"name": "ann"}); err != nil {
			return err
		}
		_, err = tx.Action("do_key", made["id"].(string), "activate", nil) // the key is active: refused, and says nothing of the value
		return err
	})
	val, _ := made["token"].(string)
	if val == "" || err == nil || strings.Contains(err.Error(), val) {
		t.Fatalf("value %q, error %v, want a value and an error that does not name it", val, err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) (e error) { made, e = tx.Create("do_key", map[string]any{"name": "again"}); return e }); err != nil {
		t.Fatal(err)
	}
	val, _ = made["token"].(string)
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE to_jsonb(z0_outbox)::text LIKE '%' || $1 || '%'`, val).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d outbox rows hold the value (%v)", n, err)
	}
	if strings.Contains(logs.String(), val) {
		t.Errorf("a log line holds the value")
	}
}

// The activate of a Do is core's activate as REST dispatches it (no declared move is needed to name it): by a person with no Via it
// answers the value, which hashes to the stored digest; by an agent or a person via a person it is a refusal that stores nothing; a second
// activate makes no value.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestADoActivateShowsTheValueToAPersonOnly(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	var id string
	if err := Do(ctx, As(Principal{Actor: "bot", Kind: KindAgent}), func(tx Tx) error {
		rec, err := tx.Create("do_key", map[string]any{"name": "p"})
		id, _ = rec["id"].(string)
		return err
	}); err != nil || id == "" {
		t.Fatalf("pending create: %v", err)
	}
	for name, who := range map[string]Principal{
		"agent":               {Actor: "bot", Kind: KindAgent},
		"person via a person": {Actor: "ann", Kind: KindPerson, Via: "bob"},
	} {
		err := Do(ctx, As(who), func(tx Tx) error { _, err := tx.Action("do_key", id, "activate", nil); return err })
		if token, _ := doKeyRow(t, pool, "p"); !errors.Is(err, ErrForbidden) || token != nil {
			t.Errorf("%s: %v (digest %v), want a refusal and nothing stored", name, err, token)
		}
	}
	var rec map[string]any
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { rec, err = tx.Action("do_key", id, "activate", nil); return err }); err != nil {
		t.Fatal(err)
	}
	val, _ := rec["token"].(string)
	token, hint := doKeyRow(t, pool, "p")
	if !keyShape.MatchString(val) || token == nil || *token != model.DigestHex(val) || hint == nil || *hint != val[:6] {
		t.Errorf("activate answered %v, stored %v / %v, want the value, its digest and its hint", rec, token, hint)
	}
	err := Do(ctx, As(ann), func(tx Tx) (e error) { rec, e = tx.Action("do_key", id, "activate", nil); return e })
	if err == nil || rec != nil {
		t.Errorf("second activate: %v, %v, want a refusal that shows no value", err, rec)
	}
}

// A cited Do (an override's first write, Tx.cited) whose action body names created_at of a Digest resource, which z0 makes (the window of a
// pending key), is answered the engine's invalid, never approval_refused: the engine refuses the body before any request is checked.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestACitedDoThatNamesCreatedAtIsInvalid(t *testing.T) {
	a, _ := doApp(t)
	ctx := a.carry(t.Context())
	var id string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, err := tx.Create("do_key", map[string]any{"name": "k"})
		id, _ = rec["id"].(string)
		return err
	}); err != nil || id == "" {
		t.Fatalf("create: %v", err)
	}
	r := a.peers["do_key"]
	ops := model.Catalogue(r)
	i := slices.IndexFunc(ops, func(o model.Operation) bool { return o.ID == "rename_do_key" })
	if i < 0 {
		t.Fatal("no rename_do_key in the catalogue")
	}
	p := &model.Pending{ID: model.NewID(), Op: ops[i], Resource: r.Name, Record: id}
	cited := model.WithCovered(model.WithPending(ctx, p), ann.Actor, ann.Via)
	err := Do(cited, As(ann), func(tx Tx) error {
		_, err := tx.Action("do_key", id, "rename", map[string]any{"name": "k2", "created_at": "2026-01-01T00:00:00Z"})
		return err
	})
	if !errors.Is(err, ErrInvalid) || errors.Is(err, model.ErrApprovalRefused) || !strings.Contains(err.Error(), "created_at") {
		t.Errorf("a cited Do whose body names created_at: %v, want the engine's invalid at created_at", err)
	}
}

// CreateIfAbsent of a Digest resource stays refused (its value would be lost on a taken key), with a text that names Digest.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestADoCreateIfAbsentOfADigestResourceIsRefused(t *testing.T) {
	a, pool := doApp(t)
	err := Do(a.carry(t.Context()), As(ann), func(tx Tx) error {
		_, _, err := tx.CreateIfAbsent("do_key", map[string]any{"name": "k"})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "Digest") || rowsIn(t, pool, "do_keys") != 0 {
		t.Errorf("CreateIfAbsent answered %v, want a refusal naming Digest and no row", err)
	}
}

// SecretDigest.persons, "flow run": a flow's step that creates a Digest resource acts as the flow's service via the starter, so it
// makes a pending record: no value in the step's row or the run, no digest and no hint stored.
func TestAFlowStepThatCreatesADigestResourceMakesAPendingRecord(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{DoKey{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		fid, vid := w.flow("keys", defOf(`{"stepId":"mk","operationId":"create_do_key","requestBody":{"name":"fk"}}`))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.run(run), w.steps(run))
		}
		var token, hint *string
		if err := w.pool.QueryRow(t.Context(), `SELECT token, hint FROM do_keys WHERE name = 'fk'`).Scan(&token, &hint); err != nil {
			t.Fatal(err)
		}
		if token != nil || hint != nil {
			t.Errorf("the flow's record holds a digest %v or a hint %v, want a pending record", token, hint)
		}
		if v := valueShape.FindString(fmt.Sprint(w.run(run), w.steps(run))); v != "" {
			t.Errorf("the run or its steps hold a value: %q", v)
		}
	})
}

// valueShape is a shown value anywhere in a text (keyShape is the whole text).
var valueShape = regexp.MustCompile(`p_[A-Za-z0-9_-]{43}`)

func init() { rowsOf[reflect.TypeOf(DoKey{})] = "[" + allowRow + "]" }

// ---- do_referenced ----

// referencedApp is an app over a scratch database holding schemas, every row allowed, and the context a Do needs.
func referencedApp(t *testing.T, schemas []Interface) context.Context {
	t.Helper()
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, allowTables(schemas...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(allowTables(schemas...), WithPool(pool), quick)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a.carry(t.Context())
}

// A Do deletes as a client's DELETE does: while a live record names the record, the delete is refused as Referenced (check B of the
// law of references), and once the namer is deleted it goes through.
func TestADoRefusesToDeleteARecordALiveRecordNames(t *testing.T) {
	t.Parallel()
	ctx := referencedApp(t, []Interface{Dept{}, Transfer{}})
	var dept, transfer string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		d, err := tx.Create("dept", map[string]any{})
		if err != nil {
			return err
		}
		dept, _ = d["id"].(string)
		tr, err := tx.Create("transfer", map[string]any{"from_id": dept, "to_id": dept})
		transfer, _ = tr["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("dept", dept); return err })
	if _, ok := errors.AsType[*engine.Referenced](err); !ok {
		t.Errorf("a delete of a record a live record names: %v, want Referenced", err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Delete("transfer", transfer); err != nil {
			return err
		}
		_, err := tx.Delete("dept", dept)
		return err
	}); err != nil {
		t.Errorf("a delete once the namer is deleted: %v", err)
	}
}

// A NamedNode may name another of its kind. When one is deleted its Hook asks, through the Writer, for what the plan says.
type NamedNode struct{ Schema }

type namedPlan struct {
	del            map[string]string // a node's id: the node its Hook deletes
	restore, other string            // the node whose Hook restores itself, and the one whose Hook makes a node naming itself
}

var named atomic.Pointer[namedPlan]

func (NamedNode) Fields() []Field { return nil }
func (NamedNode) Edges() []Edge   { return []Edge{To("parent", NamedNode{}).Optional()} }
func (NamedNode) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		p := named.Load()
		if req.Op != OpDelete || p == nil {
			return nil
		}
		id, _ := rec["id"].(string)
		w := WriterFrom(ctx)
		if p.restore == id {
			if err := w.Restore("named_node", id); err != nil {
				return err
			}
		}
		if p.other == id {
			if _, err := w.Create("named_node", map[string]any{"parent_id": id}); err != nil {
				return err
			}
		}
		if kid := p.del[id]; kid != "" {
			return w.Delete("named_node", kid)
		}
		return nil
	}
}

// Law: Reference.delete_chain_preserves
// Check B of a delete reads the state after the writes its Hook asked for, in the same
// transaction (A names B names C, and A is deleted): a Hook that deletes the namers, at any depth, lets the delete go through; a
// namer it leaves, one level down too, is Referenced and nothing stays written; a node it makes naming the deleted one fails check A
// at once (the deleted record is stored before its queue runs), and one that restores the record it deletes is refused (a record
// is written once on a chain).
//
//testhygiene:serial writes named, package state other tests share
func TestADeleteIsCheckedAfterTheWritesItsHookAsksFor(t *testing.T) {
	ctx := referencedApp(t, []Interface{NamedNode{}})
	live := func() (n int) {
		if err := Do(ctx, As(ann), func(tx Tx) error { l, err := tx.List("named_node", 200); n = len(l); return err }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	type step struct {
		name string
		plan func(a, b, c string) namedPlan
		want string // "referenced" (check B), "check A", "once" (a record written twice on a chain), "refused" (any other refusal), "" when the delete goes through
	}
	for _, c := range []step{
		{"the hook deletes the namers, two levels", func(a, b, c string) namedPlan { return namedPlan{del: map[string]string{a: b, b: c}} }, ""},
		{"the hook leaves the namer", func(a, b, c string) namedPlan { return namedPlan{} }, "referenced"},
		{"the hook deletes one namer and leaves the one below", func(a, b, c string) namedPlan { return namedPlan{del: map[string]string{a: b}} }, "referenced"},
		{"the hook makes a node naming the deleted one", func(a, b, c string) namedPlan { return namedPlan{del: map[string]string{a: b, b: c}, other: a} }, "check A"}, // not check B
		{"the hook restores the record it deletes", func(a, b, c string) namedPlan {
			return namedPlan{del: map[string]string{a: b, b: c}, restore: a, other: a}
		}, "once"}, // a record once per chain: the only way to a live record that is named is closed
	} {
		ids := make([]string, 3) // ids[1] names ids[0], ids[2] names ids[1]
		if err := Do(ctx, As(ann), func(tx Tx) error {
			for i := range ids {
				body := map[string]any{}
				if i > 0 {
					body["parent_id"] = ids[i-1]
				}
				n, err := tx.Create("named_node", body)
				if err != nil {
					return err
				}
				ids[i], _ = n["id"].(string)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		before := live()
		plan := c.plan(ids[0], ids[1], ids[2])
		named.Store(&plan)
		err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("named_node", ids[0]); return err })
		named.Store(nil)
		got := ""
		if _, ok := errors.AsType[*engine.Referenced](err); ok {
			got = "referenced"
		} else if h, ok := errors.AsType[*engine.HookRefusal](err); ok && h.Msg == "the hook wrote an invalid named_node" {
			// check A's Invalid (unknown_reference) of a queued write, as settle answers it. Matched by its text: HookRefusal carries no cause or
			// code (settle drops the Invalid's faults, and an Invalid at prep gives the same Msg), so the body is kept otherwise valid here.
			got = "check A"
		} else if ok && h.Msg == "the hook wrote a record this write already wrote" {
			got = "once"
		} else if err != nil {
			got = "refused"
		}
		want := before // a refusal leaves every node, the Hook's writes too
		if c.want == "" {
			want = before - 3
		}
		if got != c.want || live() != want {
			t.Errorf("%s: refused with %q, %d live nodes; want %q, %d", c.name, got, live(), c.want, want)
		}
	}
}

// Law: Reference.delete_chain_preserves
// The client's DELETE of A (A names B names C) whose Hook deletes B and leaves C is refused by check B, 409 referenced, and writes nothing.
//
//testhygiene:serial writes named, package state other tests share
func TestARestDeleteIsCheckedAfterTheWritesItsHookAsksFor(t *testing.T) {
	_, ts := postgresApp(t, []Interface{NamedNode{}}, append(allowTables(NamedNode{}), asAnn)...)
	ids := make([]string, 3) // ids[1] names ids[0], ids[2] names ids[1]
	for i := range ids {
		body := `{}`
		if i > 0 {
			body = `{"parent_id":"` + ids[i-1] + `"}`
		}
		c, _, b := hdo(t, "POST", ts.URL+"/named_nodes", body)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		ids[i] = idOf(t, b)
	}
	named.Store(&namedPlan{del: map[string]string{ids[0]: ids[1]}})
	c, _, b := hdo(t, "DELETE", ts.URL+"/named_nodes/"+ids[0], "", "If-Match", `"1"`)
	named.Store(nil)
	if code, _ := problemOf(b); c != 409 || code != "referenced" {
		t.Errorf("a delete whose Hook leaves a namer: %d %s, want 409 referenced", c, b)
	}
	for _, id := range ids {
		if c, h, b := hdo(t, "GET", ts.URL+"/named_nodes/"+id, ""); c != 200 || h.Get("ETag") != `"1"` {
			t.Errorf("node %s after the refusal: %d %s %s, want 200 and its first version", id, c, h.Get("ETag"), b)
		}
	}
}

type PayLine struct{ Schema }

func (PayLine) Fields() []Field {
	return []Field{String("run").MaxLen(20).Filter(), Decimal("net", 18, 2), Decimal("bonus", 8, 2).Optional(), Decimal("hidden", 8, 2).Secret().Optional()}
}

// The resource is closed. A Do's trusted code reads all live matches just
// like List, even for a visitor. No client operation exposes those totals.
func TestReaderTotalsAreRawOverEveryMatch(t *testing.T) {
	t.Parallel()
	var pool *pgxpool.Pool
	a, err := pgNew(t, []Interface{PayLine{}}, func(c *config) { pool = c.pool })
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(t.Context(), `INSERT INTO pay_lines (id,version,created_at,updated_at,run,net,deleted_at)
 SELECT gen_random_uuid(),1,now(),now(),CASE WHEN n=203 THEN 'other' ELSE 'one' END,90071992547409.10,CASE WHEN n=202 THEN now() END FROM generate_series(1,203) n`)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := asUser(a, "ann", "GET", "/pay_lines", ""); status != 403 {
		t.Fatal(status)
	}
	err = Do(a.carry(t.Context()), As(Principal{}), func(tx Tx) error {
		var rd Reader = tx
		f := Eq("run", "one")
		if n, e := rd.Count("pay_line", f); e != nil || n != 201 {
			t.Error(n, e)
		}
		if s, e := rd.Sum("pay_line", "net", f); e != nil || s != "18104470502029229.10" {
			t.Error(s, e)
		}
		if s, e := rd.Sum("pay_line", "net", Eq("run", "none")); e != nil || s != "0.00" {
			t.Error(s, e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bonus", "hidden", "run", "missing"} {
		if err := Do(a.carry(t.Context()), As(Principal{}), func(tx Tx) error { _, _ = tx.Sum("pay_line", name); return nil }); err == nil {
			t.Error(name)
		}
	}
}
