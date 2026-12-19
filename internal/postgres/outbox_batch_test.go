// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// Tests of the outbox dispatcher (W6-OB: one claim loop per handler, a batch claim of the free slots, a goroutine per claimed row with a claim id
// of its own), numbered as the Go-musts of the Lean phase (hub tools/briefs/VERDICT-lean-w6-ob.md, worded as its review corrects them).

// pend writes n pending rows of handler h, due at base plus i milliseconds, and answers their event ids in due order.
func (a admin) pend(h string, n int) []string {
	a.t.Helper()
	ms := make([]model.Message, n)
	ids := make([]string, n)
	for i := range ms {
		ids[i] = model.NewID()
		ms[i] = model.Message{Handler: h, Event: model.Event{ID: ids[i], Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: base.Add(time.Duration(i) * time.Millisecond)}}
	}
	if err := a.st.ReadCommitted(a.t.Context(), func(tx model.OutboxTx) error { return tx.EnqueueAll(ms) }); err != nil {
		a.t.Fatal(err)
	}
	return ids
}

// batch is one claim of handler h at now by the instance of s, under the claim ids ids, in a transaction of its own.
func (a admin) batch(s *postgres.Store, ids []string, h string, now time.Time) (ms []model.Message) {
	a.t.Helper()
	if err := s.ReadCommitted(a.t.Context(), func(tx model.OutboxTx) (err error) { ms, err = tx.Claim(ids, h, now, lease); return err }); err != nil {
		a.t.Fatal(err)
	}
	return ms
}

// row is the row (event, h) as JSON, to show that a refused end changed nothing.
func (a admin) row(event, h string) string {
	a.t.Helper()
	var s string
	if err := a.db.QueryRow(a.t.Context(), `SELECT to_jsonb(o)::text FROM z0_outbox o WHERE id = $1::uuid AND handler = $2`, event, h).Scan(&s); err != nil {
		a.t.Fatal(err)
	}
	return s
}

// count is the number of rows of the outbox that cond (a WHERE clause) holds of.
func (a admin) count(cond string, args ...any) (n int) {
	a.t.Helper()
	if err := a.db.QueryRow(a.t.Context(), `SELECT count(*) FROM z0_outbox WHERE `+cond, args...).Scan(&n); err != nil {
		a.t.Fatal(err)
	}
	return n
}

// claimIDs are n claim ids, prefix1 to prefixN.
func claimIDs(prefix string, n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprint(prefix, i+1)
	}
	return ids
}

// Must 1 and 2, and the review's L4: a batch of k rows is one statement that takes each row once, the earliest due first, raises each one's
// attempts by exactly one, gives each its own claim id of those given (never one twice) and the lease end now + lease, and returns no more
// rows than ids. The rows under a live lease are not taken again; once the leases end they are, one more attempt each.
func TestABatchClaimTakesEachRowOnceUnderItsOwnID(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	events := a.pend("h", 5)
	now := time.Now().Add(time.Hour)
	check := func(got []model.Message, want []string, ids []string, attempts int, at time.Time) {
		t.Helper()
		var gotIDs, by []string
		for _, m := range got {
			gotIDs, by = append(gotIDs, m.ID), append(by, m.ClaimedBy)
			if m.Status != model.MsgClaimed || m.Attempts != attempts || m.ClaimedUntil.Sub(at.Add(lease)).Abs() > time.Microsecond || !slices.Contains(ids, m.ClaimedBy) {
				t.Errorf("a claimed row %+v: want claimed at attempt %d until %v, by one of %v", m, attempts, at.Add(lease), ids)
			}
		}
		slices.Sort(gotIDs)
		want = slices.Sorted(slices.Values(want))
		if !slices.Equal(gotIDs, want) || len(slices.Compact(slices.Sorted(slices.Values(by)))) != len(got) {
			t.Errorf("the batch took %v under %v, want %v each under its own id", gotIDs, by, want)
		}
	}
	check(a.batch(a.st, claimIDs("a", 3), "h", now), events[:3], claimIDs("a", 3), 1, now)
	if n := a.count(`handler = 'h' AND attempts = 0 AND status = 'pending'`); n != 2 {
		t.Errorf("%d rows left pending at no attempt, want 2", n)
	}
	check(a.batch(a.st, claimIDs("b", 4), "h", now), events[3:], claimIDs("b", 4), 1, now) // two due for four ids: two
	if got := a.batch(a.st, claimIDs("c", 2), "h", now); len(got) != 0 {
		t.Errorf("a batch took %d rows under a live lease", len(got))
	}
	check(a.batch(a.st, claimIDs("d", 10), "h", now.Add(lease)), events, claimIDs("d", 10), 2, now.Add(lease))
	if n := a.count(`handler = 'h' AND attempts = 2`); n != 5 {
		t.Errorf("%d rows at two attempts in the table, want 5: a row's attempts rise by one a claim", n)
	}
	if got := a.batch(a.st, nil, "h", now.Add(time.Hour)); len(got) != 0 { // no id, no row: never a claim of no limit
		t.Errorf("a claim with no id took %d rows", len(got))
	}
}

// Must 1 (Runner.lease_exclusive_per_handler; the review's L3): two batch claims whose transactions overlap take disjoint rows. The first holds
// its 30 rows uncommitted; the second skips them and takes the other 20 of 50.
func TestTwoBatchClaimsAtOnceTakeDisjointRows(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.pend("h", 50)
	now := time.Now().Add(time.Hour)
	claim := func(prefix string) (pgx.Tx, []model.Message) {
		tx, err := a.db.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		ms, err := a.st.ClaimForTest(t.Context(), tx, claimIDs(prefix, 30), "h", now, lease)
		if err != nil {
			t.Fatal(err)
		}
		return tx, ms
	}
	tx1, first := claim("a")
	tx2, second := claim("b")
	for _, tx := range []pgx.Tx{tx1, tx2} {
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for _, m := range slices.Concat(first, second) {
		if seen[m.ID] {
			t.Errorf("row %s taken by both claims", m.ID)
		}
		seen[m.ID] = true
	}
	if len(first) != 30 || len(second) != 20 || a.count(`handler = 'h' AND status = 'claimed' AND attempts = 1`) != 50 {
		t.Errorf("the claims took %d and %d rows, %d claimed at one attempt: want 30, 20 and 50", len(first), len(second), a.count(`handler = 'h' AND status = 'claimed' AND attempts = 1`))
	}
}

// Must 2, 3 and 4 (Runner.own_id_stale_end_noop, Outbox.late_success_delivers; controls Runner.reused_id_stale_end_acts,
// Outbox.shared_runner_stale_fail): claim A's lease ends and claim B takes the row. A's Retry, Wait and Bury each change nothing (held false; the
// row claimed by B, its attempts and due time as they were); an end under B's own id acts (the control); A's late Done delivers.
func TestAStaleEndOfALostClaimChangesNothing(t *testing.T) {
	t.Parallel()
	ends := map[string]func(tx model.OutboxTx, id, by string) (bool, error){
		"retry": func(tx model.OutboxTx, id, by string) (bool, error) {
			return tx.Retry(id, "h", by, base.Add(time.Hour), "x")
		},
		"wait": func(tx model.OutboxTx, id, by string) (bool, error) { return tx.Wait(id, "h", by, base.Add(time.Hour)) },
		"bury": func(tx model.OutboxTx, id, by string) (bool, error) { return tx.Bury(id, "h", by, "x") },
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAdmin(t)
			event := a.pend("h", 1)[0]
			now := time.Now().Add(time.Hour)
			first := a.batch(a.st, []string{model.NewID()}, "h", now)
			second := a.batch(a.st, []string{model.NewID()}, "h", now.Add(lease)) // A's lease ended
			if len(first) != 1 || len(second) != 1 || second[0].Attempts != 2 {
				t.Fatalf("the claims: %+v then %+v", first, second)
			}
			was := a.row(event, "h")
			do := func(by string) (held bool) {
				if err := a.st.ReadCommitted(t.Context(), func(tx model.OutboxTx) (err error) { held, err = end(tx, event, by); return err }); err != nil {
					t.Fatal(err)
				}
				return held
			}
			if do(first[0].ClaimedBy) || a.row(event, "h") != was {
				t.Fatalf("A's stale %s held the row or changed it:\n%s\n%s", name, was, a.row(event, "h"))
			}
			if !do(second[0].ClaimedBy) {
				t.Errorf("B's own %s did not hold the row", name)
			}
			var held bool
			if err := a.st.ReadCommitted(t.Context(), func(tx model.OutboxTx) (err error) { held, err = tx.Done(event, "h", first[0].ClaimedBy); return err }); err != nil || !held {
				t.Fatalf("A's late Done: %v %v", held, err)
			}
			if n := a.count(`id = $1::uuid AND status = 'delivered'`, event); n != 1 {
				t.Errorf("A's late success did not deliver the row")
			}
		})
	}
}

// Must 2 through the runner: every claim of a runner is under a fresh UUID v4 of its own, never a slot's or the runner's, so two claims of one
// row never share one. Two steps of a runner with three slots take three rows each (the leases of the first ended), six ids in all.
func TestARunnersClaimsHaveFreshIDs(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.pend("h", 3)
	c := &clock{t: time.Now().Add(time.Hour)}
	var mu sync.Mutex
	var by []string
	r := outbox.New(a.st, "h", func(_ context.Context, m model.Message) error {
		mu.Lock()
		by = append(by, m.ClaimedBy)
		mu.Unlock()
		return &outbox.WaitError{At: base} // back to pending, due a poll later
	})
	r.Runners, r.Now = 3, c.Now
	for range 2 {
		if worked, err := r.Step(t.Context()); !worked || err != nil {
			t.Fatalf("step: %v %v", worked, err)
		}
		c.Add(r.Poll)
	}
	for _, id := range by {
		if u, ok := model.UUIDBytes(id); !ok || u[6]>>4 != 4 {
			t.Errorf("claim id %q is no UUID v4", id)
		}
	}
	if len(by) != 6 || len(slices.Compact(slices.Sorted(slices.Values(by)))) != 6 {
		t.Errorf("the claim ids of two steps of three rows: %v, want six distinct", by)
	}
}

// Must 5 (Outbox.stuck_iff_final): a row of a batch past the last attempt is buried with no call, each on its own. With Max 1, rows x and y were
// claimed once by a runner that died (attempt 1 = Max) and z is new: one step of a runner with three slots, after the lease, takes the three,
// buries x and y with the lease's text and calls the handler once, for z, which is delivered.
func TestABatchBuriesEachRowPastTheLastAttemptWithNoCall(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	xy := a.pend("h", 2)
	now := time.Now().Add(time.Hour)
	if got := a.batch(a.st, claimIDs("dead", 2), "h", now); len(got) != 2 {
		t.Fatalf("the first claim took %d rows", len(got))
	}
	z := a.pend("h", 1)[0]
	var calls []string
	r := outbox.New(a.st, "h", func(_ context.Context, m model.Message) error { calls = append(calls, m.ID); return nil })
	r.Max, r.Runners, r.Now = 1, 3, func() time.Time { return now.Add(lease) }
	if worked, err := r.Step(t.Context()); !worked || err != nil {
		t.Fatalf("step: %v %v", worked, err)
	}
	if !slices.Equal(calls, []string{z}) {
		t.Errorf("the handler was called for %v, want z alone", calls)
	}
	for _, id := range xy {
		if n := a.count(`id = $1::uuid AND status = 'dead' AND attempts = 2 AND last_error = 'the lease ended after the last attempt'`, id); n != 1 {
			t.Errorf("row %s is not dead at attempt 2 with the lease's text: %s", id, a.row(id, "h"))
		}
	}
	if n := a.count(`id = $1::uuid AND status = 'delivered' AND attempts = 1`, z); n != 1 {
		t.Errorf("z is not delivered at attempt 1: %s", a.row(z, "h"))
	}
}

// Must 6 and the review's L4: the loop claims as many rows as slots are free and no more, so every claimed row has its delivery running and
// none waits for a slot. Four slots, ten rows, the handler held: four rows claimed and four calls, and no more for several polls; one call
// released frees one slot, its row is delivered and one more row is claimed.
func TestARunnerClaimsOnlyIntoItsFreeSlots(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.pend("h", 10)
	in, release := make(chan string, 10), make(chan struct{})
	r := outbox.New(a.st, "h", func(_ context.Context, m model.Message) error { in <- m.ID; <-release; return nil })
	r.Runners, r.Poll = 4, 5*time.Millisecond
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	defer close(release)
	calls := func(n int) {
		t.Helper()
		for range n {
			select {
			case <-in:
			case <-time.After(pgtest.Patience):
				t.Fatal("fewer calls than slots")
			}
		}
	}
	calls(4)
	time.Sleep(50 * time.Millisecond) // ten polls
	if claimed, extra := a.count(`handler = 'h' AND status = 'claimed'`), len(in); claimed != 4 || extra != 0 {
		t.Fatalf("with four slots taken: %d rows claimed, %d more calls; want 4 and none", claimed, extra)
	}
	release <- struct{}{}
	calls(1)
	if claimed, delivered := a.count(`handler = 'h' AND status = 'claimed'`), a.count(`handler = 'h' AND status = 'delivered'`); claimed != 4 || delivered != 1 {
		t.Errorf("after one call ended: %d claimed, %d delivered; want 4 and 1", claimed, delivered)
	}
}

// claims counts the claim transactions of a Store (every ReadCommitted of a runner that does not purge is a claim or an end).
type claims struct {
	model.Store
	n atomic.Int32
}

func (c *claims) ReadCommitted(ctx context.Context, fn func(model.OutboxTx) error) error {
	c.n.Add(1)
	return c.Store.ReadCommitted(ctx, fn)
}

// Must 6, idle: a runner with nothing due claims once a poll, whatever its slots (sixteen runners each made a claim a poll).
func TestAnIdleRunnerClaimsOnceAPollWhateverItsSlots(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	s := &claims{Store: a.st}
	r := outbox.New(s, "h", func(context.Context, model.Message) error { return nil })
	r.Runners, r.Poll = 64, 20*time.Millisecond
	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	r.Run(ctx)
	if n := s.n.Load(); n < 2 || n > 12 {
		t.Errorf("%d claims in 200 ms with a poll of 20 ms and 64 slots, want about 10", n)
	}
}

// Must 7 (Runner.orphan_discard_keeps_live_lease): each delivery's deadline is the claimed_until its batch wrote, less the time its runner's
// clock says passed since the claim, for every row of a batch, the last one started included: the clock reads 10 s later after the claim, so
// each of five deadlines is 50 s away, never past claimed_until.
func TestEveryDeadlineOfABatchIsTheLeaseItsClaimWrote(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.pend("h", 5)
	t0 := time.Now()
	var reads, calls atomic.Int32
	r := outbox.New(a.st, "h", func(ctx context.Context, m model.Message) error {
		calls.Add(1)
		d, ok := ctx.Deadline()
		if left := time.Until(d); !ok || d.After(m.ClaimedUntil) || left > 50*time.Second || left < 49*time.Second {
			t.Errorf("a delivery's deadline is %v (set %v, %s away), claimed_until %v: want 50 s away and no later", d, ok, left, m.ClaimedUntil)
		}
		return nil
	})
	r.Runners = 5
	r.Now = func() time.Time {
		if reads.Add(1) == 1 {
			return t0
		}
		return t0.Add(10 * time.Second)
	}
	if worked, err := r.Step(t.Context()); !worked || err != nil || calls.Load() != 5 {
		t.Fatalf("step: %v %v, %d calls", worked, err, calls.Load())
	}
}

// Must 8 (practice D2; Runner.retry_at_never_buries) and 11: twenty rows that fail together come due attempts⁴ s after the runner's clock, 10 %
// more or less, always after it, and not all at one instant. A wait's due time is its At exactly, with its attempt given back; the waited row is
// in no batch before it is due, and is claimed at its time with the same attempt number.
func TestARetryIsJitteredAndAWaitIsExact(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.pend("h", 20)
	c := &clock{t: time.Now().Add(time.Hour).Truncate(time.Microsecond)} // PostgreSQL keeps microseconds: the wait's At below is stored exactly
	r := outbox.New(a.st, "h", func(context.Context, model.Message) error { return errors.New("down") })
	r.Runners, r.Now = 20, c.Now
	if worked, err := r.Step(t.Context()); !worked || err != nil {
		t.Fatalf("step: %v %v", worked, err)
	}
	rows, err := a.db.Query(t.Context(), `SELECT due_at FROM z0_outbox WHERE handler = 'h' AND status = 'pending' AND attempts = 1`)
	if err != nil {
		t.Fatal(err)
	}
	dues, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dues {
		if !jittered(d.Sub(c.Now()), time.Second) {
			t.Errorf("a failure due %s after the clock, want 1 s, 10 %% more or less", d.Sub(c.Now()))
		}
	}
	if len(dues) != 20 || len(slices.CompactFunc(slices.SortedFunc(slices.Values(dues), time.Time.Compare), time.Time.Equal)) < 2 {
		t.Errorf("%d failed rows, due at %v: want twenty, not at one instant", len(dues), dues)
	}
	event := a.pend("g", 1)[0]
	at := c.Now().Add(time.Hour + 123456*time.Microsecond)
	var seen []int
	w := outbox.New(a.st, "g", func(_ context.Context, m model.Message) error {
		seen = append(seen, m.Attempt)
		if len(seen) == 1 {
			return &outbox.WaitError{At: at}
		}
		return nil
	})
	w.Now = c.Now
	if worked, err := w.Step(t.Context()); !worked || err != nil {
		t.Fatalf("step of g: %v %v", worked, err)
	}
	var due time.Time
	var attempts int
	if err := a.db.QueryRow(t.Context(), `SELECT due_at, attempts FROM z0_outbox WHERE id = $1::uuid AND handler = 'g'`, event).Scan(&due, &attempts); err != nil || !due.Equal(at) || attempts != 0 {
		t.Fatalf("after a wait: due %v at attempt %d (%v), want %v at 0", due, attempts, err, at)
	}
	c.Add(at.Sub(c.Now()) - time.Millisecond)
	if worked, err := w.Step(t.Context()); worked || err != nil {
		t.Errorf("the waited row was claimed a millisecond before its time: %v %v", worked, err)
	}
	c.Add(time.Millisecond)
	if worked, err := w.Step(t.Context()); !worked || err != nil || !slices.Equal(seen, []int{1, 1}) {
		t.Errorf("the waited row at its time: %v %v, attempts seen %v, want [1 1]", worked, err, seen)
	}
}

// Must 9 (Instances.unfenced_claim_never_orphan): the batch statement carries the fence: with its instance's beat B and a second old a batch
// claims nothing; after a beat that names the handler it claims.
func TestABatchClaimIsFencedByItsOwnLiveInstance(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.pend("h", 3)
	a.age(a.st, model.InstanceLive+time.Second)
	now := time.Now().Add(time.Hour)
	if got := a.batch(a.st, claimIDs("r", 3), "h", now); len(got) != 0 || a.count(`attempts > 0`) != 0 {
		t.Fatalf("a batch of an instance that is not live took %d rows", len(got))
	}
	if err := a.st.Beat(t.Context(), []string{"h"}); err != nil {
		t.Fatal(err)
	}
	if got := a.batch(a.st, claimIDs("r", 3), "h", now); len(got) != 3 {
		t.Errorf("a batch after a beat took %d rows, want 3", len(got))
	}
}

// rollsBackClaim runs the first ReadCommitted for real, then keeps its transaction from committing: fn's work is followed by an error (a COMMIT
// that failed), or, with cancel set, the runner's context is cancelled before the COMMIT is sent (Close during a claim).
type rollsBackClaim struct {
	model.Store
	armed  atomic.Bool
	cancel context.CancelFunc
}

var errNoCommit = errors.New("the claim's transaction did not commit")

func (f *rollsBackClaim) ReadCommitted(ctx context.Context, fn func(model.OutboxTx) error) error {
	if !f.armed.CompareAndSwap(true, false) {
		return f.Store.ReadCommitted(ctx, fn)
	}
	return f.Store.ReadCommitted(ctx, func(tx model.OutboxTx) error {
		if err := fn(tx); err != nil {
			return err
		}
		if f.cancel != nil {
			f.cancel()
			return nil
		}
		return errNoCommit
	})
}

// The review's M1 (Runner.lease_exclusive_per_handler): a claim whose transaction did not commit starts no delivery, since the database does not
// hold its rows claimed. The runner's first claim takes three rows and does not commit: on a COMMIT that failed, the rows are claimed again a
// poll later and each call sees its row claimed under the call's own id, three calls in all; on Close before the COMMIT, no call, and the rows
// are pending at no attempt.
func TestAClaimThatDidNotCommitStartsNoDelivery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"commit-error", "close-before-commit"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			a := newAdmin(t)
			a.pend("h", 3)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			f := &rollsBackClaim{Store: a.st}
			if mode == "close-before-commit" {
				f.cancel = stop
			}
			f.armed.Store(true)
			var mu sync.Mutex
			var seen []string
			r := outbox.New(f, "h", func(_ context.Context, m model.Message) error {
				var status string
				var by *string
				if err := a.db.QueryRow(context.Background(), `SELECT status, claimed_by FROM z0_outbox WHERE id = $1::uuid AND handler = 'h'`, m.ID).Scan(&status, &by); err != nil {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				if status != "claimed" || by == nil || *by != m.ClaimedBy {
					t.Errorf("a call on row %s, which the database holds %s by %v, not under the call's claim %s", m.ID, status, by, m.ClaimedBy)
				}
				seen = append(seen, m.ID)
				return nil
			})
			r.Runners, r.Poll = 4, 5*time.Millisecond
			done := make(chan struct{})
			go func() { r.Run(ctx); close(done) }()
			if mode == "commit-error" {
				for start := time.Now(); a.count(`handler = 'h' AND status = 'delivered'`) < 3; time.Sleep(5 * time.Millisecond) {
					if time.Since(start) > pgtest.Patience {
						t.Fatalf("%d of 3 rows delivered", a.count(`handler = 'h' AND status = 'delivered'`))
					}
				}
				stop()
			}
			select {
			case <-done:
			case <-time.After(pgtest.Patience):
				t.Fatal("Run did not return")
			}
			mu.Lock()
			defer mu.Unlock()
			want := map[string]int{"commit-error": 3, "close-before-commit": 0}[mode]
			if len(seen) != want {
				t.Errorf("%d calls, want %d: %v", len(seen), want, seen)
			}
			if mode == "close-before-commit" && a.count(`handler = 'h' AND status = 'pending' AND attempts = 0`) != 3 {
				t.Errorf("the rows of the claim that did not commit are not pending at no attempt")
			}
		})
	}
}

// The load of round table 104: a thousand rows of a handler with 256 slots whose Func waits a second drain in four rounds, about 4 s, and
// the deliveries hold no connection while their Funcs wait: with every slot taken, the pool (testdb.MaxConns connections) has none acquired.
func TestAThousandSlowDeliveriesDrainInRoundsOfTheSlots(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.pend("h", 1000)
	const slots = 256
	var inflight, most, acquired atomic.Int32
	acquired.Store(-1)
	var full sync.Once
	filled := make(chan struct{}) // closed once the snapshot is taken: the test polls the pool only after it, so it never counts its own query
	r := outbox.New(a.st, "h", func(context.Context, model.Message) error {
		n := inflight.Add(1)
		defer inflight.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		if n == slots {
			full.Do(func() { acquired.Store(a.db.Stat().AcquiredConns()); close(filled) }) // the first round: no end has run yet
		}
		time.Sleep(time.Second) //testhygiene:ok the delivery's own work: a Func that waits a second on the network
		return nil
	})
	r.Runners, r.Poll = slots, 10*time.Millisecond
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	start := time.Now()
	go func() { r.Run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	select {
	case <-filled:
	case <-time.After(pgtest.Patience):
		t.Fatalf("the slots were never all taken: at most %d in flight", most.Load())
	}
	for a.count(`handler = 'h' AND status = 'delivered'`) < 1000 {
		if time.Since(start) > 4*pgtest.Patience {
			t.Fatalf("%d of 1000 delivered after %s", a.count(`handler = 'h' AND status = 'delivered'`), time.Since(start))
		}
		time.Sleep(20 * time.Millisecond)
	}
	took := time.Since(start)
	t.Logf("1000 rows of a 1 s Func with %d slots drained in %s; at most %d in flight; %d connections acquired with every slot taken (pool of %d)",
		slots, took.Round(time.Millisecond), most.Load(), acquired.Load(), a.db.Stat().MaxConns())
	// the bound is far under what a delivery holding a connection would take (a round per pool's worth of rows: 1000 / testdb.MaxConns s)
	bound := 4*time.Second + 3*time.Second*raceScale
	if took < 4*time.Second || took >= bound || most.Load() != slots || acquired.Load() != 0 {
		t.Errorf("drained in %s (want about 4 s, under %s), at most %d in flight (want %d), %d connections acquired while the Funcs wait (want 0)",
			took, bound, most.Load(), slots, acquired.Load())
	}
}
