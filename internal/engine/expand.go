// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// Embedded is what ?expand= adds to a read: the target records of the expanded edges, by the name of the edge and then the id
// of the target. A target that is not in it is left out: the actor cannot get it, it is deleted, or the edge is null.
type Embedded map[string]map[string]model.Record

// embed reads the targets of edges for recs (at most model.MaxLimit records), in the transaction tx of the read. Each edge
// is asked as check A asks a target (canGet): the get scope of the TARGET's resource, once, never the source's scope or the
// list scope. Its targets are read in one query: the distinct ids of recs, AND that scope; deleted records are not read. A
// rule that refuses (a denial, an error, a panic, none while another resource has one) leaves the edge out, as does a
// target the scope hides; only an error of the database is an error.
func embed(ctx context.Context, tx model.Tx, r model.Resource, recs []model.Record, edges []model.Field) (Embedded, error) {
	if len(edges) == 0 {
		return nil, nil
	}
	out := Embedded{}
	for _, f := range edges {
		t := r.Peers[f.Target]
		t.Peers = r.Peers // a peer has none of its own
		fs, can, err := canGet(ctx, tx, t)
		if err != nil {
			return nil, err
		}
		got := map[string]model.Record{}
		out[model.EdgeName(f)] = got
		var ids []string
		for _, rec := range recs {
			if id, _ := rec[f.Name].(string); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		for can && len(ids) > 0 {
			vals := make([]any, len(ids))
			for i, id := range ids {
				vals[i] = id
			}
			found, err := tx.List(t.Name, model.Query{
				Filters:   slices.Concat([]model.Filter{{Field: "id", Type: model.Ref, Op: model.In, Value: vals}}, fs),
				SortField: "created_at", SortType: model.Time, Limit: len(ids),
			})
			if err != nil {
				return nil, err
			}
			for _, rec := range found {
				id, _ := rec["id"].(string)
				got[id] = rec
				ids = slices.DeleteFunc(ids, func(x string) bool { return x == id })
			}
			if listSize(found) <= model.PageBytes { // a store stops reading at 8 MiB: read the ids it left
				break
			}
		}
	}
	return out, nil
}
