// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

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
