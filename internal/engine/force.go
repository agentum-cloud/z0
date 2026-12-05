// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

// Digest is the hex SHA-256 of s: what the operator log keeps in place of a value.
func Digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// StampRedacted writes the field redacted of every row of the settings resource r (deleted ones too) whose stamp differs from redacted(key),
// as by, in tx, each with its outbox event: what a reveal row reads follows the declarations of the release that starts, not those of the
// release that last wrote the row.
func StampRedacted(ctx context.Context, tx model.Tx, r model.Resource, redacted func(key string) bool, by model.Stamp) error {
	const page = 200
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: page, IncludeDeleted: true}
	for {
		rows, err := tx.List(r.Name, q)
		if err != nil {
			return err
		}
		for _, old := range rows {
			key, _ := old["key"].(string)
			want := redacted(key)
			if was, ok := old["redacted"].(bool); ok && was == want {
				continue
			}
			rec := maps.Clone(old)
			rec["redacted"] = want
			rec = model.StampUpdate(old, rec, by)
			if err := tx.Update(r.Name, rec); err != nil {
				return err
			}
			if err := emit(ctx, tx, r, model.OpUpdate, "", old, rec, by); err != nil {
				return err
			}
		}
		if len(rows) < page {
			return nil
		}
		last := rows[len(rows)-1]
		q.After = &model.Position{Value: last["created_at"], ID: fmt.Sprint(last["id"])}
	}
}

// ForceSetting writes value as the active override of key in the settings resource r, in the transaction tx and outside every rule and
// hook: the operator's way. A pending proposal of the row is cleared, the outbox event of the write (move "force", no actor) is emitted and
// one row of the operator log is appended, all in tx. It returns the digests of the value before (""
// when the key had no override in force) and after, never a value. A redacted value is often a low-entropy secret, so a digest of it
// would allow guessing offline: for redacted the row and the result hold no digest and the action says so.
func ForceSetting(ctx context.Context, tx model.Tx, r model.Resource, key, value, reason string, redacted bool, by model.Stamp) (oldDigest, newDigest string, err error) {
	rows, err := tx.List(r.Name, model.Query{Filters: []model.Where{{Field: "key", Type: model.String, Cmp: model.Eq, Value: key}},
		SortField: "created_at", SortType: model.Time, Limit: 2})
	if err != nil {
		return "", "", err
	}
	if len(rows) > 1 {
		return "", "", fmt.Errorf("engine: two live %s rows hold the key", r.Name)
	}
	var old, rec model.Record
	op := model.OpCreate
	if len(rows) == 1 {
		op, old = model.OpUpdate, rows[0]
		if s, _ := old["status"].(string); s == "active" {
			v, _ := old["value"].(string)
			oldDigest = Digest(v)
		}
		rec = model.Record{}
		for k, v := range old {
			rec[k] = v
		}
	} else {
		rec = model.Record{"key": key}
		if _, ok := r.Field("base"); ok { // the module's own creates set it: a reader without reveal is filtered on it
			rec["base"] = key
		}
	}
	rec["value"], rec["status"] = value, "active"
	if _, ok := r.Field("redacted"); ok { // the module's flag that a policy engine's reveal row reads: the declaration as of this write
		rec["redacted"] = redacted
	}
	for _, f := range []string{"proposed_value", "proposed_by", "proposed_via"} {
		if _, ok := r.Field(f); ok {
			rec[f] = nil
		}
	}
	if _, ok := r.Field("proposal"); ok {
		rec["proposal"] = "none"
	}
	if op == model.OpCreate {
		rec = model.StampCreate(rec, by)
		err = tx.Insert(r.Name, rec)
	} else {
		rec = model.StampUpdate(old, rec, by)
		err = tx.Update(r.Name, rec)
	}
	if err != nil {
		return "", "", err
	}
	if err := emit(ctx, tx, r, op, "force", old, rec, by); err != nil {
		return "", "", err
	}
	action := "settings.force"
	if redacted {
		oldDigest, action = "", "settings.force.redacted"
	} else {
		newDigest = Digest(value)
	}
	return oldDigest, newDigest, tx.AppendOperatorLog(model.OperatorLogRow{ID: model.NewID(), At: by.At, Actor: "operator", Kind: "system", Action: action,
		Key: key, OldDigest: oldDigest, NewDigest: newDigest, Reason: reason, RequestID: model.RequestIDFrom(ctx)})
}
