// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package outbox delivers the messages that the writes of an app left in its outbox (see model.OutboxTx): a Runner claims one
// message under a lease, hands it to the handler, and ends it delivered, pending again with a later due time, or dead. Delivery
// is at least once: a claim is exclusive only until its lease ends, so the handler must be idempotent by the id of the message.
// The Runner works over a model.Store alone and reads its clock through a field, so a test controls the time.
package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// ponytail: these are constants, not options. A lease or a maximum an app must change becomes a field of its options.
const (
	// Lease is how long a runner holds a message, and the longest the handler may take: after it another runner may claim it.
	Lease = time.Minute
	// MaxAttempts is how many times a message is handed to the handler before it is dead.
	MaxAttempts = 10
	poll        = time.Second // how long an idle runner waits before it looks again
	// ponytail: a poll, not LISTEN/NOTIFY; an app that needs a message delivered in under a second adds it.
	// ponytail: one runner delivers one message at a time, two transactions each: roughly 250-500 messages/s against thousands of
	// writes/s, so a sustained burst grows the backlog. Several runners (each its own id) multiply it; batch claims if that is short.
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

// Runner delivers the rows of one handler of Store to Handle. Make one with New; a test may set Now, Lease, Max and Poll before Run.
type Runner struct {
	Store   model.Store
	Handler string // the name of the handler: the runner claims only its rows
	Handle  Handler
	Purge   bool             // this runner also forgets the delivered rows; one runner of the app does
	ID      string           // names this runner in claimed_by
	Now     func() time.Time // the clock; the Store never reads one
	Lease   time.Duration
	Max     int
	Poll    time.Duration
}

// New returns a Runner of the handler named name, with a fresh id and the defaults.
func New(s model.Store, name string, h Handler) *Runner {
	return &Runner{Store: s, Handler: name, Handle: h, ID: model.NewID(), Now: time.Now, Lease: Lease, Max: MaxAttempts, Poll: poll}
}

// Run delivers until ctx is done, then returns. A message in flight is finished first (its handler and its end are not cut by
// ctx; the lease bounds them), so a caller that must stop at once waits for Run with a deadline of its own.
func (r *Runner) Run(ctx context.Context) {
	var purged time.Time
	for ctx.Err() == nil {
		if now := r.Now(); r.Purge && now.Sub(purged) >= purgeEvery {
			purged = now
			for n := model.PurgeBatch; n == model.PurgeBatch && ctx.Err() == nil; { // a batch for each transaction
				err := r.Store.ReadCommitted(ctx, func(tx model.OutboxTx) (err error) { n, err = tx.PurgeOutbox(now.Add(-keep)); return err })
				if err != nil {
					slog.Error("outbox: purge failed", "err", err)
					break
				}
			}
			// the entries of the instances that stopped beating long ago (a crash: a graceful stop deletes its own); one statement
			// Law: Instances.purge_keeps_live
			if err := r.Store.ReadCommitted(ctx, func(tx model.OutboxTx) error { _, err := tx.PruneInstances(); return err }); err != nil && ctx.Err() == nil {
				slog.Error("outbox: the prune of the instances failed", "err", err)
			}
		}
		worked, err := r.Step(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("outbox: step failed", "err", err)
		}
		if !worked {
			select {
			case <-ctx.Done():
			case <-time.After(r.Poll):
			}
		}
	}
}

// Step claims one due message and delivers it; worked is false when there was none. Every transaction here is one call of
// Store.ReadCommitted (READ COMMITTED, one row at a time: no SERIALIZABLE transaction reads the outbox), which already asks again after a deadlock: a runner adds no loop of its own (a failed Done costs one more delivery after the lease).
// Law: Runner.lease_exclusive_per_handler
func (r *Runner) Step(ctx context.Context) (worked bool, err error) {
	now := r.Now()
	var m model.Message
	if err := r.Store.ReadCommitted(ctx, func(tx model.OutboxTx) (err error) {
		m, worked, err = tx.Claim(r.ID, r.Handler, now, r.Lease)
		return err
	}); err != nil || !worked {
		return false, err
	}
	// The handler runs as the system: no actor of its own (its write-backs through the API are under policy). ctx is the app's, not the request's, and its cancel does not cut
	// a delivery that has begun; the lease does.
	// The handler's deadline is the end of the lease the claim wrote (now+Lease on this runner's clock), not Lease from here: the claim took
	// time, and a handler that outlived claimed_until could have its row discarded as an orphan whose lease ran out (Runner.orphan_discard_keeps_live_lease).
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.Lease-r.Now().Sub(now))
	defer cancel()
	herr := errLeaseEnded // a claim past the last attempt: the runner of the last one died, so the handler is not called again
	if m.Attempts <= r.Max {
		m.Attempt = m.Attempts // a wait gives its attempt back, so the next delivery has the same number
		herr = r.deliver(hctx, m)
	}
	end := func(tx model.OutboxTx) (held bool, err error) { return tx.Done(m.ID, r.Handler, r.ID) }
	var wait *WaitError
	switch {
	case herr == nil:
	case errors.As(herr, &wait): // never dead by waiting, and nothing at error: the handler counts its own waits
		due := wait.At
		if now := r.Now(); !due.After(now) { // a time not in the future is one poll away, never a loop on one row
			due = now.Add(r.Poll)
		}
		slog.Debug("outbox: the handler asked to wait", "id", m.ID, "attempt", m.Attempts, "due", due)
		end = func(tx model.OutboxTx) (bool, error) { return tx.Wait(m.ID, r.Handler, r.ID, due) }
	case m.Attempts >= r.Max:
		slog.Error("outbox: the message is dead", "id", m.ID, "attempt", m.Attempts, "err", herr)
		end = func(tx model.OutboxTx) (bool, error) { return tx.Bury(m.ID, r.Handler, r.ID, clip(herr.Error())) }
	default:
		slog.Error("outbox: delivery failed", "id", m.ID, "attempt", m.Attempts, "err", herr)
		due := r.Now().Add(time.Duration(math.Pow(float64(m.Attempts), 4)) * time.Second) // 1 s, 16 s, 81 s, ...
		end = func(tx model.OutboxTx) (bool, error) { return tx.Retry(m.ID, r.Handler, r.ID, due, clip(herr.Error())) }
	}
	var held bool
	if err := r.Store.ReadCommitted(context.WithoutCancel(ctx), func(tx model.OutboxTx) (err error) { held, err = end(tx); return err }); err != nil {
		return true, err
	}
	if !held && herr == nil { // a success is never lost: Done matches nothing only when the message is delivered already (or purged)
		slog.Debug("outbox: the message was delivered already", "id", m.ID, "attempt", m.Attempts)
	} else if !held { // the handler outlived the lease and another runner took the message: it is theirs to end
		slog.Warn("outbox: the lease ended before the delivery did", "id", m.ID, "attempt", m.Attempts, "err", herr)
	}
	return true, nil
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
