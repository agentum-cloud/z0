// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// The statuses of an outbox message. A message is written pending, a runner claims it for a lease, and it ends
// delivered, or dead after Max claims; a failed one goes back to pending with a later due time.
const (
	MsgPending   = "pending"
	MsgClaimed   = "claimed"
	MsgDelivered = "delivered"
	MsgDead      = "dead"
)

// MatchFailedError is the last_error of a row z0.Wrote leaves born dead for a handler whose Match failed. The row is an alarm for the operator, never
// a message: the Match is the handler's filter, so every Store's Claim leaves a row with this last_error, whatever its status.
const MatchFailedError = "match_failed"

// HandlerError is the last_error a Store keeps for the failure a handler reported (Retry, Bury): the text of the failure, except that the
// exact sentinel is prefixed, so that only z0.Wrote can write MatchFailedError and a handler cannot make its own row undeliverable.
func HandlerError(s string) string {
	if s == MatchFailedError {
		return "handler: " + s
	}
	return s
}

// OutboxTable is the table of the outbox. It exists only in an app that registered a handler: Realm, DDL, Drift and
// the PostgreSQL Store take it as an extra table.
var OutboxTable = Table{
	Name: "z0_outbox",
	Columns: []Column{
		{"id", "uuid", false}, {"handler", "text", false}, {"resource", "text", false}, {"record_id", "uuid", false}, {"op", "text", false},
		{"version", "bigint", false}, {"actor", "text", true}, {"created_at", "timestamptz", false},
		{"status", "text", false}, {"attempts", "integer", false}, {"due_at", "timestamptz", false},
		{"claimed_by", "text", true}, {"claimed_until", "timestamptz", true}, {"last_error", "text", true},
		{"action", "text", true}, {"request_id", "text", true}, {"tags", "text[]", true}, {"internal_by", "text", true},
	},
	PrimaryKey: []string{"id", "handler"},
	Indexes: []Index{{Name: "z0_outbox_due_idx", Columns: []string{"handler", "due_at", "id"},
		Where: "(status = ANY (ARRAY['pending'::text, 'claimed'::text]))"}}, // the rows still to deliver: the table's tail
}

// Event is what a write did: ids and metadata, never the record's data. It is the first block of a Message, and the public
// z0.Event is an alias of it, so a new member is written here once. Build one with keyed literals only and never compare
// two: the struct is not comparable on purpose, so a slice or a map member later is no breaking change.
type Event struct {
	_          [0]func()
	ID         string    // a UUID v4, stable across redeliveries: the handler deduplicates by it
	Resource   string    // the resource name
	RecordID   string    // the id of the record the write touched
	Op         Op        // create, update, patch, delete or restore
	Version    int64     // the record's version after the write
	Actor      string    // who wrote ("" when no actor)
	At         time.Time // when the write committed (created_at)
	Move       string    // the name of the declared move the write was, "" for none; stored in the column action
	RequestID  string    // the id of the request that made the write ("" when none was set)
	InternalBy string    // the Name of the handler whose api made the write (Request.Handler), "" for any other write; stored in the column internal_by
	Tags       []string  // what the handler's Match said of the write when it was made, in order, duplicates kept; nil when none or no Match
	Attempt    int       // which delivery of this row this is, 1 for the first; a wait does not count; set by the runner, not stored
}

// Type is the CloudEvents type: the resource and the move the write was, else its operation. It names one pair: a resource
// name has no ".", and no move may take the name of an Op (ReservedMoves).
func (e Event) Type() string { return e.Resource + "." + cmp.Or(e.Move, string(e.Op)) }

// UnmarshalJSON refuses: the default decoder would match "id" to ID and fill nothing else, with no error.
func (*Event) UnmarshalJSON([]byte) error {
	return errors.New("z0: an Event is not read back from JSON")
}

// MarshalJSON writes the event in the JSON format of CloudEvents 1.0. What is z0's own goes in data, not in extension
// attributes (their names allow no "_"); Attempt is the state of a delivery and is left out.
//
// Message gets this method too, by its embedded Event, and would lose its delivery state: do not marshal a Message.
func (e Event) MarshalJSON() ([]byte, error) {
	type data struct {
		Version    int64    `json:"version"`
		Actor      string   `json:"actor,omitempty"`
		Move       string   `json:"move,omitempty"`
		RequestID  string   `json:"request_id,omitempty"`
		InternalBy string   `json:"internal_by,omitempty"`
		Tags       []string `json:"tags,omitempty"`
	}
	return json.Marshal(struct {
		SpecVersion string    `json:"specversion"`
		ID          string    `json:"id"`
		Source      string    `json:"source"`
		Type        string    `json:"type"`
		Subject     string    `json:"subject,omitempty"`
		Time        time.Time `json:"time,omitzero"`
		Data        data      `json:"data"`
	}{"1.0", e.ID, "/" + e.Resource, e.Type(), e.RecordID, e.At.UTC(),
		data{e.Version, e.Actor, e.Move, e.RequestID, e.InternalBy, e.Tags}})
}

// Message is one row of the outbox: what a write did (the Event, written by the engine), never the record's data, and the
// delivery state a Store fills. A write leaves one row per handler of the resource, all with the same Event.ID: the row is
// (ID, Handler), so a handler's failure, wait or lease never touches the row of another.
type Message struct {
	Event

	Handler string // the name of the handler this row is for

	Status       string // one of the Msg* constants
	Attempts     int    // claims made so far
	Due          time.Time
	ClaimedBy    string // the runner that holds it
	ClaimedUntil time.Time
	LastError    string
}

// ponytail: no cap on the number of tags; the ceiling is the size of the row, so add a cap when a real flow needs hundreds of them.
//
// CheckTags is why tags cannot be stored, nil when they can: a tag is plain text, so a NUL byte or a byte sequence that is not UTF-8
// is refused, by every Store alike (PostgreSQL would refuse it, so the memory store does too).
func CheckTags(tags []string) error {
	for _, t := range tags {
		if strings.IndexByte(t, 0) >= 0 || !utf8.ValidString(t) {
			return errors.New("a tag must be valid UTF-8 text without a NUL byte")
		}
	}
	return nil
}

// OutboxTx is the part of a Tx that keeps the outbox. Every time is a parameter, never the database's clock, so a test
// controls it. A row is named by (id, handler) everywhere.
type OutboxTx interface {
	// Enqueue writes m (its ID and Handler set by the caller) as pending with no attempt, due at m.At, in this transaction.
	Enqueue(m Message) error
	// Claim takes the one row of handler that is pending and due, or claimed with a lease that ended, earliest due first.
	// It sets claimed, the runner, the lease end now+lease and one more attempt. It counts attempts and never limits them:
	// the caller buries the message that has made too many. Two runners never get the same row from two overlapping
	// transactions, and a row of another handler never.
	Claim(runner, handler string, now time.Time, lease time.Duration) (m Message, ok bool, err error)
	// Done marks the row delivered, whatever its status and whoever holds it: a success is never lost, even when the
	// lease ended, or the row was retried or buried meanwhile. It changes nothing (held is false) when the row is
	// delivered already or is gone. runner is the caller, kept for symmetry with Retry and Bury.
	Done(id, handler, runner string) (held bool, err error)
	// Retry puts the claimed row back to pending, due at due, with the error of the failed delivery; held is false
	// when the runner no longer holds it.
	Retry(id, handler, runner string, due time.Time, lastErr string) (held bool, err error)
	// Wait puts the claimed row back to pending, due at due, and gives the attempt of the claim back: a handler that
	// asked to be called again later has not failed. held is false when the runner no longer holds it.
	Wait(id, handler, runner string, due time.Time) (held bool, err error)
	// Bury marks the claimed row dead: it is never claimed again.
	Bury(id, handler, runner, lastErr string) (held bool, err error)
	// Message returns the row (id, handler), whatever its status.
	Message(id, handler string) (m Message, ok bool, err error)
	// PurgeOutbox forgets the delivered rows written before the given time and says how many.
	PurgeOutbox(before time.Time) (int, error)
}
