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
	retries    = 20                 // how many times a transaction that PostgreSQL refuses to serialize is asked again
)

var errLeaseEnded = errors.New("the lease ended after the last attempt")

// Handler delivers one message. It returns nil when the effect is done.
type Handler func(ctx context.Context, m model.Message) error

// Runner delivers the messages of Store to Handle. Make one with New; a test may set Now, Lease, Max and Poll before Run.
type Runner struct {
	Store  model.Store
	Handle Handler
	ID     string           // names this runner in claimed_by
	Now    func() time.Time // the clock; the Store never reads one
	Lease  time.Duration
	Max    int
	Poll   time.Duration
}

// New returns a Runner with a fresh id and the defaults.
func New(s model.Store, h Handler) *Runner {
	return &Runner{Store: s, Handle: h, ID: model.NewID(), Now: time.Now, Lease: Lease, Max: MaxAttempts, Poll: poll}
}

// Run delivers until ctx is done, then returns. A message in flight is finished first (its handler and its end are not cut by
// ctx; the lease bounds them), so a caller that must stop at once waits for Run with a deadline of its own.
func (r *Runner) Run(ctx context.Context) {
	var purged time.Time
	for ctx.Err() == nil {
		if now := r.Now(); now.Sub(purged) >= purgeEvery {
			purged = now
			if err := r.do(ctx, func(tx model.Tx) error { _, err := tx.PurgeOutbox(now.Add(-keep)); return err }); err != nil {
				slog.Error("outbox: purge failed", "err", err)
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

// Step claims one due message and delivers it; worked is false when there was none.
func (r *Runner) Step(ctx context.Context) (worked bool, err error) {
	now := r.Now()
	var m model.Message
	if err := r.do(ctx, func(tx model.Tx) (err error) { m, worked, err = tx.Claim(r.ID, now, r.Lease); return err }); err != nil || !worked {
		return false, err
	}
	// The handler runs as the system: no actor of its own (its write-backs through the API are under policy). ctx is the app's, not the request's, and its cancel does not cut
	// a delivery that has begun; the lease does.
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.Lease)
	defer cancel()
	herr := errLeaseEnded // a claim past the last attempt: the runner of the last one died, so the handler is not called again
	if m.Attempts <= r.Max {
		herr = r.deliver(hctx, m)
	}
	end := func(tx model.Tx) (held bool, err error) { return tx.Done(m.ID, r.ID) }
	switch {
	case herr == nil:
	case m.Attempts >= r.Max:
		slog.Error("outbox: the message is dead", "id", m.ID, "attempt", m.Attempts, "err", herr)
		end = func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, r.ID, clip(herr.Error())) }
	default:
		slog.Error("outbox: delivery failed", "id", m.ID, "attempt", m.Attempts, "err", herr)
		due := r.Now().Add(time.Duration(math.Pow(float64(m.Attempts), 4)) * time.Second) // 1 s, 16 s, 81 s, ...
		end = func(tx model.Tx) (bool, error) { return tx.Retry(m.ID, r.ID, due, clip(herr.Error())) }
	}
	var held bool
	if err := r.do(context.WithoutCancel(ctx), func(tx model.Tx) (err error) { held, err = end(tx); return err }); err != nil {
		return true, err
	}
	if !held && herr == nil { // a success is never lost: Done matches nothing only when the message is delivered already (or purged)
		slog.Debug("outbox: the message was delivered already", "id", m.ID, "attempt", m.Attempts)
	} else if !held { // the handler outlived the lease and another runner took the message: it is theirs to end
		slog.Warn("outbox: the lease ended before the delivery did", "id", m.ID, "attempt", m.Attempts)
	}
	return true, nil
}

// deliver calls the handler; a panic is a failure.
func (r *Runner) deliver(ctx context.Context, m model.Message) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the handler panicked: %v", p)
		}
	}()
	return r.Handle(ctx, m)
}

// do runs fn in a write transaction, asked again while PostgreSQL keeps refusing to serialize it.
func (r *Runner) do(ctx context.Context, fn func(tx model.Tx) error) (err error) {
	for range retries {
		if err = r.Store.Do(ctx, fn); !errors.Is(err, model.ErrContention) {
			return err
		}
	}
	return err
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
