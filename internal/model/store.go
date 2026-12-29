// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package model holds what the other packages share: the declaration of a resource and its fields, the types of the values, the
// record and its system fields, the query, and the Store and Tx contract that postgres keeps.
package model

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Record is one stored row, user fields and system fields together. A Record
// that has been stored is never changed in place; a caller that edits one copies it.
type Record map[string]any

var ErrKeyReused = errors.New("z0: the Idempotency-Key was used with a different request")

// ErrConflict matches the error of a write that would give two live records the
// same value in a Unique field; the error itself is a *ConflictError.
var ErrConflict = errors.New("z0: unique field conflict")

// ConflictError names the Unique field that already has the value, or, for a tuple of fields, the first of them in Field and all
// of them in Fields. Err, when set, is the error of the database it was made from.
type ConflictError struct {
	Field  string
	Fields []string // the tuple, when there are several
	Err    error
}

// Conflict is the ConflictError of the unique columns cols.
func Conflict(cols []string, err error) *ConflictError {
	e := &ConflictError{Field: cols[0], Err: err}
	if len(cols) > 1 {
		e.Fields = cols
	}
	return e
}

func (e *ConflictError) Error() string {
	return "z0: a record with this " + e.What() + " already exists"
}

// What names what is taken: the field, or "order_id and tag_id" for a tuple.
func (e *ConflictError) What() string {
	if len(e.Fields) < 2 {
		return e.Field
	}
	return strings.Join(e.Fields[:len(e.Fields)-1], ", ") + " and " + e.Fields[len(e.Fields)-1]
}
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }
func (e *ConflictError) Unwrap() error        { return e.Err }

// MaxParameters is what one PostgreSQL statement can bind (the protocol counts them in 16 bits).
const MaxParameters = 65535

// TooManyParameters is returned by a read whose statement would bind N parameters, more than MaxParameters; the API answers 422
// too_many_parameters. A Store counts them before it sends the statement.
type TooManyParameters struct{ N int }

func (e *TooManyParameters) Error() string {
	return fmt.Sprintf("z0: the read binds %d parameters, more than the %d a statement takes", e.N, MaxParameters)
}

// TooDeep is returned by a write that sets the self edge Field of a record so that a walk of a path along it, from the deepest record
// of the subtree moved, would take more than K steps; the API answers 422 chain_too_deep, naming Field
// and no number.
type TooDeep struct {
	Field string
	K     int
}

func (e *TooDeep) Error() string {
	return fmt.Sprintf("z0: the chain of %s would be deeper than %d steps", e.Field, e.K)
}

var (
	// ErrContention is returned by Do when PostgreSQL kept refusing to serialize the transaction. With ErrTimeout inside too, the time
	// ran out in the first try.
	ErrContention = errors.New("z0: too many concurrent writes; try again")
	// ErrOutcomeUnknown is returned by Do when the connection was lost while COMMIT was in flight: the transaction may or may not have been written.
	ErrOutcomeUnknown = errors.New("z0: the outcome of the write is unknown")
	// ErrNotFound is returned by Update for a record that is not there.
	ErrNotFound = errors.New("z0: no such record")
	// ErrStillNamed is returned by Erase for a record that another record, deleted or not, still names (the foreign key of an edge, SQLSTATE 23503).
	ErrStillNamed = errors.New("z0: a record still names this one")
	// ErrTimeout is returned by View for a read that the database cancelled at its statement timeout, and by Do (with ErrContention) for
	// a write whose first try outlasted the retry budget; the API answers 503 timeout.
	ErrTimeout = errors.New("z0: took longer than the server allows")
	// ErrReadOnly is returned by a write in a View.
	ErrReadOnly = errors.New("z0: write in a read-only transaction")
)

// retried says err holds a failure the transaction is run again for: a serialization failure (SQLSTATE 40001) or a deadlock (40P01), seen by
// the SQLState of the database's error inside it (pgconn.PgError has one). Such an error is expected under contention: it is logged at Debug,
// never at Error. It is FailLevel's alone, unexported: a loop elsewhere that ran a write again on it would hide from z0vet's retry rule, which
// sees only the codes written out.
func retried(err error) bool {
	var s interface{ SQLState() string }
	return errors.As(err, &s) && (s.SQLState() == "40001" || s.SQLState() == "40P01")
}

// FailLevel is the level of the log line of a failure that is run again: Debug for a retried one (40001, 40P01), Error for any other.
func FailLevel(err error) slog.Level {
	if retried(err) {
		return slog.LevelDebug
	}
	return slog.LevelError
}

// DatabaseRefusal is a write the database refused by a rule of the app: a CHECK constraint (SQLSTATE 23514) or a RAISE EXCEPTION of
// a trigger or function (P0001). Msg is the name of the constraint or the text the author raised, never PostgreSQL's Detail or
// Where, which hold the row; the API answers 422. Err is the database's error, so the retry rule of a write still sees its code. Code is the
// SQLSTATE of a plugin's rule (the class Z0, z0.Plugin.SQL), "" for the app's own: the stable name of the rule that refused.
type DatabaseRefusal struct {
	Msg  string
	Code string
	Err  error
}

func (e *DatabaseRefusal) Error() string { return "z0: the database refused the write: " + e.Msg }
func (e *DatabaseRefusal) Unwrap() error { return e.Err }

// The statuses of a flow run (package flow names them for the engine).
const (
	RunRunning      = "running"
	RunPaused       = "paused"
	RunIncident     = "incident"
	RunCompensating = "compensating"
	RunCompleted    = "completed"
	RunCompensated  = "compensated"
	RunTerminated   = "terminated"
)

// LiveRun are the statuses of a flow run that has not ended; an erase of a record a run of these names is refused (in_use). flow.LiveRun is this list.
var LiveRun = []string{RunRunning, RunPaused, RunIncident, RunCompensating}

// ErrPreconditionFailed means an If-Match did not name the version of the record.
var ErrPreconditionFailed = errors.New("z0: precondition failed")

// ErrAsRule is the refusal of a Hook of a create, an update or a patch that leaves the answer to the rule.
var ErrAsRule = errors.New("z0: the hook refuses as the rule does")

// A Store keeps records and runs transactions over them. It is storage and
// nothing else: the rules of the API (versions, If-Match, soft delete, system
// fields) are written once in the engine and run inside a Tx.
type Store interface {
	// Do runs fn in one transaction and commits when it returns nil. The Store may
	// run fn again from the start when the database asks for it (the PostgreSQL
	// Store does, on a serialization failure), so fn must have no effect outside
	// its Tx, and an error from fn rolls everything back.
	Do(ctx context.Context, fn func(tx Tx) error) error
	// View runs fn for reading; a write through its Tx returns ErrReadOnly.
	View(ctx context.Context, fn func(tx Tx) error) error
	// ReadCommitted runs fn in one READ COMMITTED transaction for a write that reads nothing it decides by, handing over only the OutboxTx
	// (the outbox and the registry of its instances: the claim, the end and the purge of a runner, which lock one row at a time and take no
	// read lock that a SERIALIZABLE write of the app could clash with: no SERIALIZABLE transaction reads z0_outbox).
	// Isolation is chosen per case, so another table is added here only with a test that fences it from SERIALIZABLE
	// readers. Like Do, the Store may run fn again.
	ReadCommitted(ctx context.Context, fn func(tx OutboxTx) error) error
}

// Announced is one write of Tx.UpdateAll: the record, and the op, the action and what of its fields its announcement says (Tx.Announce; the
// resource is UpdateAll's, the id the record's).
type Announced struct {
	Rec    Record
	Op     Op
	Action string
	Noted
}

// Noted is what an announcement says of the fields of a write, names alone, each list sorted: Hidden, those that the writer or some reader of the
// resource may not see on the old or the new record; Secrets, the Secret fields whose value the write changes (compared opened: their columns hold a
// fresh seal on every write); and of Hidden, KeepOld and KeepNew, whose old and whose new value the row of the trail has all the same, each side by
// itself: the writer saw it, or sent it. A trigger that finds neither list keeps no side.
type Noted struct {
	Hidden, Secrets, KeepOld, KeepNew []string
}

// Tx is what a transaction can do. A Record handed to Insert or Update is
// complete: id, version, created_*, updated_* and deleted_* are already set. Insert and Update leave rec as the Store
// stored it: the PostgreSQL Store reads the row back (RETURNING), so a Generated field holds what the database gave it.
type Tx interface {
	// Get returns the record with id, deleted or not; ok is false when there is none.
	Get(resource, id string) (rec Record, ok bool, err error)
	// List returns the page q asks for: the records that satisfy every filter,
	// the live ones only unless q.IncludeDeleted, in the order of q, after q.After.
	List(resource string, q Query) ([]Record, error)
	// Aggregate is g of field ("" for count) over the live records of resource that satisfy every filter, as the text of an exact
	// number; ok is false when it cannot be computed (see the function Aggregate).
	Aggregate(resource string, g Agg, field string, filters []Where) (v string, ok bool, err error)
	// Members is the list e, bound (no record in it): the values of an ExprValues, or the from of an ExprPath and every ancestor of
	// it; ok is false when it cannot be computed, which is not the empty list. A where is judged as in Aggregate; no NULL is a
	// member. The order says nothing, and a value may be there twice.
	Members(e *Expr) (vals []any, ok bool, err error)
	// Depth is the levels of the walk of the ExprPath e (bound, as in Members): the last round of its level query that met a new id,
	// 0 when none is met, K + 1 when the walk passes K. A write check reads the levels by it, not the members (Path.levelCTE_agrees).
	Depth(e *Expr) (int, error)
	// Insert stores a new record. A Unique clash with a live record, or an id that any record has (a
	// deleted one too), is a *ConflictError.
	Insert(resource string, rec Record) error
	// Update replaces the record that has rec's id, with the same Unique rule. It
	// returns ErrNotFound when there is no such record.
	Update(resource string, rec Record) error
	// UpdateAll is Update of the record of each of ws, each with its own announcement (what Announce would say of it), in ONE round trip: the
	// writes of a set's members. Each record is left as Update leaves it; the first that fails stops the rest, its error Update's.
	UpdateAll(resource string, ws []Announced) error
	// Erase deletes the row of the record id for good (DELETE, which has no announcement). It returns
	// ErrNotFound when there is no such record and ErrStillNamed when another record still names it.
	Erase(resource, id string) error
	// EraseSet deletes the rows of a closed set of records, ids by resource, in ONE statement over every table (a data-modifying CTE): the
	// foreign keys are checked at its end, so members may name each other, a cycle across two tables included (two separate deletes would fail
	// on the first). It returns ErrNotFound when a member is not there and ErrStillNamed when a record outside the set still names one.
	EraseSet(set map[string][]string) error
	// DeleteNaming soft-deletes, in ONE statement, every live record of resource whose Ref field names id: version one more, deleted_at and
	// deleted_by set from by, as a delete of each would. It sends no announcement and says how many it deleted. The cascade into a Private
	// child is its one caller (engine deletePrivate).
	DeleteNaming(resource, field, id string, by Stamp) (int64, error)
	// RunNames says whether a flow run whose status is one of live names the record id of resource: its record_id is the id, or a member of its
	// input that the schema declares a reference to the resource holds it. It is the predicate the masks of Erase and EraseSet use, so a run an
	// erase would mask is a run that refuses it. false when the app has no flow runs.
	RunNames(resource, id string, live []string) (bool, error)
	// InsertIfAbsent inserts rec, or finds the live record that holds the unique key, in one statement: stored is the record that is
	// there, made says it is rec's.
	InsertIfAbsent(resource string, rec Record, key UniqueIndex) (stored Record, made bool, err error)
	// GetForShare reads the record as Get does and keeps it from being changed until the transaction ends (SELECT ... FOR SHARE): a
	// write that reads a row it must find as it read it, inside SERIALIZABLE, takes the row lock instead of a lock of its own.
	GetForShare(resource, id string) (rec Record, ok bool, err error)
	// Announce says what the next write of the transaction is, for an audit trigger of the user: the resource, the record id, the op, the
	// name of the action ("" for none) and what it says of the fields (Noted): the row the trigger writes has {"changed":true} in the place of a hidden
	// value, for the whole field or for one side of [old, new]. The PostgreSQL Store sends it as the setting z0.write
	// (local to the transaction) in the same round trip as the next Insert, InsertIfAbsent or Update, which sends every announcement
	// pending and then clears it. It does nothing in a read-only transaction.
	Announce(resource, id string, op Op, action string, n Noted)

	// LoadKey returns the answer kept for an Idempotency-Key, if it was kept at
	// or after since.
	LoadKey(actor, key string, since time.Time) (KeyRecord, bool, error)
	// SaveKey keeps an answer under its (Actor, Key); an older one kept before
	// since is replaced, a fresher one is an error.
	SaveKey(k KeyRecord, since time.Time) error
	// PurgeKeys forgets at most limit of the keys kept before the given time and says how many.
	PurgeKeys(before time.Time, limit int) (int, error)

	OutboxTx
	OwnerTx
	FileTx
}

// KeyRecord is the answer kept under an Idempotency-Key.
type KeyRecord struct {
	Actor, Key  string    // the key belongs to whoever sent it ("" until there is authentication)
	Fingerprint []byte    // of the request that made the answer; a different request under the key is refused
	Value       []byte    // the answer, as the API encoded it; a Store keeps it whole and reads none of it
	At          time.Time // when it was kept
}
