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

// OutboxTable is the table of the outbox. It exists only in an app that registered a handler: Realm, DDL, Drift and
// the PostgreSQL Store take it as an extra table. A row is one (message, handler): id is the event's, shared by the handlers, and message_id
// (gen_random_uuid, unique) names this row alone: the resource outbox_message, its actions and the statements of an operator name it so, never by id,
// which would reach the rows of the event's other handlers. enqueued_at is the database's clock at the insert (clock_timestamp), never the Go clock
// that created_at carries (Event.At): when the database saw the row, for an operator; no statement of z0 reads it.
var OutboxTable = Table{
	Name: "z0_outbox",
	Columns: []Column{
		{"id", "uuid", false}, {"handler", "text", false}, {"resource", "text", false}, {"record_id", "uuid", false}, {"op", "text", false},
		{"version", "bigint", false}, {"actor", "text", true}, {"created_at", "timestamptz", false},
		{"status", "text", false}, {"attempts", "integer", false}, {"due_at", "timestamptz", false},
		{"claimed_by", "text", true}, {"claimed_until", "timestamptz", true}, {"last_error", "text", true},
		{"action", "text", true}, {"request_id", "text", true}, {"tags", "text[]", true}, {"internal_by", "text", true},
		{"kind", "text", true}, {"via", "text", true}, {"message_id", "uuid", false}, {"enqueued_at", "timestamptz", false},
		{"revision", "bigint", false},
	},
	PrimaryKey: []string{"id", "handler"},
	Defaults:   map[string]string{"message_id": "gen_random_uuid()", "enqueued_at": "clock_timestamp()", "revision": "1"}, // PostgreSQL fills them: an insert names none, and a column added to a live table fills its rows
	Indexes: []Index{{Name: "z0_outbox_due_idx", Columns: []string{"handler", "due_at", "id"},
		Where: "(status = ANY (ARRAY['pending'::text, 'claimed'::text]))"}, // the rows still to deliver: the table's tail
		{Name: "z0_outbox_message_id_key", Columns: []string{"message_id"}, Unique: true}},
}

// OutboxInstancesTable is the registry of the instances that run handlers, beside OutboxTable (only in an app with a handler): one row per
// process, its fresh id, the names of the handlers it runs and its last heartbeat, on PostgreSQL's clock. A handler is live while some row that
// names it beat within InstanceLive; a row of the outbox is an orphan when no live instance runs its handler (Store.Discard), and a runner
// claims only while its own instance is live and runs the handler (the claim's fence). Like z0_outbox, it is written and read only by single
// statements at READ COMMITTED: no SERIALIZABLE transaction reads it.
var OutboxInstancesTable = Table{
	Name:       "z0_outbox_instances",
	Columns:    []Column{{"id", "uuid", false}, {"handlers", "text[]", false}, {"beat_at", "timestamptz", false}},
	PrimaryKey: []string{"id"},
}

// The constants of the registry, the same for every instance of a deployment: P, B and K of the laws of Instances. B >= 3P, so a beat or two that
// comes late does not make a live instance look dead (a deploy that changes them keeps the new B at least 3 times the old P); K >= B, so the prune
// deletes no live entry. A row's handler that no instance runs is discardable B + its lease after the last beat that named it.
const (
	// InstanceBeat is P: how often an instance writes its heartbeat.
	InstanceBeat = 10 * time.Second //mutant:equivalent const-swap P is tuning: no law reads it, and 11 s keeps B >= 3P
	// InstanceLive is B: how long the last heartbeat of an instance keeps it live.
	InstanceLive = time.Minute
	// InstanceKeep is K: how old a heartbeat is when the hourly prune deletes its entry.
	InstanceKeep = time.Hour
)

// OutboxViewName is the view the resource outbox_message reads: the rows of OutboxTable as records (id is message_id, the event's id is event_id).
const OutboxViewName = "outbox_messages"

// PurgeBatch is the most rows one PurgeOutbox deletes: the runner asks again while it deletes that many, one transaction for each batch.
const PurgeBatch = 1000

// OnOutbox says the rows of the resource live on z0_outbox (core's outbox_message, read through OutboxView). No SERIALIZABLE transaction reads that
// table (Calvin 2026-12-04), so the store refuses a read of it in a write and no rule's aggregate or list may name it.
func (r Resource) OnOutbox() bool { return r.ReadOnly && r.Plural == OutboxViewName } // ReadOnly is set by core's own marker only: an app resource of that plural is no outbox

// OutboxView creates OutboxViewName. It is raw SQL, written beside the table by migrate.DDL and at the end of every migrate diff that creates or
// alters the table: Atlas plans tables only, so the statement is OR REPLACE (one text for a new app and for an upgrade). A view has no
// column of its own, so the fields of the resource are its columns, in the order of Resource.Columns (the system columns, then the fields).
// The system columns that a view has no source for are constants: updated_at the creation, no update and no delete; version is the row's
// revision (OutboxRevision), which every UPDATE of the row raises and none sets, so a version never repeats on a row and the ETag is a strong
// validator (RFC 9110 8.8.3). A column has the type the field reads (an Int is bigint, a String is text), so attempts and the uuids that are text
// are cast here.
const OutboxView = `CREATE OR REPLACE VIEW outbox_messages AS SELECT
  message_id AS id, revision AS version, created_at, created_at AS updated_at, actor AS created_by, kind AS created_kind, via AS created_via,
  NULL::text AS updated_by, NULL::timestamptz AS deleted_at, NULL::text AS deleted_by,
  handler, resource, record_id::text AS record_id, op, status, attempts::bigint AS attempts, due_at, last_error, action, request_id, id::text AS event_id
FROM z0_outbox`

// OutboxRevision and OutboxRevisionTrigger are the counter of a row of the outbox: a row is written at revision 1 (the column's default), and
// every UPDATE of it, whatever statement makes it (a claim, a Retry, a Wait, a Bury, a Done, a requeue, a hand-written one), takes the revision
// before it plus one, whatever the statement sets; nothing resets it and a message_id is never reused, so a revision never repeats on a row.
// It is the stamp an approval of an outbox move binds (the version of outbox_message): an approval of a dead row at revision n acts on that
// state only. Raw SQL, written with OutboxView (Atlas plans tables only); the body is a quoted string, so the file's splitting of statements
// meets no dollar quote.
// Law: OverridePaths.outbox_right_revision
const (
	OutboxRevision = `CREATE OR REPLACE FUNCTION z0_outbox_revision() RETURNS trigger LANGUAGE plpgsql AS
  'BEGIN NEW.revision := OLD.revision + 1; RETURN NEW; END'`
	OutboxRevisionTrigger = `CREATE OR REPLACE TRIGGER z0_outbox_revision BEFORE UPDATE ON z0_outbox FOR EACH ROW EXECUTE FUNCTION z0_outbox_revision()`
)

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
	Action     string    // the name of the declared move the write was, "" for none; stored in the column action
	RequestID  string    // the id of the request that made the write ("" when none was set)
	InternalBy string    // the Name of the handler whose api made the write (Request.Handler), "" for any other write; stored in the column internal_by
	Kind       Kind      // the kind of the principal that wrote ("" when unknown); stored in the column kind
	Via        string    // the agent that acted for the actor, the chain of accounts when there are several, "" for none; stored in the column via
	Tags       []string  // what the handler's Match said of the write when it was made, in order, duplicates kept; nil when none or no Match
	Attempt    int       // which delivery of this row this is, 1 for the first; a wait does not count; set by the runner, not stored
}

// Type is the CloudEvents type: the resource and the move the write was, else its operation. It names one pair: a resource
// name has no ".", and no move may take the name of an Op (ReservedMoves).
func (e Event) Type() string { return e.Resource + "." + cmp.Or(e.Action, string(e.Op)) }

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
		Action     string   `json:"action,omitempty"`
		RequestID  string   `json:"request_id,omitempty"`
		InternalBy string   `json:"internal_by,omitempty"`
		Kind       Kind     `json:"kind,omitempty"`
		Via        string   `json:"via,omitempty"`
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
		data{e.Version, e.Actor, e.Action, e.RequestID, e.InternalBy, e.Kind, e.Via, e.Tags}})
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
// is refused before the write (PostgreSQL would refuse it, text cannot hold a NUL byte).
func CheckTags(tags []string) error {
	for _, t := range tags {
		if strings.IndexByte(t, 0) >= 0 || !utf8.ValidString(t) {
			return errors.New("a tag must be valid UTF-8 text without a NUL byte")
		}
	}
	return nil
}

// OutboxTx is the part of a Tx that keeps the outbox. Every time of a row is a parameter, never the database's clock, so a test
// controls it; the exceptions are enqueued_at, which says when the database saw the row, and the liveness of an instance, whose heartbeat
// and its age are PostgreSQL's alone (OutboxInstancesTable). A row is named by (id, handler) everywhere
// the runner reads it, and by message_id for an operator's retry or discard.
type OutboxTx interface {
	// EnqueueAll writes the rows ms (the ID and Handler of each set by the caller) as pending with no attempt, due at their At, in
	// this transaction, with one statement.
	EnqueueAll(ms []Message) error
	// Claim takes the one row of handler that is pending and due, or claimed with a lease that ended, earliest due first, and only while
	// the Store's own instance is live and runs handler (its heartbeat named it within InstanceLive): it takes nothing otherwise.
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
	// PurgeOutbox forgets delivered rows written before the given time, at most PurgeBatch of them, and says how many: a caller that got
	// PurgeBatch asks again, in a transaction of its own.
	PurgeOutbox(before time.Time) (int, error)
	// PruneInstances deletes the entries of OutboxInstancesTable whose heartbeat is older than InstanceKeep, by the database's clock, and says
	// how many: an instance that stopped without leaving (a crash).
	PruneInstances() (int, error)
}
