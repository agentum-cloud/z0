// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(seed, append([]Option{WithPool(pool), quick}, opts...)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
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
			log.pid.Store(tx.SQL().Conn().PgConn().PID())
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
