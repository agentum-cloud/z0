package z0

import (
	"context"
	"net/http"
	"time"

	"github.com/agentum-cloud/z0/internal/explorer"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// WithExplorer makes the handler serve a page at /_explorer that reads z0 Hypermedia: it
// draws the links, fields and controls of what it opens and runs a control, so a person can
// see the documents. No resource can have that path, since a plural starts with a letter.
// The page is off unless asked for, since it is one more thing to serve.
func WithExplorer() Option { return rest.WithPage("GET /_explorer", explorer.Page) }

// SQL returns the PostgreSQL DDL for rs: one table per resource, named by its
// plural, with the system fields first, and the table of the Idempotency-Keys.
// The text is for a person to read and run with a migration tool; z0 never
// executes it.
func SQL(rs []model.Resource) (string, error) { return migrate.DDL(rs) }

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

const Always = rest.Always

// Body is what an operation reads from the request body.
type Body = rest.Body

// a list of operations
const BodyBatch = rest.BodyBatch

const BodyNone = rest.BodyNone

// a JSON Merge Patch of them
const BodyPatch = rest.BodyPatch

// the fields of a record
const BodyRecord = rest.BodyRecord

// Cond says when an Outcome applies to a resource.
type Cond = rest.Cond

// Handler serves the CRUD routes of rs over store, matching OpenAPI(rs).
//
// Every record answer carries ETag, the record's version; PUT, PATCH, DELETE
// and restore honour If-Match (RFC 9110) and answer 412 when the version is not current.
// DELETE hides a record and POST .../restore brings it back. A list takes
// filters, a sort and a cursor (see Query); include_deleted shows deleted
// records too. Every error is an RFC 9457 problem, the router's own included.
//
// ponytail: include_deleted is open to every caller until there is
// authorization; text fields cannot be sorted, and there is no in, contains or null filter; no auth, no
// If-None-Match (304), no way to require If-Match (428), and no way to erase a
// record for good (personal-data erasure needs one); each is added when a
// module needs it.
func Handler(rs []model.Resource, store model.Store, opts ...rest.Option) (http.Handler, error) {
	return rest.Handler(rs, store, opts...)
}

// it has none
const IfNotUnique = rest.IfNotUnique

// the resource has a Unique field
const IfUnique = rest.IfUnique

// On says what an operation is done to.
type On = rest.On

// the collection of a resource: /orders
const OnCollection = rest.OnCollection

// one record of it: /orders/{id}
const OnRecord = rest.OnRecord

// OpenAPI returns the OpenAPI 3.1 document of rs as indented JSON. The output
// is deterministic: encoding/json sorts map keys. Its operations are those of
// the operations table.
func OpenAPI(rs []model.Resource, opts ...rest.Option) ([]byte, error) {
	return rest.OpenAPI(rs, opts...)
}

// Operation is one thing that can be done to a resource.
type Operation = rest.Operation

// Option changes what Handler and OpenAPI make.
type Option = rest.Option

// Outcome is a status an operation can answer with besides its success, and what
// it means. A 415 (the body is not JSON), a 412 (the version is stale) and a 422
// (the Idempotency-Key was used with another request) follow from the Body, the
// Version and the Idempotent of the operation and are not listed.
type Outcome = rest.Outcome

// PurgeKeys forgets the Idempotency-Keys kept before the given time and says
// how many it forgot. A key older than a day is never replayed whether or not it
// is still there; this only frees the space. Call it from a schedule of your own,
// for example PurgeKeys(ctx, store, time.Now().Add(-24*time.Hour)).
func PurgeKeys(ctx context.Context, s model.Store, before time.Time) (int, error) {
	return rest.PurgeKeys(ctx, s, before)
}

// Result is what an operation answers with.
type Result = rest.Result

// the results of a batch
const ResultBatch = rest.ResultBatch

// an answer with no body
const ResultNone = rest.ResultNone

// a page of a list
const ResultPage = rest.ResultPage

// one record
const ResultRecord = rest.ResultRecord

// State is the state of a record an operation needs.
type State = rest.State

// no record is needed, or any one will do
const StateAny = rest.StateAny

// a record that is deleted (a live one is answered as it is)
const StateDeleted = rest.StateDeleted

// a record that is not deleted
const StateLive = rest.StateLive

// WithBasePath says the service is reached under path, such as "/api", when
// something in front of the handler removes it before the request arrives: a
// reverse proxy that strips a prefix. Under http.StripPrefix nothing is needed,
// since the handler reads the prefix from the request. A program that has the path
// in its environment passes it here; the library reads no environment itself.
func WithBasePath(path string) rest.Option { return rest.WithBasePath(path) }
