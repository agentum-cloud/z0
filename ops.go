package z0

// The rules of the API, written once against Tx: what a create, a replace, a
// delete, a restore and a patch do to a record and to its system fields. Every
// Store runs them unchanged, inside its own transaction.

// invalid is a request the data cannot take, such as a patched record that
// fails its checks. The handler answers it with 400.
type invalid struct{ msg string }

func (e *invalid) Error() string { return e.msg }

func isLive(rec Record) bool { return rec["deleted_at"] == nil }

// getLive returns the record when it exists and is not deleted.
func getLive(tx Tx, resource, id string) (Record, bool, error) {
	rec, ok, err := tx.Get(resource, id)
	if err != nil || !ok || !isLive(rec) {
		return nil, false, err
	}
	return rec, true, nil
}

// checkVersion is the If-Match test: ifMatch 0 means no condition.
func checkVersion(old Record, ifMatch int64) error {
	if ifMatch != 0 && version(old) != ifMatch {
		return errPreconditionFailed
	}
	return nil
}

func opCreate(tx Tx, resource string, rec Record, by Stamp) (Record, error) {
	rec = stampCreate(rec, by)
	if err := tx.Insert(resource, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// opReplace makes rec (the new user fields) the record id; ok is false when
// there is no live record.
func opReplace(tx Tx, resource, id string, rec Record, by Stamp, ifMatch int64) (Record, bool, error) {
	old, ok, err := getLive(tx, resource, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	rec = stampUpdate(old, rec, by)
	if err := tx.Update(resource, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// opPatch applies a merge patch to the live record id. check tests the merged
// record the way a whole record is tested; its error is an *invalid.
func opPatch(tx Tx, resource, id string, patch Record, check func(Record) error, by Stamp, ifMatch int64) (Record, bool, error) {
	old, ok, err := getLive(tx, resource, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	merged := Record(mergePatch(old, patch, true)) // a copy: a stored record is never changed in place
	stripSystem(merged)                            // the stamp sets them again
	if err := check(merged); err != nil {
		return nil, false, &invalid{err.Error()}
	}
	for k, v := range merged {
		if v == nil { // a null that survived the check removes the member
			delete(merged, k)
		}
	}
	rec := stampUpdate(old, merged, by)
	if err := tx.Update(resource, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// opDelete hides the live record id.
func opDelete(tx Tx, resource, id string, by Stamp, ifMatch int64) (bool, error) {
	old, ok, err := getLive(tx, resource, id)
	if err != nil || !ok {
		return false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return false, err
	}
	return true, tx.Update(resource, stampDelete(old, by))
}

// opRestore brings a deleted record back. A record that is not deleted is
// returned as it is: asking again for what is already so is not an error.
func opRestore(tx Tx, resource, id string, by Stamp, ifMatch int64) (Record, bool, error) {
	old, ok, err := tx.Get(resource, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	if isLive(old) {
		return old, true, nil
	}
	rec := stampRestore(old, by)
	if err := tx.Update(resource, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// mergePatch applies the JSON Merge Patch of RFC 7396 to target and returns the
// result, leaving target alone: an object member is merged into the member of
// target, any other value replaces it, and null removes it. At the top level null
// stays as a nil value, so the check can say a required field cannot be removed.
func mergePatch(target, patch map[string]any, top bool) map[string]any {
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
			out[k] = mergePatch(base, pv, false)
		default:
			out[k] = v
		}
	}
	return out
}
