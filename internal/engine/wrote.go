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
	who := model.ActorFrom(ctx)
	if who.ID == "" { // no principal in ctx (a signup): the module says who, and it is a person
		who = model.Actor{ID: req.Actor}
		if who.ID != "" {
			who.Kind = model.KindPerson
		}
	}
	ctx = model.WithActor(ctx, who)
	q := request(ctx, r, req.Op)
	q.At, q.Outer = at, nil
	ms, err := messages(ctx, tx, r, req.Op, derived(ctx, r, old, rec), old, rec, model.Stamp{At: at, By: who.ID}, q, true)
	if err != nil {
		return err
	}
	return b.EnqueueAll(ms)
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
