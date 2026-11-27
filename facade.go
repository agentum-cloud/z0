package z0

import (
	"context"

	"github.com/agentum-cloud/z0/internal/explorer"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// WithExplorer makes the handler serve a page at /_explorer that reads z0 Hypermedia: it
// draws the links, fields and controls of what it opens and runs a control, so a person can
// see the documents. No resource can have that path, since a plural starts with a letter.
// The page is off unless asked for, since it is one more thing to serve.
func WithExplorer() Option { return withPage("GET /_explorer", explorer.Page) }

// What a user names and the model layer declares: the library's public names stay in this package until the public face is
// closed. The declarations and their methods are in internal/model.

// Actor is who is acting: the person or the program behind a request. It is a
// value and not a string, so that more can be added to it (the rights, the
// tenant) without changing what passes it on. ID is what created_by, updated_by
// and deleted_by hold, and the owner of an Idempotency-Key.
type Actor = model.Actor

// ActorFrom returns the actor named by ctx, and the zero Actor when none is.
func ActorFrom(ctx context.Context) model.Actor { return model.ActorFrom(ctx) }

const Bool = model.Bool

// Column is one PostgreSQL column of a resource's table; Def is what follows
// the name in CREATE TABLE.
type Column = model.Column

// ConflictError names the Unique field that already has the value. Err, when
// set, is the error of the database it was made from.
type ConflictError = model.ConflictError

const Domain = model.Domain
const Email = model.Email

// ErrConflict matches the error of a write that would give two live records the
// same value in a Unique field; the error itself is a *ConflictError.
var ErrConflict = model.ErrConflict

// ErrContention is returned by Do when PostgreSQL kept refusing to serialize the transaction.
var ErrContention = model.ErrContention

// ErrNotFound is returned by Update for a record that is not there.
var ErrNotFound = model.ErrNotFound

// ErrReadOnly is returned by a write in a View.
var ErrReadOnly = model.ErrReadOnly

type Field = model.Field

// Filter is one condition of a list: the field, a comparison and a value in its
// Record form (a string, a json.Number or a bool). A NULL never matches.
type Filter = model.Filter

const Int = model.Int

// KeyRecord is the answer kept under an Idempotency-Key.
type KeyRecord = model.KeyRecord

// NewRecord returns rec as a new record: id, version, created_* and updated_*
// set. It exists for the tests of a Store, which have to hand it complete records.
func NewRecord(rec model.Record, by model.Stamp) model.Record { return model.NewRecord(rec, by) }

const Phone = model.Phone

// Position is where a page ended: the sort value and the id of its last record.
type Position = model.Position

// Query is what a Store needs to find one page of a list. The order is
// (SortField, id), both ascending or both descending, so it is total and a page
// can continue after a Position even when the record there changed or was deleted.
type Query = model.Query

// Record is one stored row, user fields and system fields together. A Record
// that has been stored is never changed in place; a caller that edits one copies it.
type Record = model.Record
type Resource = model.Resource

// Stamp says who changed a record and when; the Store writes it into the system fields.
type Stamp = model.Stamp

// A Store keeps records and runs transactions over them. It is storage and
// nothing else: the rules of the API (versions, If-Match, soft delete, system
// fields) are written once in ops.go and run inside a Tx, so a new Store only
// has to store, find and list rows.
type Store = model.Store

const String = model.String
const Time = model.Time

// Tx is what a transaction can do. A Record handed to Insert or Update is
// complete: id, version, created_*, updated_* and deleted_* are already set.
type Tx = model.Tx
type Type = model.Type

const URL = model.URL

// UniqueIndex is the partial unique index of a field with Unique. The name is
// the plural and the field, cut and hashed to fit PostgreSQL's 63 bytes, so it
// does not change when fields are added or moved, and a Store finds the field of
// a violated index by it.
type UniqueIndex = model.UniqueIndex

// WithActor returns a context that names who is acting. Authentication
// middleware calls it.
func WithActor(ctx context.Context, a model.Actor) context.Context { return model.WithActor(ctx, a) }

// NewMemoryStore returns a Store that lives in memory, for tests and demos. It
// learns which fields are Unique from rs, and from the resources a Handler is
// built with.
func NewMemoryStore(rs ...model.Resource) model.Store { return memstore.New(rs...) }
