// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import "github.com/agentum-cloud/z0/internal/model"

// The rules of the API, written once against Tx: what a create, a replace, a
// delete, a restore and a patch do to a record and to its system fields. Every
// Store runs them unchanged, inside its own transaction.

func IsLive(rec model.Record) bool { return rec["deleted_at"] == nil }

// getLive returns the record when it exists and is not deleted.
func GetLive(tx model.Tx, resource, id string) (model.Record, bool, error) {
	rec, ok, err := tx.Get(resource, id)
	if err != nil || !ok || !IsLive(rec) {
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

func OpCreate(tx model.Tx, resource string, rec model.Record, by model.Stamp) (model.Record, error) {
	rec = model.StampCreate(rec, by)
	if err := tx.Insert(resource, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// opReplace makes rec (the new user fields) the record id; ok is false when
// there is no live record.
func OpReplace(tx model.Tx, resource, id string, rec model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, resource, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	rec = model.StampUpdate(old, rec, by)
	if err := tx.Update(resource, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// opPatch applies a merge patch to the live record id. check tests the merged
// record the way a whole record is tested; its error is an *invalid.
func OpPatch(tx model.Tx, resource, id string, patch model.Record, check func(model.Record) error, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, resource, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	merged := model.Record(MergePatch(old, patch, true)) // a copy: a stored record is never changed in place
	model.StripSystem(merged)                            // the stamp sets them again
	if err := check(merged); err != nil {
		return nil, false, err
	}
	for k, v := range merged {
		if v == nil { // a null that survived the check removes the member
			delete(merged, k)
		}
	}
	rec := model.StampUpdate(old, merged, by)
	if err := tx.Update(resource, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// opDelete hides the live record id.
func OpDelete(tx model.Tx, resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, resource, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	rec := model.StampDelete(old, by)
	return rec, true, tx.Update(resource, rec)
}

// opRestore brings a deleted record back. A record that is not deleted is
// returned as it is: asking again for what is already so is not an error.
func OpRestore(tx model.Tx, resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	old, ok, err := tx.Get(resource, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	if IsLive(old) {
		return old, true, nil
	}
	rec := model.StampRestore(old, by)
	if err := tx.Update(resource, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// mergePatch applies the JSON Merge Patch of RFC 7396 to target and returns the
// result, leaving target alone: an object member is merged into the member of
// target, any other value replaces it, and null removes it. At the top level null
// stays as a nil value, so the check can say a required field cannot be removed.
func MergePatch(target, patch map[string]any, top bool) map[string]any {
	out := make(map[string]any, len(target))
	for k, v := range target {
		out[k] = v
	}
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
