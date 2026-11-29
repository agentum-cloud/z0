// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
)

type table struct {
	r      model.Resource
	cols   map[string]bool     // column names
	unique map[string][]string // unique index name to its columns
	name   string              // quoted
	sel    string              // SELECT <columns> FROM <table>
	insert string
	update string // UPDATE: every column but id, WHERE id = $1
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
	recs, err := t.rows(tx.ctx, tx.q, false, t.sel+` WHERE "id" = $1`, u)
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
	_, err = tx.q.Exec(tx.ctx, t.insert, t.r.Values(rec)...)
	return t.fail(err)
}

func (tx *pgTx) Update(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	tag, err := tx.q.Exec(tx.ctx, t.update, t.r.Values(rec)...)
	if err != nil {
		return t.fail(err)
	}
	if tag.RowsAffected() == 0 {
		return model.ErrNotFound
	}
	return nil
}
