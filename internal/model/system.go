// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"
)

type byCodeKey struct{}

// ByCode is ctx, whose actor the code of a module acts as (z0.As): what it writes is the actor's act, and its body is the code's, which reads raw. So no
// value of it is one the actor gave (notedOf), or their own row of the trail would tell them what the code read; a side they may see stays. Only z0.As sets
// it: a request of the person, the pages' included, and a step of a flow carry none.
// Law: MaskWrite.own_row_tells_nothing
func ByCode(ctx context.Context) context.Context {
	return context.WithValue(ctx, byCodeKey{}, cmp.Or(CodeFrom(ctx), "application"))
}

// WrittenBy is attribution for the trail and event alone. Never use it
// as the handler authority of a request.
func WrittenBy(ctx context.Context) string {
	code, _ := ctx.Value(byCodeKey{}).(string)
	return cmp.Or(InternalFrom(ctx), code)
}

// systemField is a column z0 adds to every table. All but id take their schema,
// column type and codec from the Type they hold, so Types is their only home.
type systemField struct {
	Name   string
	Schema map[string]any
	typ    string // the PostgreSQL type of the column
	null   bool   // the column may be NULL
	codec  codec
}

func systemOf(name string, t Type, null bool) systemField {
	i := Types[t]
	return systemField{name, i.Schema, i.SqlType, null, i.codec}
}

// withSchema is f with one more keyword in its schema (the schema of its type is shared, so it is copied).
func withSchema(f systemField, key string, v any) systemField {
	f.Schema = maps.Clone(f.Schema)
	f.Schema[key] = v
	return f
}

// SystemFields are added to every resource by z0. The Store sets them, the
// client cannot write them, and a resource cannot declare a field of the same name.
var SystemFields = []systemField{
	{"id", map[string]any{"type": "string", "format": "uuid"}, "uuid", false, uuidCodec}, // the one with no Type: a uuid column
	withSchema(systemOf("version", Int, false), "minimum", 1),                            // a record is created at version 1
	systemOf("created_at", Time, false),
	systemOf("updated_at", Time, false),
	systemOf("created_by", String, true),
	systemOf("created_kind", String, true), // the kind of the principal that created the record, and the agent it created it through:
	systemOf("created_via", String, true),  // set once, so a rule can tell a record an agent made from one its person made
	systemOf("updated_by", String, true),
	systemOf("deleted_at", Time, true),
	systemOf("deleted_by", String, true),
}

// IsStamp says whether name is a system field z0 fills from the principal and a where may name: a text that, like an id, can be asked
// to be in a list.
func IsStamp(name string) bool {
	switch name {
	case "created_by", "updated_by", "created_kind", "created_via":
		return true
	}
	return false
}

// WritersField is the column of a resource that keeps its writers (Resource.Writers): a jsonb that may be NULL, which is the empty
// set, holding an array of Writer. It is not a system field of every table: only a resource that asks has it, and no answer holds
// it (see Hide).
const WritersField = "z0_writers"

// Author is one of the writers of a record: Actor is the person or program the write is made for (what created_by holds), and Via
// the agent that made it for them, "" when the actor made it themselves. Two writers are the same when both are equal, so a person
// who wrote and an agent that wrote for the person are two elements, and a rule may count them or not.
type Author struct {
	Actor string `json:"actor"`
	Via   string `json:"via,omitempty"`
}

// writersCodec holds the set as a jsonb: a []any of {"actor", "via"} maps in the Record, a []Writer for the driver.
var writersCodec = codec{
	enc: func(v any) any { return WritersOf(Record{WritersField: v}) },
	dec: func(v any) any {
		set := WritersOf(Record{WritersField: v})
		if set == nil {
			return nil
		}
		return writersValue(set)
	},
}

// writersValue is the Record form of a set.
func writersValue(set []Author) []any {
	out := make([]any, len(set))
	for i, w := range set {
		m := map[string]any{"actor": w.Actor}
		if w.Via != "" {
			m["via"] = w.Via
		}
		out[i] = m
	}
	return out
}

// WritersOf is the set of writers rec holds, nil when it holds none.
func WritersOf(rec Record) []Author {
	switch v := rec[WritersField].(type) {
	case []Author:
		return v
	case []any:
		out := make([]Author, 0, len(v))
		for _, a := range v {
			if m, ok := a.(map[string]any); ok {
				actor, _ := m["actor"].(string)
				via, _ := m["via"].(string)
				out = append(out, Author{actor, via})
			}
		}
		return out
	}
	return nil
}

// WritersName is how a rule names the set of writers of a resource that keeps them, in the where of an aggregate only.
const WritersName = "writers"

// WriterIDs is the writers of rec as a set of ids: each actor and each id of each chain, an empty id dropped;
// nil, the NULL set, when rec keeps none. The SQL twin is postgres rowWriters.
func WriterIDs(rec Record) []any {
	ws := WritersOf(rec)
	if ws == nil {
		return nil
	}
	out := []any{}
	for _, w := range ws {
		for _, id := range append([]string{w.Actor}, ViaIDs(w.Via)...) {
			if id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

// ChainColumn says name is a system column that holds a chain and is NULL for a direct write: a rule reads it as the empty chain, never NULL.
func ChainColumn(name string) bool { return name == "created_via" }

// WithWriter sets in rec the writers of old and w, kept once and in the order of the first write; an anonymous write (an Actor of "")
// adds none. It never changes the slice old holds.
func WithWriter(rec, old Record, w Author) {
	set := WritersOf(old)
	if w.Actor != "" && !slices.Contains(set, w) {
		set = append(slices.Clone(set), w)
	}
	if set == nil {
		delete(rec, WritersField)
		return
	}
	rec[WritersField] = writersValue(set)
}

// IsSystem says name is a key z0 sets itself, which no write changes by choosing: a system field or the set of writers.
func IsSystem(name string) bool {
	return name == WritersField || slices.ContainsFunc(SystemFields, func(s systemField) bool { return s.Name == name })
}

// StripSystem removes the system fields a client sent; they are read-only. The set of writers goes with them.
func StripSystem(rec Record) {
	for k := range rec {
		if IsSystem(k) {
			delete(rec, k)
		}
	}
}

// StampBump is old as the write of a Part child leaves it: one version more and updated_* set. It changes nothing else.
func StampBump(old Record, by Stamp) Record {
	rec := copyRecord(old)
	setVersion(rec, Version(old)+1)
	by.set(rec, "updated")
	return rec
}

// Stamp says who changed a record and when; the Store writes it into the system fields.
type Stamp struct {
	At time.Time
	By string // "" when the request has no actor
	// Kind and Via are the principal's, kept by a create only (created_kind, created_via); "" is unknown and no agent.
	Kind Kind
	Via  string
}

// ViaSep separates the ids of a chain kept in a Via: the whole chain of accounts a request acts through (an agent for a person, a flow for the
// agent that started it) is one string, and $actor.via reads each id of it. A verifier's Via never holds it (the admission of a token refuses
// one that does), so only code of z0 makes a chain.
const ViaSep = "\x1e" // the record separator: the engine keeps its keys under another ("\x1f"), which a client's actor may hold

// Chain is the Via that holds the ids of every part, in order, each of which may itself be a chain; an empty part adds nothing.
func Chain(parts ...string) string {
	var ids []string
	for _, p := range parts {
		ids = append(ids, ViaIDs(p)...)
	}
	return strings.Join(ids, ViaSep)
}

// ViaIDs are the ids of the chain in via, none for "".
func ViaIDs(via string) []string {
	if via == "" {
		return nil
	}
	return strings.Split(via, ViaSep)
}

type actorKey struct{}

// Actor is who is acting: the person or the program behind a request. It is a
// value and not a string, so that more can be added to it (the rights, the
// tenant) without changing what passes it on. ID is what created_by, updated_by
// and deleted_by hold, and the owner of an Idempotency-Key.
type Actor struct {
	ID string
	// Via is the agent that acts for ID, "" when ID acts themselves. z0 reads it from Principal.Via; it is kept in the
	// set of the writers of a record (Writers) and nowhere else.
	Via string
	// Anonymous marks a visitor: a request with no Authorization header under WithAnonymous. ID is "" then, as it is for stdio and for an
	// app with no middleware, which are not visitors.
	Anonymous bool
	// Kind is what z0 knows of the caller: the kind of the principal, narrowed where z0 carries it. The zero value is unknown.
	Kind Kind
	// Token is what the verified token of the request says beyond the actor; nil when the request has no token. A new Actor has none.
	Token *Token
	// Handler is the mark of the engine's own bookkeeping: the name of the handler whose write this is (z0.AsHandler, the api of a handler), "" for
	// every other request. Only code of z0 sets it: no header, token or caller outside the process can.
	Handler string
}

// Token is the part of a verified token a request keeps: its scopes, audience and claims, and whether z0 checks the scopes against the names of
// the schema (Check). The pointer keeps Actor comparable.
type Token struct {
	Scopes, Audience []string
	Claims           map[string]any
	Check            bool
}

// WithActor returns a context that names who is acting. Authentication
// middleware calls it.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom returns the actor named by ctx, and the zero Actor when none is.
func ActorFrom(ctx context.Context) Actor {
	a, _ := ctx.Value(actorKey{}).(Actor)
	return a
}

// InternalFrom is the name of the handler whose mark the requests under ctx carry (Actor.Handler), "" for any other request.
func InternalFrom(ctx context.Context) string { return ActorFrom(ctx).Handler }

// Unmarked is ctx with the handler mark of its actor cleared: a question, a network request and a person's own act are never the engine's own
// bookkeeping, whatever mark the context they came from carried.
func Unmarked(ctx context.Context) context.Context {
	a := ActorFrom(ctx)
	if a.Handler == "" {
		return ctx
	}
	a.Handler = ""
	return WithActor(ctx, a)
}

type coveredKey struct{}

// covered is the actor and the Via the row of an override covers: the request's own.
type covered struct{ actor, via string }

// WithCovered is ctx marked as the request of an override route, whose Do is the row's own operation: a Do as this actor and this Via asks
// no scope of the token (the row's scope was asked once, by AsOperation). Only core sets it, after AsOperation, for an override route.
// Law: Replay.override_do_is_inner
func WithCovered(ctx context.Context, actor, via string) context.Context {
	return context.WithValue(ctx, coveredKey{}, covered{actor, via})
}

// Covered is the actor and the Via WithCovered marked ctx with, and false for a context of no override.
func Covered(ctx context.Context) (actor, via string, ok bool) {
	c, ok := ctx.Value(coveredKey{}).(covered)
	return c.actor, c.via, ok
}

// StampOf is the time and the principal that a write under ctx is stamped with.
func StampOf(ctx context.Context) Stamp {
	a := ActorFrom(ctx)
	return Stamp{At: AtFrom(ctx), By: a.ID, Kind: a.Kind, Via: a.Via}
}

type atKey struct{}

// WithAt returns a context that carries the time of the request: the one it already carries, else now. The handler calls it
// once for each request, so the probe that draws a document and the write that answers with it read one instant.
func WithAt(ctx context.Context) context.Context {
	if _, ok := ctx.Value(atKey{}).(time.Time); ok {
		return ctx
	}
	return context.WithValue(ctx, atKey{}, time.Now())
}

// AtFrom returns the time of the request that ctx carries, and now for a context that carries none.
func AtFrom(ctx context.Context) time.Time {
	if t, ok := ctx.Value(atKey{}).(time.Time); ok {
		return t
	}
	return time.Now()
}

type requestIDKey struct{}

// WithRequestID returns a context that carries the id of the request: the one it already carries, else id. The handler calls it
// once for each request; the hook, the rule and the outbox message of every write of it see that one id.
func WithRequestID(ctx context.Context, id string) context.Context {
	if _, ok := ctx.Value(requestIDKey{}).(string); ok {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestIDFrom returns the id of the request that ctx carries, "" when it carries none.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// set writes prefix_at and prefix_by ("created", "updated", "deleted") into rec.
func (s Stamp) set(rec Record, prefix string) {
	rec[prefix+"_at"] = TimeText(s.At)
	if s.By != "" {
		rec[prefix+"_by"] = s.By
	} else {
		delete(rec, prefix+"_by")
	}
}

// The stamp functions say what each change does to the system fields, once, for
// every Store: create and update take rec over, the others return a new Record.

// StampCreate sets id, created_* and updated_* on rec. An id already in rec is the
// one the client chose (engine.PrepareCreate checked it); there is none otherwise.
func StampCreate(rec Record, by Stamp) Record {
	if rec["id"] == nil {
		rec["id"] = NewID()
	}
	setVersion(rec, 1)
	by.set(rec, "created")
	by.set(rec, "updated")
	for name, v := range map[string]string{"created_kind": string(by.Kind), "created_via": by.Via} {
		delete(rec, name)
		if v != "" {
			rec[name] = v
		}
	}
	return rec
}

// StampUpdate makes rec (the new user fields) the replacement of old: id and
// created_* are kept, updated_* is set. It takes rec over.
func StampUpdate(old, rec Record, by Stamp) Record {
	rec["id"] = old["id"]
	setVersion(rec, Version(old)+1)
	rec["created_at"] = old["created_at"]
	for _, name := range []string{"created_by", "created_kind", "created_via"} {
		if v, ok := old[name]; ok {
			rec[name] = v
		}
	}
	by.set(rec, "updated")
	return rec
}

// StampDelete returns old with deleted_* set.
func StampDelete(old Record, by Stamp) Record {
	rec := copyRecord(old)
	setVersion(rec, Version(old)+1)
	by.set(rec, "deleted")
	return rec
}

// StampRestore returns old with deleted_* cleared and updated_* set.
func StampRestore(old Record, by Stamp) Record {
	rec := copyRecord(old)
	setVersion(rec, Version(old)+1)
	delete(rec, "deleted_at")
	delete(rec, "deleted_by")
	by.set(rec, "updated")
	return rec
}

func copyRecord(r Record) Record {
	c := make(Record, len(r))
	maps.Copy(c, r)
	return c
}

// Version is the version of rec: 1 when created, one more after every write.
// It is the record's ETag.
func Version(rec Record) int64 {
	v, _ := rec["version"].(json.Number) // a record without one is version 0
	n, _ := v.Int64()
	return n
}

func setVersion(rec Record, v int64) { rec["version"] = json.Number(strconv.FormatInt(v, 10)) }

// NewRecord returns rec as a new record: id, version, created_* and updated_*
// set. It exists for the tests of a Store, which have to hand it complete records.
func NewRecord(rec Record, by Stamp) Record { return StampCreate(rec, by) }

// NewID returns a random UUID (version 4), never a time-ordered one (version 7): under SERIALIZABLE the page-level
// SIREAD locks of a key that grows put every new row on the right-edge leaf of its index, and pairs of concurrent
// writers then abort each other (200 of 200 pairs with a time-ordered id, 1 of 200 with a random one).
func NewID() string { return uuid.NewV4().String() }
