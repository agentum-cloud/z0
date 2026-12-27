// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package outbox delivers the messages that the writes of an app left in its outbox (see model.OutboxTx): a Runner claims the due messages of
// its handler under a lease, up to its free slots in one statement, hands each to the handler in a goroutine of its own, and ends it delivered,
// pending again with a later due time, or dead. Delivery is at least once: a claim is exclusive only until its lease ends, so the handler must be
// idempotent by the id of the message. The Runner works over a model.Store alone and reads its clock through a field, so a test controls the time.
package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// ponytail: these are constants, not options. A lease or a maximum an app must change becomes a field of its options.
const (
	// Lease is how long a claim holds a message, and the longest the handler may take: after it another claim may take it.
	Lease = time.Minute
	// MaxAttempts is how many times a message is handed to the handler before it is dead.
	MaxAttempts = 10
	poll        = time.Second // how long an idle runner waits before it claims again
	// ponytail: a poll, not LISTEN/NOTIFY (PgBouncer's transaction mode has none); an app that needs a message delivered in under a second adds it.
	purgeEvery = time.Hour
	keep       = 7 * 24 * time.Hour // how long a delivered message stays
	maxError   = 500                // the longest last_error kept
)

var errLeaseEnded = errors.New("the lease ended after the last attempt")

// WaitError is what a handler returns (z0.RetryAt) to be called again at or after At without spending an attempt.
type WaitError struct{ At time.Time }

func (e *WaitError) Error() string {
	return "the handler asked to be called again at " + e.At.UTC().Format(time.RFC3339)
}

// Handler delivers one message. It returns nil when the effect is done.
type Handler func(ctx context.Context, m model.Message) error

// Runner delivers the rows of one handler of Store to Handle: one claim loop, and a goroutine for each claimed row, at most Runners at once. Make
// one with New; a test may set Runners, Now, Lease, Max and Poll before Run.
type Runner struct {
	Store   model.Store
	Handler string // the name of the handler: the runner claims only its rows
	Handle  Handler
	Purge   bool             // this runner also forgets the delivered rows; one runner of the app does
	Runners int              // how many deliveries run at once, the slots a claim fills: 0 means 1
	Now     func() time.Time // the clock; the Store never reads one
	Lease   time.Duration
	Max     int
	Poll    time.Duration
}

// New returns a Runner of the handler named name, with one slot and the defaults.
func New(s model.Store, name string, h Handler) *Runner {
	return &Runner{Store: s, Handler: name, Handle: h, Runners: 1, Now: time.Now, Lease: Lease, Max: MaxAttempts, Poll: poll}
}

// Run delivers until ctx is done, then returns once every delivery it started has ended (its handler and its end are not cut by ctx; the lease
// bounds them), so a caller that must stop at once waits for Run with a deadline of its own. The loop claims as many rows as slots are free, in
// one statement, starts a goroutine for each, and claims again: at once while every slot it offered was taken, when a slot frees while none
// is free, and after Poll when fewer rows than free slots were due. An idle runner makes one claim a poll, whatever its slots. A claimed row
// never waits for a slot.
func (r *Runner) Run(ctx context.Context) {
	slots := make(chan struct{}, max(r.Runners, 1)) // a token for each delivery in flight: only this loop puts one in
	freed := make(chan struct{}, 1)                 // a delivery ended
	var wg sync.WaitGroup
	defer wg.Wait() // every delivery and its end before Run returns: the app's Close leaves the registry after it (Instances must 4)
	var purged time.Time
	for ctx.Err() == nil {
		if now := r.Now(); r.Purge && now.Sub(purged) >= purgeEvery {
			purged = now
			r.purge(ctx, now)
		}
		free := cap(slots) - len(slots)
		if free == 0 {
			select {
			case <-ctx.Done():
			case <-freed:
			}
			continue
		}
		ms, err := r.claim(ctx, free)
		if err != nil && ctx.Err() == nil { // a deadlock the claim's budget could not outlast is contention, asked again at the next turn
			slog.Log(ctx, model.FailLevel(err), "outbox: claim failed", "err", err)
		}
		for _, m := range ms {
			slots <- struct{}{} // never blocks: the claim took at most free rows
			wg.Go(func() {
				defer func() {
					<-slots
					select {
					case freed <- struct{}{}:
					default:
					}
				}()
				if err := r.run(ctx, m); err != nil && ctx.Err() == nil {
					slog.Log(ctx, model.FailLevel(err), "outbox: the end of a delivery failed", "id", m.ID, "err", err)
				}
			})
		}
		if len(ms) < free { // nothing more is due now
			select {
			case <-ctx.Done():
			case <-time.After(r.Poll):
			}
		}
	}
}

// purge forgets the delivered rows older than keep, a batch a transaction, and the registry entries of the instances that stopped beating
// long ago (a crash: a graceful stop deletes its own).
// READ COMMITTED is safe against deleting a row still to deliver or a live instance (a write on a stale read): delivered is a final status (every
// end matches a claimed row or one not delivered, an operator requeues only a dead one), and a registry entry older than InstanceKeep is live for
// no instant from now on; no SERIALIZABLE transaction reads either table (fence: TestNoSerializableTransactionReadsTheOutbox).
func (r *Runner) purge(ctx context.Context, now time.Time) {
	for n := model.PurgeBatch; n == model.PurgeBatch && ctx.Err() == nil; {
		err := r.Store.ReadCommitted(ctx, func(tx model.OutboxTx) (err error) { n, err = tx.PurgeOutbox(now.Add(-keep)); return err })
		if err != nil {
			if ctx.Err() == nil { // else the app closes: what is left is the next start's
				slog.Error("outbox: purge failed", "err", err)
			}
			break
		}
	}
	// Law: Instances.purge_keeps_live
	if err := r.Store.ReadCommitted(ctx, func(tx model.OutboxTx) error { _, err := tx.PruneInstances(); return err }); err != nil && ctx.Err() == nil {
		slog.Error("outbox: the prune of the instances failed", "err", err)
	}
}

// Step claims the due rows, up to Runners of them in one statement, delivers each in a goroutine of its own and returns once every one has
// ended; worked is false when none was due. err joins the claim's error and the errors of the ends.
func (r *Runner) Step(ctx context.Context) (worked bool, err error) {
	ms, err := r.claim(ctx, max(r.Runners, 1))
	if err != nil || len(ms) == 0 {
		return false, err
	}
	errs := make([]error, len(ms))
	var wg sync.WaitGroup
	for i, m := range ms {
		wg.Go(func() { errs[i] = r.run(ctx, m) })
	}
	wg.Wait()
	return true, errors.Join(errs...)
}

// claim takes up to n due rows in one statement, at READ COMMITTED (one call of Store.ReadCommitted, which asks again after a deadlock: no
// SERIALIZABLE transaction reads the outbox), each under a claim id of its own, a fresh UUID v4: never a slot's or a runner's number, which a
// later claim of the same row could carry, so that a stale end of a lost claim matches nothing. A claim whose transaction did not commit (Close
// before its COMMIT, a COMMIT that failed or whose outcome is unknown) holds no row: it answers none, so no delivery starts outside a lease, and
// a row whose claim did commit after all waits for its lease.
// READ COMMITTED is safe against two claims taking one row (a lost update): the statement locks its rows once, FOR UPDATE SKIP LOCKED in a
// MATERIALIZED CTE, and updates by key only the rows it holds, so a re-check after a concurrent change never brings in another row; each row
// gets its own claim id, and the instance's fence is in the same statement (fence: TestTwoBatchClaimsAtOnceTakeDisjointRows).
// Law: Outbox.batch_is_fold
func (r *Runner) claim(ctx context.Context, n int) ([]model.Message, error) {
	// Law: Runner.own_id_stale_end_noop
	ids := make([]string, n)
	for i := range ids {
		ids[i] = model.NewID()
	}
	now := r.Now()
	var ms []model.Message
	if err := r.Store.ReadCommitted(ctx, func(tx model.OutboxTx) (err error) { ms, err = tx.Claim(ids, r.Handler, now, r.Lease); return err }); err != nil {
		return nil, err // fn set ms before the COMMIT failed: those rows are not this claim's
	}
	return ms, nil
}

// run delivers one claimed row m and ends it in a transaction of its own; the error is the end's. A failed Done costs one more delivery after
// the lease.
// READ COMMITTED is safe against a stale end undoing a newer claim (a lost update): each end is one UPDATE whose WHERE PostgreSQL re-checks on
// the row's latest version, Retry, Wait and Bury only while the row is claimed under this claim's own id, Done only while it is not delivered
// (fence: TestAStaleEndOfALostClaimChangesNothing).
// Law: Runner.lease_exclusive_per_handler
func (r *Runner) run(ctx context.Context, m model.Message) error {
	// The handler runs as the system: no actor of its own (its write-backs through the API are under policy). ctx is the app's, not the request's,
	// and its cancel does not cut a delivery that has begun; the lease does. The deadline is the claimed_until the claim wrote, on this runner's
	// clock (the real clock is read first, so the deadline is never later), not Lease from here: a row of a batch may start after its claim, and a
	// handler that outlived claimed_until could have its row discarded as an orphan whose lease ran out (Runner.orphan_discard_keeps_live_lease).
	start := time.Now()
	hctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), start.Add(m.ClaimedUntil.Sub(r.Now())))
	defer cancel()
	herr := errLeaseEnded // a claim past the last attempt: the runner of the last one died, so the handler is not called again
	if m.Attempts <= r.Max {
		m.Attempt = m.Attempts // a wait gives its attempt back, so the next delivery has the same number
		herr = r.deliver(hctx, m)
	}
	// Done delivers from any claim; Retry, Wait and Bury match the row's own claim id (Outbox.late_success_delivers, Runner.own_id_stale_end_noop).
	end := func(tx model.OutboxTx) (held bool, err error) { return tx.Done(m.ID, r.Handler, m.ClaimedBy) }
	var wait *WaitError
	switch {
	case herr == nil:
	case errors.As(herr, &wait): // never dead by waiting, and nothing at error: the handler counts its own waits
		due := wait.At                       // exactly: a wait gets no jitter (Runner.retry_at_never_buries)
		if now := r.Now(); !due.After(now) { // a time not in the future is one poll away, never a loop on one row
			due = now.Add(r.Poll)
		}
		slog.Debug("outbox: the handler asked to wait", "id", m.ID, "attempt", m.Attempts, "due", due)
		end = func(tx model.OutboxTx) (bool, error) { return tx.Wait(m.ID, r.Handler, m.ClaimedBy, due) }
	case m.Attempts >= r.Max:
		slog.Error("outbox: the message is dead", "id", m.ID, "attempt", m.Attempts, "err", herr)
		end = func(tx model.OutboxTx) (bool, error) {
			return tx.Bury(m.ID, r.Handler, m.ClaimedBy, clip(herr.Error()))
		}
	default: // a contended handler's write is run again with the message: Debug, the store said Warn when its budget was spent
		slog.Log(hctx, model.FailLevel(herr), "outbox: delivery failed", "id", m.ID, "attempt", m.Attempts, "err", herr)
		due := r.Now().Add(backoff(m.Attempts))
		end = func(tx model.OutboxTx) (bool, error) {
			return tx.Fail(m.ID, r.Handler, m.ClaimedBy, due, clip(herr.Error()))
		}
	}
	var held bool
	if err := r.Store.ReadCommitted(context.WithoutCancel(ctx), func(tx model.OutboxTx) (err error) { held, err = end(tx); return err }); err != nil {
		return err
	}
	if !held && herr == nil { // a success is never lost: Done matches nothing only when the message is delivered already (or purged)
		slog.Debug("outbox: the message was delivered already", "id", m.ID, "attempt", m.Attempts)
	} else if !held { // the handler outlived the lease and another claim took the message: it is theirs to end
		slog.Warn("outbox: the lease ended before the delivery did", "id", m.ID, "attempt", m.Attempts, "err", herr)
	}
	return nil
}

// backoff is how long a message waits after its failed attempt: attempts⁴ seconds (1 s, 16 s, 81 s, ...), 10 % more or less at random, so the
// rows that failed together (every row of a provider that was down) do not come due together. It is at least 0.9 s: the due time is after now.
func backoff(attempts int) time.Duration {
	jitter := 0.9 + 0.2*rand.Float64() // #nosec G404 -- retry jitter, not a secret
	return time.Duration(math.Pow(float64(attempts), 4) * jitter * float64(time.Second))
}

// deliver calls the handler; a panic is a failure.
func (r *Runner) deliver(ctx context.Context, m model.Message) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the handler panicked (%T)", p) // the type, never the value, which may hold the app's data: the error is logged and stored in last_error
		}
	}()
	return r.Handle(ctx, m)
}

// clip makes the text of an error fit last_error: PostgreSQL refuses invalid UTF-8 and NUL in text, and a message that
// cannot be ended waits a whole lease.
func clip(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
	if utf8.RuneCountInString(s) > maxError {
		return string([]rune(s)[:maxError])
	}
	return s
}
