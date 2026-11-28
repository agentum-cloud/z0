// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package engine holds the rules of the API, written once against model.Tx: what a create, a replace, a delete, a restore and
// a patch do to a record and to its system fields, how a record is checked, and how the edges between records hold. Every
// Store runs them unchanged, inside its own transaction.
package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
)

import "github.com/agentum-cloud/z0/internal/model"

// GetLive returns the record when it exists and is not deleted.
func GetLive(tx model.Tx, resource, id string) (model.Record, bool, error) {
	rec, ok, err := tx.Get(resource, id)
	if err != nil || !ok || !model.IsLive(rec) {
		return nil, false, err
	}
	return rec, true, nil
}

// checkVersion is the If-Match test: ifMatch 0 means no condition.
func checkVersion(old model.Record, ifMatch int64) error {
	if ifMatch != 0 && model.Version(old) != ifMatch {
		return model.ErrPreconditionFailed
	}
	return nil
}

// update is tx.Update after a read of the same record in the same transaction. Under SERIALIZABLE the record cannot have gone
// between the two, so an ErrNotFound is a broken invariant: it is returned as a plain error (the cause is kept as text, not
// wrapped), which the API answers with a logged 500, not a 404.
func update(tx model.Tx, resource string, rec model.Record) error {
	err := tx.Update(resource, rec)
	if errors.Is(err, model.ErrNotFound) {
		return fmt.Errorf("engine: the %s record read in this transaction is gone on update: %v", resource, err)
	}
	return err
}

// emit enqueues the message of a write that succeeded, in the transaction of the write: it is the one place the outbox is
// written, so every Op below ends with it and a refused write (which returns before) leaves nothing. The message holds
// ids and metadata, never the record's data. It does nothing when no handler is registered (the resource says so).
func emit(tx model.Tx, r model.Resource, op model.Action, rec model.Record, by model.Stamp) error {
	if !r.Outbox {
		return nil
	}
	id, _ := rec["id"].(string)
	return tx.Enqueue(model.Message{ID: model.NewID(), Resource: r.Name, RecordID: id, Op: string(op), Version: model.Version(rec), Actor: by.By, At: by.At})
}

// commit is the one end of every write: the new record rec must be within the scope sc (nil for a delete and a restore: the
// actor sees the old record, which is enough), it names only records the actor can see (not for a delete), and it is then
// stored (inserted for a create, else updated) and its message enqueued.
func commit(ctx context.Context, tx model.Tx, r model.Resource, op model.Action, sc []model.Filter, rec model.Record, by model.Stamp) (model.Record, error) {
	if !model.Matches(sc, rec) {
		return nil, &model.Refusal{Resource: r.Name}
	}
	if op != model.ActionDelete {
		if err := checkTargets(ctx, tx, r, rec); err != nil {
			return nil, err
		}
	}
	var err error
	if op == model.ActionCreate {
		err = tx.Insert(r.Name, rec)
	} else {
		err = update(tx, r.Name, rec)
	}
	if err != nil {
		return nil, err
	}
	return rec, emit(tx, r, op, rec, by)
}

// done is the answer of an operation on a record that exists: what its commit returned, and true when it returned the record
// (it does so also with the error of emit, as the operations always did).
func done(rec model.Record, err error) (model.Record, bool, error) {
	return rec, rec != nil, err
}

// OpCreate stamps rec as new and commits it.
func OpCreate(ctx context.Context, tx model.Tx, r model.Resource, rec model.Record, by model.Stamp) (model.Record, error) {
	sc, err := scope(ctx, tx, r, model.ActionCreate, false)
	if err != nil {
		return nil, err
	}
	return commit(ctx, tx, r, model.ActionCreate, sc, model.StampCreate(rec, by), by)
}

// target is the record id of r the operation op works on, as its scope shows it: ok is false when there is none that is live
// (for a restore, any) or the actor cannot see it, which look the same. sc is the scope, for the check of the new record.
func target(ctx context.Context, tx model.Tx, r model.Resource, op model.Action, id string) (old model.Record, sc []model.Filter, ok bool, err error) {
	if sc, err = scope(ctx, tx, r, op, false); err != nil {
		return nil, nil, false, err
	}
	if op == model.ActionRestore {
		old, ok, err = tx.Get(r.Name, id)
	} else {
		old, ok, err = GetLive(tx, r.Name, id)
	}
	if err != nil || !ok || !model.Matches(sc, old) {
		return nil, nil, false, err
	}
	return old, sc, true, nil
}

// OpReplace makes rec (the new user fields) the record id; ok is false when
// there is no live record the actor can see.
func OpReplace(ctx context.Context, tx model.Tx, r model.Resource, id string, rec model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, sc, ok, err := target(ctx, tx, r, model.ActionReplace, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	return done(commit(ctx, tx, r, model.ActionReplace, sc, model.StampUpdate(old, rec, by), by))
}

// OpPatch applies a merge patch to the live record id. The merged record
// is tested by Check, the way a whole record is; its error is an *Invalid.
func OpPatch(ctx context.Context, tx model.Tx, r model.Resource, id string, patch model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, sc, ok, err := target(ctx, tx, r, model.ActionPatch, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	merged := model.Record(MergePatch(old, patch, true)) // a copy: a stored record is never changed in place
	model.StripSystem(merged)                            // the stamp sets them again
	if err := Check(r, merged); err != nil {
		return nil, false, err
	}
	for k, v := range merged {
		if v == nil { // a null that survived the check removes the member
			delete(merged, k)
		}
	}
	return done(commit(ctx, tx, r, model.ActionPatch, sc, model.StampUpdate(old, merged, by), by))
}

// OpDelete hides the live record id.
func OpDelete(ctx context.Context, tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, _, ok, err := target(ctx, tx, r, model.ActionDelete, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	if err := checkNotNamed(tx, r, id); err != nil {
		return nil, false, err
	}
	return done(commit(ctx, tx, r, model.ActionDelete, nil, model.StampDelete(old, by), by))
}

// OpRestore brings a deleted record back. A record that is not deleted is
// returned as it is: asking again for what is already so is not an error. The record it makes live
// is not tested against the scope: the actor has to see the deleted one.
func OpRestore(ctx context.Context, tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, _, ok, err := target(ctx, tx, r, model.ActionRestore, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	if model.IsLive(old) {
		return old, true, nil
	}
	return done(commit(ctx, tx, r, model.ActionRestore, nil, model.StampRestore(old, by), by))
}

// MergePatch applies the JSON Merge Patch of RFC 7396 to target and returns the
// result, leaving target alone: an object member is merged into the member of
// target, any other value replaces it, and null removes it. At the top level null
// stays as a nil value, so the check can say a required field cannot be removed.
func MergePatch(target, patch map[string]any, top bool) map[string]any {
	out := make(map[string]any, len(target))
	maps.Copy(out, target)
	for k, v := range patch {
		switch pv := v.(type) {
		case nil:
			if top {
				out[k] = nil
			} else {
				delete(out, k)
			}
		case map[string]any:
			base, _ := out[k].(map[string]any)
			out[k] = MergePatch(base, pv, false)
		default:
			out[k] = v
		}
	}
	return out
}
