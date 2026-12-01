// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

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
		{"action", "text", true}, {"request_id", "text", true},
	},
	PrimaryKey: []string{"id"},
	Indexes: []Index{{Name: "z0_outbox_due_idx", Columns: []string{"due_at", "id"},
		Where: "(status = ANY (ARRAY['pending'::text, 'claimed'::text]))"}}, // the rows still to deliver: the table's tail
}

// Event is what a write did: ids and metadata, never the record's data. It is the first block of a Message, and the public
// z0.Event is an alias of it, so a new member is written here once. Build one with keyed literals only and never compare
// two: the struct is not comparable on purpose, so a slice or a map member later is no breaking change.
type Event struct {
	_         [0]func()
	ID        string    // a UUID v4, stable across redeliveries: the handler deduplicates by it
	Resource  string    // the resource name
	RecordID  string    // the id of the record the write touched
	Op        Op        // create, update, patch, delete or restore
	Version   int64     // the record's version after the write
	Actor     string    // who wrote ("" when no actor)
	At        time.Time // when the write committed (created_at)
	Move      string    // the name of the declared move the write was, "" for none; stored in the column action
	RequestID string    // the id of the request that made the write ("" when none was set)
}

// Message is one row of the outbox: what a write did (the Event, written by the engine), never the record's data, and the
// delivery state a Store fills.
type Message struct {
	Event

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
	// Claim takes the one message that is pending and due, or claimed with a lease that ended, earliest due first. It
	// sets claimed, the runner, the lease end now+lease and one more attempt. It counts attempts and never limits them:
	// the caller buries the message that has made too many. Two runners never get the same message from two overlapping
	// transactions.
	Claim(runner string, now time.Time, lease time.Duration) (m Message, ok bool, err error)
	// Done marks the message delivered, whatever its status and whoever holds it: a success is never lost, even when the
	// lease ended, or the message was retried or buried meanwhile. It changes nothing (held is false) when the message is
	// delivered already or is gone. runner is the caller, kept for symmetry with Retry and Bury.
	Done(id, runner string) (held bool, err error)
	// Retry puts the claimed message back to pending, due at due, with the error of the failed delivery; held is false
	// when the runner no longer holds it.
	Retry(id, runner string, due time.Time, lastErr string) (held bool, err error)
	// Bury marks the claimed message dead: it is never claimed again.
	Bury(id, runner, lastErr string) (held bool, err error)
	// Message returns the message with id, whatever its status.
	Message(id string) (m Message, ok bool, err error)
	// PurgeOutbox forgets the delivered messages written before the given time and says how many.
	PurgeOutbox(before time.Time) (int, error)
}
