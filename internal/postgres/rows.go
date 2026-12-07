// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"fmt"
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

type table struct {
	r       model.Resource
	cols    map[string]bool     // column names
	unique  map[string][]string // unique index name to its columns
	name    string              // quoted
	all     []string            // the columns sel selects, in the order of r.Columns()
	sel     string              // SELECT <columns> FROM <table>
	insert  string              // INSERT of the columns z0 writes, RETURNING every column
	update  string              // UPDATE: every column z0 writes but id, WHERE id = $1, RETURNING every column
	written []int               // the positions in the columns of the ones z0 writes (a Generated field's is not)
}

func (s *Store) table(resource string) (*table, error) {
	t := s.tables[resource]
	if t == nil {
		return nil, fmt.Errorf("postgres: unknown resource %q", resource)
	}
	return t, nil
}

func (tx *pgTx) Get(resource, id string) (model.Record, bool, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, false, err
	}
	u, ok := model.UUIDBytes(id)
	if !ok {
		return nil, false, nil
	}
	recs, err := t.rows(tx.ctx, tx.q, false, nil, t.sel+` WHERE "id" = $1`, u)
	if err != nil || len(recs) == 0 {
		return nil, false, err
	}
	return recs[0], true, nil
}

// GetForShare is Get that holds a share lock on the row until the transaction ends: a write of it waits, so what the caller read is what it acts on.
func (tx *pgTx) GetForShare(resource, id string) (model.Record, bool, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, false, err
	}
	u, ok := model.UUIDBytes(id)
	if !ok {
		return nil, false, nil
	}
	recs, err := t.rows(tx.ctx, tx.q, false, nil, t.sel+` WHERE "id" = $1 FOR SHARE`, u)
	if err != nil || len(recs) == 0 {
		return nil, false, err
	}
	return recs[0], true, nil
}

func (tx *pgTx) Insert(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	return t.store(tx, t.insert, rec)
}

func (tx *pgTx) Update(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	return t.store(tx, t.update, rec)
}

// store runs a write that returns the row the database stored and leaves rec as that row: a value a trigger or a generated column
// gave is in the answer, its ETag and its outbox message. No row is the record gone (ErrNotFound; an INSERT always has one).
func (t *table) store(tx *pgTx, sql string, rec model.Record) error {
	all := t.r.Values(rec)
	args := make([]any, len(t.written))
	for i, c := range t.written {
		args[i] = all[c]
	}
	stored, err := t.rows(tx.ctx, tx.q, false, nil, sql, args...)
	if err != nil {
		return t.fail(err)
	}
	if len(stored) == 0 {
		return model.ErrNotFound
	}
	clear(rec)
	maps.Copy(rec, stored[0])
	return nil
}
