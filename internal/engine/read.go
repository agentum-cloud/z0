// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// Get reads the record id of r in a read-only transaction of s. A deleted record
// is found only when withDeleted says so (a hypermedia document offers its restore). A record outside the scope
// of the actor is not found, as one that is not there.
func Get(ctx context.Context, s model.Store, r model.Resource, id string, withDeleted bool) (rec model.Record, ok bool, err error) {
	err = s.View(ctx, func(tx model.Tx) (err error) {
		sc, err := scope(ctx, tx, r, model.ActionGet, withDeleted)
		if err != nil {
			return err
		}
		if withDeleted {
			rec, ok, err = tx.Get(r.Name, id)
		} else {
			rec, ok, err = GetLive(tx, r.Name, id)
		}
		if ok && !model.Matches(sc, rec) {
			rec, ok = nil, false
		}
		return
	})
	return
}

// InvalidCursor is a cursor List cannot continue from.
type InvalidCursor struct{ error }

// List reads one page of r, as q says, in a read-only transaction of s, after the position the cursor holds (none when it
// is ""). The scope of the actor is ANDed to the filters of q, and bound, with them, into the cursor: bound is what a
// cursor made from the page is to be bound to with model.EncodeCursor. A cursor made for other filters, a policy that has
// changed among them, is not valid.
func List(ctx context.Context, s model.Store, r model.Resource, q model.Query, cursor string) (recs []model.Record, bound []model.Filter, err error) {
	err = s.View(ctx, func(tx model.Tx) (err error) {
		sc, err := scope(ctx, tx, r, model.ActionList, q.IncludeDeleted)
		if err != nil {
			return err
		}
		q.Filters = slices.Concat(q.Filters, sc)
		bound = q.Filters
		if cursor != "" {
			pos, err := model.DecodeCursor(cursor, q.SortField, q.SortType, q.Desc, q.Filters)
			if err != nil {
				return &InvalidCursor{err}
			}
			q.After = pos
		}
		recs, err = tx.List(r.Name, q)
		return
	})
	return
}
