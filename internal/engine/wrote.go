// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// batcher is a Tx that writes all the rows of one write with one statement (the PostgreSQL one).
type batcher interface {
	EnqueueAll(ms []model.Message) error
}

// Wrote leaves the outbox rows of a write that a module made with its own SQL, in the transaction tx of that write: what emit does for a write
// of core, with the same request for Match. The module names the Resource, the Op, the id (of Old or New) and Old, the record before; core
// reads New from tx and takes the rest from ctx and from the stored row, so what a module says of them changes nothing: the request id, the
// actor (ctx's, else req.Actor as a person), Via, Kind, Internal and Handler, Move (derived as core does), At (the row's updated_at,
// deleted_at for a delete), and no Outer, Writers or IncludeDeleted. Old keeps only the declared and system fields, and a version that is
// not New's minus one (a create has no Old) is an error. When r has no handler it returns nil before it reads anything. Otherwise it
// issues one statement whatever the Matches answer, so that the time a write takes tells nothing of them. A handler whose Match panics (or
// answers a tag that cannot be kept) gets no row, is logged once as a core write logs it, and does not fail Wrote: the write is the module's, and
// a signup that failed for a new address only would tell it from a taken one. The other handlers keep their rows.
func Wrote(ctx context.Context, tx model.Tx, r model.Resource, req model.Request) error {
	switch req.Op {
	case model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore:
	default:
		return fmt.Errorf("z0.Wrote: the Op %q is not a write", req.Op)
	}
	if len(r.Outbox) == 0 {
		return nil
	}
	b, ok := tx.(batcher)
	if !ok {
		return errors.New("z0.Wrote: the transaction is not one of the PostgreSQL store")
	}
	id, _ := req.Old["id"].(string)
	if nid, _ := req.New["id"].(string); id == "" {
		id = nid
	} else if nid != "" && nid != id {
		return errors.New("z0.Wrote: Old and New name two records")
	}
	if _, ok := model.UUIDBytes(id); !ok {
		return errors.New("z0.Wrote: the request names no record id (the id member of Old or New)")
	}
	rec, ok, err := tx.Get(r.Name, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("z0.Wrote: no %s record %s in the transaction", r.Name, id)
	}
	old, err := oldOf(r, req, rec)
	if err != nil {
		return err
	}
	col := "updated_at"
	if req.Op == model.OpDelete {
		col = "deleted_at"
	}
	text, _ := rec[col].(string)
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return fmt.Errorf("z0.Wrote: the %s of the %s record is not a time: %q", col, r.Name, text)
	}
	ms, err := wroteMessages(ctx, tx, r, req, old, rec, at)
	if err != nil {
		return err
	}
	return b.EnqueueAll(ms)
}

// PadWrote does for a made-up create what Wrote does for a real one, and writes nothing: the same read of the record (of an id nothing holds),
// the same Matches of the same handlers on a record of the shape of a stored one (a new id, version 1, the instant of the request, every
// declared field of r that a create does not leave NULL with its Default or a made-up value of its type (a Generated field too: the database gives
// it a value), no key for an Optional field with no Default that is not Generated, created_by, created_kind and created_via of the actor Wrote takes
// (ctx's, else req.Actor as a person; "" is no key) as the store stamps a create, and the members of req.New as the module gave them, a nil one meaning NULL), so whatever a Match reads, it
// reads here as it reads for the real write, and the one statement of the rows, issued with none. A module whose write is not made (a taken
// address of a sign-up) calls it with the values its real write sets, so the two cases ask the database the same by construction, not by a
// count of padding reads. Only a create is padded.
func PadWrote(ctx context.Context, tx model.Tx, r model.Resource, req model.Request) error {
	if req.Op != model.OpCreate {
		return fmt.Errorf("z0.PadWrote: the Op %q is not a create", req.Op)
	}
	if len(r.Outbox) == 0 {
		return nil
	}
	b, ok := tx.(batcher)
	if !ok {
		return errors.New("z0.PadWrote: the transaction is not one of the PostgreSQL store")
	}
	id := model.NewID() // no record has it: the read finds none, as the real one reads the row just written
	if _, _, err := tx.Get(r.Name, id); err != nil {
		return err
	}
	at := model.AtFrom(ctx)
	stamp := at.UTC().Format(time.RFC3339Nano)
	rec := model.Record{}
	for _, f := range r.Fields { // the shape of the stored row: a field the insert gives a value is there, one it leaves NULL is not (as FromValues reads NULL)
		if v := padValue(f); v != nil {
			rec[f.Name] = v
		}
	}
	who := wroteActor(ctx, req)
	for k, v := range map[string]string{"created_by": who.ID, "created_kind": string(who.Kind), "created_via": who.Via} { // as StampCreate stamps a create; "" is NULL, no key
		if v != "" {
			rec[k] = v
		}
	}
	for k, v := range req.New { // what the module says (a sign-up's address) is kept as it is; a nil is a NULL, which a stored record has no key for
		if v == nil {
			delete(rec, k)
		} else {
			rec[k] = v
		}
	}
	rec["id"], rec["version"], rec["created_at"], rec["updated_at"] = id, json.Number("1"), stamp, stamp
	if _, err := wroteMessages(ctx, tx, r, req, nil, rec, at); err != nil {
		return err
	}
	return b.EnqueueAll(nil)
}

// padValues are made-up values that no stored record is meant to hold, one for each type that is no text: a Match told of them reads a value of
// the kind it reads from a real record, never a real one. A text field takes its first Enum value, else "".
var padValues = map[model.Type]any{
	model.Int: json.Number("0"), model.Bool: false, model.Time: "1970-01-01T00:00:00Z", model.Date: "1970-01-01", model.Decimal: "0",
	model.Email: "pad@example.invalid", model.Phone: "+10000000000", model.URL: "https://pad.invalid", model.Domain: "pad.invalid",
	model.IP: "0.0.0.0", model.CIDR: "0.0.0.0/0", model.Ref: "00000000-0000-4000-8000-000000000000", model.File: "00000000-0000-4000-8000-000000000000",
}

// padValue is the value of the field f in the record of PadWrote, as a create leaves it: its Default when it has one (what the create gives a
// field the body has none for), nil for an Optional field with none (the column stays NULL, and a stored record has no key for it), else a
// made-up value of its type (a JSON field: an empty object), a Generated field too: the database gives it a value that core cannot know here.
func padValue(f model.Field) any {
	switch {
	case f.Default != nil:
		switch d := f.Default.(type) {
		case int:
			return json.Number(strconv.Itoa(d))
		case int64:
			return json.Number(strconv.FormatInt(d, 10))
		}
		return f.Default
	case f.Optional && !f.Generated: // a Generated field is Optional too, but the database gives it a value, which a real Match reads
		return nil
	case len(f.Enum) > 0:
		return f.Enum[0]
	case f.Type == model.JSON:
		return map[string]any{}
	}
	if v, ok := padValues[f.Type]; ok {
		return v
	}
	return ""
}

// wroteMessages are the rows of a module's write at the instant at, for the Matches of r's handlers: the actor is ctx's, else req.Actor as a person.
func wroteMessages(ctx context.Context, tx model.Tx, r model.Resource, req model.Request, old, rec model.Record, at time.Time) ([]model.Message, error) {
	who := wroteActor(ctx, req)
	ctx = model.WithActor(ctx, who)
	q := request(ctx, r, req.Op)
	q.At, q.Outer = at, nil
	return messages(ctx, tx, r, req.Op, derived(ctx, r, old, rec), old, rec, model.Stamp{At: at, By: who.ID}, q, true)
}

// wroteActor is who a module's write is made by: the principal of ctx, else req.Actor as a person (no principal in ctx: a signup, where the
// module says who).
func wroteActor(ctx context.Context, req model.Request) model.Actor {
	who := model.ActorFrom(ctx)
	if who.ID == "" {
		who = model.Actor{ID: req.Actor}
		if who.ID != "" {
			who.Kind = model.KindPerson
		}
	}
	return who
}

// oldOf is the record before a write as Match gets it: nil for a create (which has no Old), else what the module gave, cut to the declared and
// system fields (a key a JOIN added, a hash, a code is not Match's to see) with its version as the store writes it, and checked to be the
// record before rec: its id, and its version one less.
func oldOf(r model.Resource, req model.Request, rec model.Record) (model.Record, error) {
	if req.Op == model.OpCreate {
		if len(req.Old) != 0 || model.Version(rec) != 1 {
			return nil, errors.New("z0.Wrote: a create has no Old, and the record is at version 1")
		}
		return nil, nil
	}
	old := model.Record{}
	for _, sf := range model.SystemFields {
		if v, ok := req.Old[sf.Name]; ok {
			old[sf.Name] = v
		}
	}
	for _, f := range r.Fields {
		if v, ok := req.Old[f.Name]; ok {
			old[f.Name] = v
		}
	}
	v, ok := versionOf(old["version"])
	if !ok || v != model.Version(rec)-1 {
		return nil, fmt.Errorf("z0.Wrote: the Old of the %s write is at version %v, the record at %d: Old is the record before the write, and the write adds one", r.Name, old["version"], model.Version(rec))
	}
	old["version"] = json.Number(strconv.FormatInt(v, 10))
	if id, _ := old["id"].(string); id != rec["id"] {
		return nil, errors.New("z0.Wrote: Old is not the record written")
	}
	return old, nil
}

// versionOf is a version a module may hold in any integer type, or as the json.Number a store's record has.
func versionOf(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	}
	return 0, false
}
