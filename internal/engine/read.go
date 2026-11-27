// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/agentum-cloud/z0/internal/model"
)

// Get reads the record id of r in a read-only transaction of s. A deleted record
// is found only when withDeleted says so (a hypermedia document offers its restore).
func Get(ctx context.Context, s model.Store, r model.Resource, id string, withDeleted bool) (rec model.Record, ok bool, err error) {
	err = s.View(ctx, func(tx model.Tx) (err error) {
		if withDeleted {
			rec, ok, err = tx.Get(r.Name, id)
		} else {
			rec, ok, err = GetLive(tx, r.Name, id)
		}
		return
	})
	return
}

// List reads one page of r, as q says, in a read-only transaction of s.
func List(ctx context.Context, s model.Store, r model.Resource, q model.Query) (recs []model.Record, err error) {
	err = s.View(ctx, func(tx model.Tx) (err error) {
		recs, err = tx.List(r.Name, q)
		return
	})
	return
}
