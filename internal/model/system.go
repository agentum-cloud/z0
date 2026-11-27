// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
	"uuid"
)

// SystemFields are added to every resource by z0. The Store sets them, the
// client cannot write them, and a resource cannot declare a field of the same name.
var SystemFields = []struct {
	Name   string
	Schema map[string]any
	typ    string // the PostgreSQL type of the column
	null   bool   // the column may be NULL
	codec  codec
}{
	{"id", map[string]any{"type": "string", "format": "uuid"}, "uuid", false, uuidCodec},
	{"version", map[string]any{"type": "integer", "format": "int64"}, "bigint", false, intCodec},
	{"created_at", map[string]any{"type": "string", "format": "date-time"}, "timestamptz", false, timeCodec},
	{"updated_at", map[string]any{"type": "string", "format": "date-time"}, "timestamptz", false, timeCodec},
	{"created_by", map[string]any{"type": "string"}, "text", true, plain},
	{"updated_by", map[string]any{"type": "string"}, "text", true, plain},
	{"deleted_at", map[string]any{"type": "string", "format": "date-time"}, "timestamptz", true, timeCodec},
	{"deleted_by", map[string]any{"type": "string"}, "text", true, plain},
}

// StripSystem removes the system fields a client sent; they are read-only.
func StripSystem(rec Record) {
	for _, f := range SystemFields {
		delete(rec, f.Name)
	}
}

// Stamp says who changed a record and when; the Store writes it into the system fields.
type Stamp struct {
	At time.Time
	By string // "" when the request has no actor
}

type actorKey struct{}

// Actor is who is acting: the person or the program behind a request. It is a
// value and not a string, so that more can be added to it (the rights, the
// tenant) without changing what passes it on. ID is what created_by, updated_by
// and deleted_by hold, and the owner of an Idempotency-Key.
type Actor struct {
	ID string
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

func StampOf(req *http.Request) Stamp {
	return Stamp{At: time.Now(), By: ActorFrom(req.Context()).ID}
}

// set writes prefix_at and prefix_by ("created", "updated", "deleted") into rec.
func (s Stamp) set(rec Record, prefix string) {
	rec[prefix+"_at"] = s.At.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano) // what timestamptz keeps
	if s.By != "" {
		rec[prefix+"_by"] = s.By
	} else {
		delete(rec, prefix+"_by")
	}
}

// The stamp functions say what each change does to the system fields, once, for
// every Store: create and update take rec over, the others return a new Record.

// StampCreate sets id, created_* and updated_* on rec.
func StampCreate(rec Record, by Stamp) Record {
	rec["id"] = newID()
	setVersion(rec, 1)
	by.set(rec, "created")
	by.set(rec, "updated")
	return rec
}

// StampUpdate makes rec (the new user fields) the replacement of old: id and
// created_* are kept, updated_* is set. It takes rec over.
func StampUpdate(old, rec Record, by Stamp) Record {
	rec["id"] = old["id"]
	setVersion(rec, Version(old)+1)
	rec["created_at"] = old["created_at"]
	if v, ok := old["created_by"]; ok {
		rec["created_by"] = v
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
	for k, v := range r {
		c[k] = v
	}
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

// newID returns a random UUID (version 4), never a time-ordered one (version 7): under SERIALIZABLE the page-level
// SIREAD locks of a key that grows put every new row on the right-edge leaf of its index, and pairs of concurrent
// writers then abort each other (200 of 200 pairs with a time-ordered id, 1 of 200 with a random one).
func newID() string { return uuid.NewV4().String() }
