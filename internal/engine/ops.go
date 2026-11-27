// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package engine holds the rules of the API, written once against model.Tx: what a create, a replace, a delete, a restore and
// a patch do to a record and to its system fields, how a record is checked, and how the edges between records hold. Every
// Store runs them unchanged, inside its own transaction.
package engine

import (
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

// OpCreate stamps rec as new, checks the records it names, and inserts it.
func OpCreate(tx model.Tx, r model.Resource, rec model.Record, by model.Stamp) (model.Record, error) {
	rec = model.StampCreate(rec, by)
	if err := checkTargets(tx, r, rec); err != nil {
		return nil, err
	}
	if err := tx.Insert(r.Name, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// OpReplace makes rec (the new user fields) the record id; ok is false when
// there is no live record.
func OpReplace(tx model.Tx, r model.Resource, id string, rec model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, r.Name, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	rec = model.StampUpdate(old, rec, by)
	if err := checkTargets(tx, r, rec); err != nil {
		return nil, false, err
	}
	if err := update(tx, r.Name, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// OpPatch applies a merge patch to the live record id. The merged record
// is tested by Check, the way a whole record is; its error is an *Invalid.
func OpPatch(tx model.Tx, r model.Resource, id string, patch model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, r.Name, id)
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
	rec := model.StampUpdate(old, merged, by)
	if err := checkTargets(tx, r, rec); err != nil {
		return nil, false, err
	}
	if err := update(tx, r.Name, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// OpDelete hides the live record id.
func OpDelete(tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, r.Name, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	if err := checkNotNamed(tx, r, id); err != nil {
		return nil, false, err
	}
	rec := model.StampDelete(old, by)
	return rec, true, update(tx, r.Name, rec)
}

// OpRestore brings a deleted record back. A record that is not deleted is
// returned as it is: asking again for what is already so is not an error.
func OpRestore(tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := tx.Get(r.Name, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	if model.IsLive(old) {
		return old, true, nil
	}
	rec := model.StampRestore(old, by)
	if err := checkTargets(tx, r, rec); err != nil {
		return nil, false, err
	}
	if err := update(tx, r.Name, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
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
