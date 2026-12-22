// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// Tests of Store.Requeue and Store.Discard, the two statements of an operator on one outbox row (HANDOFF-lean-w5-g7, "Go test list (P1)").

type admin struct {
	t  *testing.T
	db *pgxpool.Pool
	st *postgres.Store
	rs []model.Resource
}

// outboxResource is core's outbox_message as the store sees it: a ReadOnly resource over the view outbox_messages (the fields of the root's
// outboxMessage, in the order of model.OutboxView).
func outboxResource() model.Resource {
	return model.Resource{Name: "outbox_message", Plural: model.OutboxViewName, ReadOnly: true, Fields: []model.Field{
		{Name: "handler", Type: model.String, MaxLength: 100}, {Name: "resource", Type: model.String, MaxLength: 40}, {Name: "record_id", Type: model.String, MaxLength: 36},
		{Name: "op", Type: model.String, MaxLength: 20}, {Name: "status", Type: model.String, Enum: []string{"pending", "claimed", "delivered", "dead"}},
		{Name: "attempts", Type: model.Int}, {Name: "due_at", Type: model.Time}, {Name: "last_error", Type: model.String, MaxLength: 500, Optional: true},
		{Name: "action", Type: model.String, MaxLength: 100, Optional: true}, {Name: "request_id", Type: model.String, MaxLength: 100, Optional: true},
		{Name: "event_id", Type: model.String, MaxLength: 36},
	}}
}

// newAdmin is a store whose instance is live and runs the handlers "h" and "g" (its heartbeat, as the start of an app writes it), with
// outbox_message among its resources. No instance runs "x".
func newAdmin(t *testing.T) admin {
	t.Helper()
	rs := model.Link(append(Resources(), outboxResource()))
	db := newDB(t, rs)
	a := admin{t, db, newStoreOver(t, db, rs...).(*postgres.Store), rs}
	testdb.Runs(t, a.st, "h", "g")
	return a
}

// instance is another instance (another process) over the same database, live and running handlers: none when handlers is empty.
func (a admin) instance(handlers ...string) *postgres.Store {
	a.t.Helper()
	s := newStoreOver(a.t, a.db, a.rs...).(*postgres.Store)
	if len(handlers) > 0 {
		testdb.Runs(a.t, s, handlers...)
	}
	return s
}

// age sets the last heartbeat of the instance of s to d before the database's now(): past model.InstanceLive, the instance is not live.
func (a admin) age(s *postgres.Store, d time.Duration) {
	a.t.Helper()
	if tag, err := a.db.Exec(a.t.Context(), `UPDATE z0_outbox_instances SET beat_at = now() - make_interval(secs => $2) WHERE id = $1::uuid`, s.InstanceForTest(), d.Seconds()); err != nil || tag.RowsAffected() != 1 {
		a.t.Fatalf("age the instance: %v, %d rows", err, tag.RowsAffected())
	}
}

// longDead is well past the bound B of liveness (law Instances: the tests put their instants far from it).
const longDead = model.InstanceLive + time.Hour

// rows writes one event for the handlers (one row each, the same event id), sets each row to status, and answers the event id and the
// message_id of each row.
func (a admin) rows(status string, handlers ...string) (event string, ids []string) {
	a.t.Helper()
	event = model.NewID()
	var ms []model.Message
	for _, h := range handlers {
		ms = append(ms, model.Message{Handler: h, Event: model.Event{ID: event, Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: base}})
	}
	if err := a.st.ReadCommitted(a.t.Context(), func(tx model.OutboxTx) error { return tx.EnqueueAll(ms) }); err != nil {
		a.t.Fatal(err)
	}
	for _, h := range handlers {
		var id string
		if err := a.db.QueryRow(a.t.Context(), `UPDATE z0_outbox SET status = $3::text, attempts = CASE WHEN $3::text = 'pending' THEN 0 ELSE 3 END,
			last_error = CASE WHEN $3::text = 'dead' THEN 'boom' END, claimed_by = CASE WHEN $3::text = 'claimed' THEN 'r1' END,
			claimed_until = CASE WHEN $3::text = 'claimed' THEN now() + interval '1 hour' END WHERE id = $1::uuid AND handler = $2 RETURNING message_id::text`, event, h, status).Scan(&id); err != nil {
			a.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return event, ids
}

// judged is what the policy would have judged of the row now.
func (a admin) judged(id string) postgres.OutboxJudged {
	a.t.Helper()
	j, due := postgres.OutboxJudged{MessageID: id}, time.Time{}
	if err := a.db.QueryRow(a.t.Context(), `SELECT status, attempts, last_error, due_at, revision FROM z0_outbox WHERE message_id = $1::uuid`, id).Scan(&j.Status, &j.Attempts, &j.LastError, &due, &j.Revision); err != nil {
		a.t.Fatal(err)
	}
	j.Due = model.TimeText(due)
	return j
}

// snap is the whole row as JSON ("" when it is gone), to show that a refusal changed nothing.
func (a admin) snap(id string) string {
	a.t.Helper()
	var s string
	if err := a.db.QueryRow(a.t.Context(), `SELECT to_jsonb(o)::text FROM z0_outbox o WHERE message_id = $1::uuid`, id).Scan(&s); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		a.t.Fatal(err)
	}
	return s
}

func (a admin) total() (n int) {
	a.t.Helper()
	if err := a.db.QueryRow(a.t.Context(), `SELECT count(*) FROM z0_outbox`).Scan(&n); err != nil {
		a.t.Fatal(err)
	}
	return n
}

func (a admin) statusOf(id string) string {
	a.t.Helper()
	if s := a.snap(id); s == "" {
		return "gone"
	}
	var s string
	if err := a.db.QueryRow(a.t.Context(), `SELECT status FROM z0_outbox WHERE message_id = $1::uuid`, id).Scan(&s); err != nil {
		a.t.Fatal(err)
	}
	return s
}

// Requeue: a dead row is pending with no attempt and no holder; a pending, claimed or delivered one is ErrOutboxNotDead and the row is as it was;
// one that is not there is ErrOutboxGone. No outbox row is written.
func TestRequeueChangesADeadRowOnly(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	before := a.total()
	if err := a.st.Requeue(t.Context(), a.judged(dead[0])); err != nil {
		t.Fatalf("requeue of a dead row: %v", err)
	}
	var s string
	var n int
	var by *string
	if err := a.db.QueryRow(t.Context(), `SELECT status, attempts, claimed_by FROM z0_outbox WHERE message_id = $1::uuid`, dead[0]).Scan(&s, &n, &by); err != nil || s != "pending" || n != 0 || by != nil {
		t.Errorf("after a requeue: %q, %d attempts, holder %v, %v; want pending, 0, none", s, n, by, err)
	}
	for _, status := range []string{"pending", "claimed", "delivered"} {
		_, ids := a.rows(status, "h")
		was := a.snap(ids[0])
		if err := a.st.Requeue(t.Context(), a.judged(ids[0])); !errors.Is(err, postgres.ErrOutboxNotDead) {
			t.Errorf("requeue of a %s row: %v, want ErrOutboxNotDead", status, err)
		}
		if a.snap(ids[0]) != was {
			t.Errorf("a refused requeue of a %s row changed it", status)
		}
	}
	if err := a.st.Requeue(t.Context(), postgres.OutboxJudged{MessageID: model.NewID(), Status: "dead", Due: model.TimeText(base)}); !errors.Is(err, postgres.ErrOutboxGone) {
		t.Errorf("requeue of no row: %v, want ErrOutboxGone", err)
	}
	if a.total() != before+3 {
		t.Errorf("%d rows, want %d: a requeue wrote an outbox row", a.total(), before+3)
	}
}

// A transaction that never began (a cancelled context: the BEGIN fails) names no step: failed is -1, so a /batch answers the error as its
// own, never as item 0's (W6-OV).
func TestAFailedBeginNamesNoStep(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if failed, err := a.st.OutboxSteps(ctx, []postgres.OutboxStep{{Judged: a.judged(dead[0])}}, false); failed != -1 || err == nil {
		t.Errorf("the steps on a cancelled context: failed %d, %v; want -1 and the error", failed, err)
	}
	if s := a.statusOf(dead[0]); s != "dead" {
		t.Errorf("the row is %s, want dead", s)
	}
}

// A step that a deadlock ends is run again; when that try cannot begin (the pool hands out no connection), the error is no step's: failed is -1,
// not the index the first try left. A deadlock that outlasts the retry budget is still its step's.
func TestARetryThatCannotBeginNamesNoStep(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // it adds a trigger
	a := newAdmin(t)
	_, dead := a.rows("dead", "h", "g")
	steps := []postgres.OutboxStep{{Judged: a.judged(dead[0])}, {Judged: a.judged(dead[1])}}
	if _, err := a.db.Exec(t.Context(), `CREATE FUNCTION deadlock() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'a deadlock' USING ERRCODE = '40P01'; END$$;
		CREATE TRIGGER deadlock BEFORE UPDATE ON z0_outbox FOR EACH ROW WHEN (OLD.handler = 'g') EXECUTE FUNCTION deadlock()`); err != nil {
		t.Fatal(err)
	}
	if failed, err := a.st.OutboxSteps(postgres.WithBudget(t.Context(), time.Nanosecond), steps, false); failed != 1 || !errors.Is(err, model.ErrContention) {
		t.Errorf("a deadlock of the second step past the budget: failed %d, %v; want 1 and a contention", failed, err)
	}
	none := errors.New("the pool hands out no connection")
	var armed atomic.Bool
	var taken atomic.Int32
	cfg := a.db.Config()
	cfg.PrepareConn = func(context.Context, *pgx.Conn) (bool, error) {
		if armed.Load() && taken.Add(1) > 1 { // the first try has the first
			return true, none
		}
		return true, nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := newStoreOver(t, pool, a.rs...).(*postgres.Store)
	armed.Store(true)
	if failed, err := st.OutboxSteps(t.Context(), steps, false); failed != -1 || !errors.Is(err, none) {
		t.Errorf("a retry that cannot begin: failed %d, %v; want -1 and the pool's error", failed, err)
	}
}

// expire ends the lease of the claimed row id a day ago (its holder is gone), by the database's clock.
func (a admin) expire(id string) {
	a.t.Helper()
	if _, err := a.db.Exec(a.t.Context(), `UPDATE z0_outbox SET claimed_until = now() - interval '1 day' WHERE message_id = $1::uuid`, id); err != nil {
		a.t.Fatal(err)
	}
}

// Discard: a dead row goes; a pending row of a handler no live instance runs goes, and so does a claimed one whose lease ran out, whenever they
// were written (G7's start guard is gone: Instances.start_guard_never_orphan); a row of a live handler that is not dead (an expired claim
// included) and a claimed row of another handler with a live lease stay (ErrOutboxNotDead), with claimed_by, attempts and claimed_until as they
// were (the snapshot is the whole row).
func TestDiscardDeletesADeadRowOrAnOrphanOnly(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	_, orphan := a.rows("pending", "x") // "x" is run by no instance; written after every heartbeat of this one
	_, claimedOrphan := a.rows("claimed", "x")
	_, expired := a.rows("claimed", "x") // its holder is gone: the lease ran out a day ago, and no runner of "x" takes it back (G7 M3)
	a.expire(expired[0])
	var live []string
	for _, status := range []string{"pending", "claimed", "delivered"} {
		_, ids := a.rows(status, "h")
		live = append(live, ids...)
	}
	_, liveExpired := a.rows("claimed", "h") // a handler this instance runs: its own runner takes the expired claim back, a discard does not (M3)
	a.expire(liveExpired[0])
	live = append(live, liveExpired...)
	before := a.total()
	for _, id := range []string{dead[0], orphan[0], expired[0]} {
		if err := a.st.Discard(t.Context(), a.judged(id)); err != nil || a.statusOf(id) != "gone" {
			t.Errorf("discard of a dead row, an orphan or an orphan whose lease ran out: %v, now %s", err, a.statusOf(id))
		}
	}
	for _, id := range append(live, claimedOrphan[0]) {
		was := a.snap(id)
		if err := a.st.Discard(t.Context(), a.judged(id)); !errors.Is(err, postgres.ErrOutboxNotDead) || a.snap(id) != was {
			t.Errorf("discard of %s: %v, want ErrOutboxNotDead and the row kept", was, err)
		}
	}
	if a.total() != before-3 {
		t.Errorf("%d rows, want %d: a discard wrote an outbox row", a.total(), before-3)
	}
	if err := a.st.Discard(t.Context(), a.judged(live[0])); err == nil {
		t.Errorf("a second try on a live row passed")
	}
	if err := a.st.Discard(t.Context(), postgres.OutboxJudged{MessageID: dead[0], Status: "dead", Due: model.TimeText(base)}); !errors.Is(err, postgres.ErrOutboxGone) {
		t.Errorf("discard of a row already gone: %v, want ErrOutboxGone", err)
	}
}

// G7 M3 (Outbox.requeue_only_dead): a requeue takes dead rows only, an expired orphan claim included: a retried orphan would be pending with no
// instance to run it, and a live handler's runner takes back its own expired claims.
func TestARequeueNeverTakesAnExpiredOrphan(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, orphan := a.rows("claimed", "x") // a handler no instance runs
	a.expire(orphan[0])
	_, pending := a.rows("pending", "x")
	for _, id := range append(orphan, pending...) {
		was := a.snap(id)
		if err := a.st.Requeue(t.Context(), a.judged(id)); !errors.Is(err, postgres.ErrOutboxNotDead) || a.snap(id) != was {
			t.Errorf("requeue of %s: %v, want ErrOutboxNotDead and the row kept", was, err)
		}
	}
}

// G7 M3 and W6-OR (Runner.orphan_discard_two_orders, Instances.taken_once; run with -count=20 and -race): a Discard of an expired claim of "x"
// racing a runner of a live instance that runs "x" and claims it, while that instance leaves (so the discard may find no live instance). Whatever
// the order, the row is gone and the claim took nothing of it (the discard is nil), or the claim holds it under a lease that is live and the
// discard is a 409 (stale: the claim counted an attempt; or not dead), or neither touched it (the discard saw the instance live, the claim came
// after the leave): a discard never deletes a row a claim holds.
func TestADiscardRacingAClaimOfAnExpiredOrphan(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	const n = 8
	events, ids := make([]string, n), make([]string, n)
	js := make([]postgres.OutboxJudged, n)
	runners := make([]*postgres.Store, n) // one instance for each row: its leave races its own claim
	for i := range ids {
		e, id := a.rows("claimed", "x")
		a.expire(id[0])
		events[i], ids[i], js[i], runners[i] = e, id[0], a.judged(id[0]), a.instance("x")
	}
	var wg sync.WaitGroup
	derrs := make([]error, n)
	var mu sync.Mutex
	took := map[string]bool{} // the events a claim took
	for i := range ids {
		wg.Add(3)
		go func() {
			defer wg.Done()
			derrs[i] = a.st.Discard(t.Context(), js[i])
		}()
		go func() {
			defer wg.Done()
			err := runners[i].ReadCommitted(t.Context(), func(tx model.OutboxTx) error {
				m, ok, err := testdb.Claim(tx, "r-claim", "x", time.Now(), time.Minute)
				if ok {
					mu.Lock()
					took[m.ID] = true
					mu.Unlock()
				}
				return err
			})
			if err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := runners[i].Leave(t.Context()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for i := range ids {
		var held bool
		if err := a.db.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM z0_outbox WHERE message_id = $1::uuid AND status = 'claimed' AND claimed_by = 'r-claim' AND claimed_until > now())`, ids[i]).Scan(&held); err != nil {
			t.Fatal(err)
		}
		switch gone := a.statusOf(ids[i]) == "gone"; {
		case gone && derrs[i] == nil && !took[events[i]]:
		case held && took[events[i]] && (errors.Is(derrs[i], postgres.ErrOutboxStale) || errors.Is(derrs[i], postgres.ErrOutboxNotDead)):
		case !gone && !held && !took[events[i]] && errors.Is(derrs[i], postgres.ErrOutboxNotDead):
		default:
			t.Errorf("row %d: gone %v, held by the claim %v, claimed %v, discard %v: want gone with no claim and a nil discard, held by the claim and a 409, or neither", i, gone, held, took[events[i]], derrs[i])
		}
	}
}

// G7 M3: the guard of an orphan whose lease ran out compares claimed_until with the database's now(), strictly (Runner.orphan_discard_clock_ahead_loses
// is the control for another clock): no Go time enters the statement, a lease that ended a moment ago is over, one that ends in the future is not. Equality
// of the two instants cannot be made through the store, so the strict < is pinned in the text of the statement.
func TestTheOrphanGuardIsTheDatabaseClockAndStrict(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, past := a.rows("claimed", "x")
	_, future := a.rows("claimed", "x")
	ids := []string{past[0], future[0]}
	if _, err := a.db.Exec(t.Context(), `UPDATE z0_outbox SET claimed_until = clock_timestamp() WHERE message_id = $1::uuid`, ids[0]); err != nil { // a moment ago, by the next statement
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `UPDATE z0_outbox SET claimed_until = clock_timestamp() + interval '1 minute' WHERE message_id = $1::uuid`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Discard(t.Context(), a.judged(ids[1])); !errors.Is(err, postgres.ErrOutboxNotDead) || a.statusOf(ids[1]) != "claimed" {
		t.Errorf("discard of an orphan whose lease ends in a minute: %v, now %s, want ErrOutboxNotDead and the claim kept", err, a.statusOf(ids[1]))
	}
	if err := a.st.Discard(t.Context(), a.judged(ids[0])); err != nil || a.statusOf(ids[0]) != "gone" {
		t.Errorf("discard of an orphan whose lease ended a moment ago: %v, now %s", err, a.statusOf(ids[0]))
	}
	src, err := os.ReadFile("outbox_admin.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "claimed_until < now()") || strings.Contains(string(src), "claimed_until <= now()") {
		t.Errorf("the guard of Discard is not `claimed_until < now()`: the database's clock, strictly")
	}
}

// Two handlers on one event, both dead: a requeue or a discard of one row leaves the other as it was (the statement names its row by message_id).
func TestTwoHandlersOnOneEventAreTwoRows(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, ids := a.rows("dead", "h", "g")
	if ids[0] == ids[1] {
		t.Fatalf("the two rows of one event have one message_id %s", ids[0])
	}
	other := a.snap(ids[1])
	if err := a.st.Requeue(t.Context(), a.judged(ids[0])); err != nil || a.snap(ids[1]) != other || a.statusOf(ids[0]) != "pending" {
		t.Errorf("requeue of one row: %v; the other changed: %v", err, a.snap(ids[1]) != other)
	}
	if err := a.st.Discard(t.Context(), a.judged(ids[1])); err != nil || a.statusOf(ids[1]) != "gone" || a.statusOf(ids[0]) != "pending" {
		t.Errorf("discard of one row: %v; the first row is %s", err, a.statusOf(ids[0]))
	}
}

// A value that changed after the policy judged the row (attempts, last_error, due_at, status) is ErrOutboxStale for both statements, and the
// row is unchanged; a value that is equal is what the policy saw.
func TestAChangedRowIsStale(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	for _, set := range []string{`attempts = 4`, `last_error = 'other'`, `last_error = NULL`, `due_at = due_at + interval '1 minute'`, `status = 'delivered'`} {
		_, ids := a.rows("dead", "h")
		j := a.judged(ids[0])
		if _, err := a.db.Exec(t.Context(), `UPDATE z0_outbox SET `+set+` WHERE message_id = $1::uuid`, ids[0]); err != nil {
			t.Fatal(err)
		}
		was := a.snap(ids[0])
		if err := a.st.Requeue(t.Context(), j); !errors.Is(err, postgres.ErrOutboxStale) {
			t.Errorf("requeue after %s: %v, want ErrOutboxStale", set, err)
		}
		if err := a.st.Discard(t.Context(), j); !errors.Is(err, postgres.ErrOutboxStale) {
			t.Errorf("discard after %s: %v, want ErrOutboxStale", set, err)
		}
		if a.snap(ids[0]) != was {
			t.Errorf("a stale refusal after %s changed the row", set)
		}
	}
}

// A late Done racing a requeue (run with -count=20): the row ends delivered, whichever statement won, and the requeue is nil, stale or not dead;
// the row never ends claimed or dead. A success is never lost.
func TestALateDoneRacingARequeueDelivers(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	const n = 8
	events := make([]string, n)
	ids := make([]string, n)
	for i := range events {
		e, id := a.rows("dead", "h")
		events[i], ids[i] = e, id[0]
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range events {
		j := a.judged(ids[i])
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs[i] = a.st.Requeue(t.Context(), j)
		}()
		go func() {
			defer wg.Done()
			if err := a.st.ReadCommitted(t.Context(), func(tx model.OutboxTx) error { _, err := tx.Done(events[i], "h", "r-late"); return err }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for i := range ids {
		if err := errs[i]; err != nil && !errors.Is(err, postgres.ErrOutboxStale) && !errors.Is(err, postgres.ErrOutboxNotDead) {
			t.Errorf("requeue %d: %v", i, err)
		}
		if s := a.statusOf(ids[i]); s != "delivered" {
			t.Errorf("row %d ended %s, want delivered", i, s)
		}
	}
}

// A retried row is claimed again from attempt 0 (the claim counts one), a retry of a row that is not dead leaves its attempts as they are, a
// purge keeps a dead row and forgets a delivered one, a discarded row is never claimed, and message_id is never reused.
func TestARetriedRowIsClaimedFromZeroAndAPurgeKeepsTheDead(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	event, dead := a.rows("dead", "h")
	if err := a.st.Requeue(t.Context(), a.judged(dead[0])); err != nil {
		t.Fatal(err)
	}
	var m model.Message
	var ok bool
	if err := a.st.ReadCommitted(t.Context(), func(tx model.OutboxTx) (err error) {
		m, ok, err = testdb.Claim(tx, "r1", "h", time.Now().Add(time.Hour), time.Minute)
		return err
	}); err != nil || !ok || m.ID != event || m.Attempts != 1 {
		t.Fatalf("claim after a requeue: %+v %v %v, want the row at attempt 1", m, ok, err)
	}
	_, other := a.rows("pending", "h")
	if err := a.st.Requeue(t.Context(), a.judged(other[0])); !errors.Is(err, postgres.ErrOutboxNotDead) {
		t.Fatalf("requeue of a pending row: %v", err)
	}
	_, delivered := a.rows("delivered", "h")
	_, dead2 := a.rows("dead", "h")
	var purged int
	if err := a.st.ReadCommitted(t.Context(), func(tx model.OutboxTx) (err error) {
		purged, err = tx.PurgeOutbox(time.Now().Add(time.Hour))
		return err
	}); err != nil || purged < 1 {
		t.Fatalf("purge: %d rows, %v", purged, err)
	}
	if a.statusOf(delivered[0]) != "gone" || a.statusOf(dead2[0]) != "dead" {
		t.Errorf("after a purge: delivered row %s, dead row %s; want gone and dead", a.statusOf(delivered[0]), a.statusOf(dead2[0]))
	}
	if err := a.st.Discard(t.Context(), a.judged(dead2[0])); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Requeue(t.Context(), postgres.OutboxJudged{MessageID: dead2[0], Status: "dead", Due: model.TimeText(base)}); !errors.Is(err, postgres.ErrOutboxGone) {
		t.Errorf("requeue of a discarded row: %v, want ErrOutboxGone", err)
	}
	if _, fresh := a.rows("dead", "h"); fresh[0] == dead2[0] || fresh[0] == dead[0] {
		t.Errorf("message_id %s was used before", fresh[0])
	}
}

// The statements of an operator, and the claim, the end and the purge of a runner, run at READ COMMITTED: a trigger notes the isolation level of
// every change of z0_outbox that the store makes.
func TestTheOutboxStatementsRunAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	_, dead2 := a.rows("dead", "h")
	a.rows("pending", "h")
	old := a.instance("h") // an entry the prune deletes
	a.age(old, model.InstanceKeep+time.Hour)
	if _, err := a.db.Exec(t.Context(), `CREATE TABLE iso_log (op text, iso text);
		CREATE FUNCTION iso_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO iso_log VALUES (TG_TABLE_NAME || ' ' || TG_OP, current_setting('transaction_isolation')); RETURN NULL; END $$;
		CREATE TRIGGER iso_note AFTER INSERT OR UPDATE OR DELETE ON z0_outbox FOR EACH ROW EXECUTE FUNCTION iso_note();
		CREATE TRIGGER iso_note AFTER INSERT OR UPDATE OR DELETE ON z0_outbox_instances FOR EACH ROW EXECUTE FUNCTION iso_note()`); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := a.st.Requeue(ctx, a.judged(dead[0])); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Discard(ctx, a.judged(dead2[0])); err != nil {
		t.Fatal(err)
	}
	if err := a.st.ReadCommitted(ctx, func(tx model.OutboxTx) error {
		if _, _, err := testdb.Claim(tx, "r1", "h", time.Now().Add(time.Hour), time.Minute); err != nil {
			return err
		}
		if _, err := tx.PruneInstances(); err != nil {
			return err
		}
		_, err := tx.Done(model.NewID(), "h", "r1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Beat(ctx, []string{"h", "g"}); err != nil { // the upsert of the heartbeat
		t.Fatal(err)
	}
	fresh := a.instance("h") // its first heartbeat, an insert
	if err := fresh.Leave(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := a.db.Query(ctx, `SELECT op, iso FROM iso_log`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var op, iso string
		if err := rows.Scan(&op, &iso); err != nil {
			t.Fatal(err)
		}
		if iso != "read committed" {
			t.Errorf("a %s ran at %s, want read committed", op, iso)
		}
		n++
	}
	if n < 7 { // the requeue, the discard and the claim; the prune, the beat (an update), the first beat (an insert) and the leave
		t.Errorf("%d changes noted, want at least 7", n)
	}
}

// No SERIALIZABLE transaction reads z0_outbox (Calvin 2026-12-04): while a SERIALIZABLE transaction of the app stays open, the runner's statements,
// the two statements of an operator and every read of the view outbox_messages that a write makes leave no predicate lock on the table, which a
// SERIALIZABLE read of it does (the control: without it a missing lock would prove nothing). A Get and a List of the resource in a write are
// refused by the store (ErrOutboxRead): a z0.Do, a Hook's Reader and a step of a flow read through those two, so the root's tests of each end
// in this refusal; a View still reads it. A rule's aggregate or list that names the resource is refused when the table is made (the model's test).
func TestNoSerializableTransactionReadsTheOutbox(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	_, dead2 := a.rows("dead", "h")
	a.rows("pending", "h")
	app, err := a.db.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Rollback(t.Context()) }()
	if _, err := app.Exec(t.Context(), `SELECT txid_current()`); err != nil { // a snapshot, and a read-write transaction, so the locks of the others stay
		t.Fatal(err)
	}
	// locks counts the SIRead locks on z0_outbox and z0_outbox_instances (and their indexes) of the transactions this test runs from here on:
	// those of a transaction that held no SIRead lock of this database before. The database is one of pgtest's pool, lent to other tests before,
	// and its reset (a TRUNCATE) keeps the tables' oids; a committed SERIALIZABLE transaction keeps its SIRead locks while any SERIALIZABLE
	// transaction of the server that overlaps it is open (another test's, on another database). So the locks of an earlier test's transactions
	// and of this test's setup can still be there, and counting them made the fence red on a loaded gate (nightly 2026-12-18: 38 locks). A lock
	// moved into PostgreSQL's summary of old committed transactions (virtualtransaction -1/0, when its table of them is full) has lost its holder
	// and is not counted: a blind spot, since it may be a lock of the runner's own transaction if that one is summarized before locks() runs (it
	// takes the server's whole table of finished SERIALIZABLE transactions, some 3,000 at the gate's max_connections, inside about a second).
	const siRead = `FROM pg_locks l WHERE l.mode = 'SIReadLock' AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	var before []string
	if err := a.db.QueryRow(t.Context(), `SELECT coalesce(array_agg(DISTINCT l.virtualtransaction), '{}') `+siRead).Scan(&before); err != nil {
		t.Fatal(err)
	}
	locks := func() (n int) {
		if err := a.db.QueryRow(t.Context(), `SELECT count(*) `+siRead+` AND l.relation IN (SELECT oid FROM pg_class WHERE relname LIKE 'z0_outbox%')
			AND l.virtualtransaction <> ALL($1::text[]) AND l.virtualtransaction <> '-1/0'`, before).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ctx := t.Context()
	if err := a.st.ReadCommitted(ctx, func(tx model.OutboxTx) error {
		if _, _, err := testdb.Claim(tx, "r1", "h", time.Now().Add(time.Hour), time.Minute); err != nil {
			return err
		}
		if _, _, err := tx.Message(model.NewID(), "h"); err != nil {
			return err
		}
		_, err := tx.PurgeOutbox(base)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Requeue(ctx, a.judged(dead[0])); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Discard(ctx, a.judged(dead2[0])); err != nil {
		t.Fatal(err)
	}
	// the registry of the instances (z0_outbox_instances, which the pattern of locks matches): a heartbeat, a prune, a leave
	if err := a.st.Beat(ctx, []string{"h"}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.ReadCommitted(ctx, func(tx model.OutboxTx) error { _, err := tx.PruneInstances(); return err }); err != nil {
		t.Fatal(err)
	}
	if err := a.instance("h").Leave(ctx); err != nil {
		t.Fatal(err)
	}
	if n := locks(); n != 0 {
		t.Fatalf("%d predicate locks on z0_outbox or z0_outbox_instances after the runner's, the operator's and the registry's statements: one of them ran SERIALIZABLE", n)
	}
	for name, read := range map[string]func(tx model.Tx) error{
		"a get": func(tx model.Tx) error { _, _, err := tx.Get("outbox_message", dead[0]); return err },
		"a get for share": func(tx model.Tx) error {
			_, _, err := tx.(interface {
				GetForShare(string, string) (model.Record, bool, error)
			}).GetForShare("outbox_message", dead[0])
			return err
		},
		"a list": func(tx model.Tx) error { _, err := tx.List("outbox_message", newest()); return err },
	} {
		if err := a.st.Do(ctx, read); !errors.Is(err, postgres.ErrOutboxRead) {
			t.Errorf("%s of outbox_message in a write: %v, want ErrOutboxRead", name, err)
		}
		if n := locks(); n != 0 {
			t.Fatalf("%d predicate locks on z0_outbox after %s in a write", n, name)
		}
	}
	var seen int
	if err := a.st.View(ctx, func(tx model.Tx) error { // a View (REPEATABLE READ, READ ONLY) takes no predicate lock and reads it
		if _, ok, err := tx.Get("outbox_message", dead[0]); err != nil || !ok {
			return errors.Join(err, errors.New("the get found no row"))
		}
		recs, err := tx.List("outbox_message", newest())
		seen = len(recs)
		return err
	}); err != nil || seen < 2 {
		t.Fatalf("a View reads outbox_message: %d rows, %v", seen, err)
	}
	if n := locks(); n != 0 {
		t.Fatalf("%d predicate locks on z0_outbox after a View read", n)
	}
	if err := a.st.Do(ctx, func(tx model.Tx) error { // the control: a read of the app's own
		if _, _, err := tx.Message(model.NewID(), "h"); err != nil {
			return err
		}
		return tx.EnqueueAll([]model.Message{{Handler: "h", Event: model.Event{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: base}}})
	}); err != nil {
		t.Fatal(err)
	}
	if locks() == 0 {
		t.Errorf("a SERIALIZABLE read of z0_outbox left no predicate lock: the test cannot see one")
	}
	var registry int // the control for the registry: a SERIALIZABLE read of it leaves a lock the pattern sees
	if err := a.st.RunForTest(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM z0_outbox_instances`).Scan(&registry); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE l.mode = 'SIReadLock' AND c.relname = 'z0_outbox_instances' AND l.pid = pg_backend_pid()`).Scan(&registry)
	}); err != nil || registry == 0 {
		t.Errorf("a SERIALIZABLE read of z0_outbox_instances left %d predicate locks (%v): the test cannot see one", registry, err)
	}
}

// OverridePaths: every UPDATE of an outbox row raises its revision by one, whatever statement makes it (a claim, a lease
// extended by hand, a Wait, a Bury, a requeue, a Done), and none sets it: an UPDATE that writes the column itself still gets the revision before it
// plus one. The view's version is the revision, so the version of a row never repeats (a requeue resets attempts, which the old version was made of).
func TestEveryUpdateOfAnOutboxRowRaisesItsRevision(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	event, ids := a.rows("pending", "h")
	id := ids[0]
	rev := func() (r, v int64) {
		t.Helper()
		if err := a.db.QueryRow(t.Context(), `SELECT o.revision, m.version FROM z0_outbox o JOIN outbox_messages m ON m.id = o.message_id WHERE o.message_id = $1::uuid`, id).Scan(&r, &v); err != nil {
			t.Fatal(err)
		}
		return r, v
	}
	outbox := func(fn func(tx model.OutboxTx) error) {
		t.Helper()
		if err := a.st.ReadCommitted(t.Context(), fn); err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Hour)
	steps := []struct {
		name string
		do   func()
	}{
		{"a claim", func() {
			outbox(func(tx model.OutboxTx) error {
				_, _, err := testdb.Claim(tx, "r1", "h", later, time.Minute)
				return err
			})
		}},
		{"a lease extended", func() {
			if _, err := a.db.Exec(t.Context(), `UPDATE z0_outbox SET claimed_until = claimed_until + interval '1 minute' WHERE message_id = $1::uuid`, id); err != nil {
				t.Fatal(err)
			}
		}},
		{"a Wait", func() {
			outbox(func(tx model.OutboxTx) error { _, err := tx.Wait(event, "h", "r1", base); return err })
		}},
		{"a second claim", func() {
			outbox(func(tx model.OutboxTx) error {
				_, _, err := testdb.Claim(tx, "r1", "h", later, time.Minute)
				return err
			})
		}},
		{"a Bury", func() {
			outbox(func(tx model.OutboxTx) error { _, err := tx.Bury(event, "h", "r1", "boom"); return err })
		}},
		{"a requeue", func() {
			if err := a.st.Requeue(t.Context(), a.judged(id)); err != nil {
				t.Fatal(err)
			}
		}},
		{"a Done", func() { outbox(func(tx model.OutboxTx) error { _, err := tx.Done(event, "h", "r1"); return err }) }},
		{"an UPDATE that sets the revision", func() {
			if _, err := a.db.Exec(t.Context(), `UPDATE z0_outbox SET revision = 1 WHERE message_id = $1::uuid`, id); err != nil {
				t.Fatal(err)
			}
		}},
	}
	prev, v := rev()
	if prev != 2 || v != prev { // rows wrote it at 1, then set its status
		t.Fatalf("the row is at revision %d (version %d), want 2 and the same version", prev, v)
	}
	for _, s := range steps {
		s.do()
		if r, v := rev(); r != prev+1 || v != r {
			t.Errorf("after %s the revision is %d (version %d), want %d", s.name, r, v, prev+1)
		}
		prev, _ = rev()
	}
}
