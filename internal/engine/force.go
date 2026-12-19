// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

// StampSettings writes, in tx and as by, every row of the settings resource r (deleted ones too) for which want answers a member that differs
// from the row's (redacted, status), each in one update with its outbox event, so its version and ETag move: what a reveal row reads and
// whether an override is in force follow the declarations of the release that starts, not those of the release that last wrote the row.
func StampSettings(ctx context.Context, tx model.Tx, r model.Resource, want func(model.Record) map[string]any, by model.Stamp) error {
	const page = 200
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: page, IncludeDeleted: true}
	for {
		rows, err := tx.List(r.Name, q)
		if err != nil {
			return err
		}
		for _, old := range rows {
			w := want(old)
			if !differs(old, w) {
				continue
			}
			rec := maps.Clone(old)
			maps.Copy(rec, w)
			rec = model.StampUpdate(old, rec, by)
			if err := tx.Update(r.Name, rec); err != nil {
				return err
			}
			if err := Emit(ctx, tx, r, model.OpUpdate, "", old, rec, by); err != nil {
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

// differs says a member of w is not what old holds (a bool or a string: comparable).
func differs(old, w model.Record) bool {
	for k, v := range w {
		if old[k] != v {
			return true
		}
	}
	return false
}
