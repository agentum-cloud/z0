// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"
)

// The statuses of an outbox message. A message is written pending, a runner claims it for a lease, and it ends
// delivered, or dead after Max claims; a failed one goes back to pending with a later due time.
const (
	MsgPending   = "pending"
	MsgClaimed   = "claimed"
	MsgDelivered = "delivered"
	MsgDead      = "dead"
)

// OutboxTable is the table of the outbox. It exists only in an app that registered a handler: Realm, DDL, Drift and
// the PostgreSQL Store take it as an extra table.
var OutboxTable = Table{
	Name: "z0_outbox",
	Columns: []Column{
		{"id", "uuid", false}, {"resource", "text", false}, {"record_id", "uuid", false}, {"op", "text", false},
		{"version", "bigint", false}, {"actor", "text", true}, {"created_at", "timestamptz", false},
		{"status", "text", false}, {"attempts", "integer", false}, {"due_at", "timestamptz", false},
		{"claimed_by", "text", true}, {"claimed_until", "timestamptz", true}, {"last_error", "text", true},
	},
	PrimaryKey: []string{"id"},
	Indexes: []Index{{Name: "z0_outbox_due_idx", Columns: []string{"due_at"},
		Where: "(status = ANY (ARRAY['pending'::text, 'claimed'::text]))"}}, // the rows still to deliver: the table's tail
}

// Message is one row of the outbox: what a write did, never the record's data. The first block is written by the
// engine; a Store fills the second.
type Message struct {
	ID       string    // a UUID v4, the Event.ID the handler deduplicates by
	Resource string    // the resource name
	RecordID string    // the id of the record the write touched
	Op       string    // create, replace, patch, delete or restore
	Version  int64     // the record's version after the write
	Actor    string    // who wrote ("" when no actor)
	At       time.Time // when the write committed (created_at)

	Status       string // one of the Msg* constants
	Attempts     int    // claims made so far
	Due          time.Time
	ClaimedBy    string // the runner that holds it
	ClaimedUntil time.Time
	LastError    string
}

// OutboxTx is the part of a Tx that keeps the outbox. Every time is a parameter, never the database's clock, so a test
// controls it.
type OutboxTx interface {
	// Enqueue writes m (its ID set by the caller) as pending with no attempt, due at m.At, in this transaction.
	Enqueue(m Message) error
	// Claim takes the one message that is pending and due, or claimed with a lease that ended, and has made fewer than
	// max attempts, earliest due first. It sets claimed, the runner, the lease end now+lease and one more attempt. A
	// claimed message with a finished lease that has made max attempts becomes dead instead. Two runners never get the
	// same message from two overlapping transactions.
	Claim(runner string, now time.Time, lease time.Duration, max int) (m Message, ok bool, err error)
	// Done marks the claimed message delivered; held is false when the runner no longer holds it.
	Done(id, runner string) (held bool, err error)
	// Retry puts the claimed message back to pending, due at due, with the error of the failed delivery.
	Retry(id, runner string, due time.Time, lastErr string) (held bool, err error)
	// Bury marks the claimed message dead: it is never claimed again.
	Bury(id, runner, lastErr string) (held bool, err error)
	// Message returns the message with id, whatever its status.
	Message(id string) (m Message, ok bool, err error)
	// PurgeOutbox forgets the delivered messages written before the given time and says how many.
	PurgeOutbox(before time.Time) (int, error)
}

type outboxKey struct{}

// WithOutbox says that the writes made under ctx enqueue a message each: a handler is registered. Without it the engine
// touches no outbox, so an app that has none has no table and pays nothing.
func WithOutbox(ctx context.Context) context.Context {
	return context.WithValue(ctx, outboxKey{}, true)
}

// OutboxOn reports whether ctx was given WithOutbox.
func OutboxOn(ctx context.Context) bool { on, _ := ctx.Value(outboxKey{}).(bool); return on }
