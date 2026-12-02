// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

var _ model.FileStore = (*Store)(nil)

// NewFile writes the row of an upload pending, with no bytes: the chunks and the sum come after.
func (s *Store) NewFile(ctx context.Context, f model.FileRow) error {
	return s.run(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO z0_files (id, name, content_type, size, sha256, created_by, created_at, state) VALUES ($1, $2, $3, 0, '', $4, $5, 'pending')`,
			f.ID, f.Name, f.ContentType, f.CreatedBy, f.CreatedAt)
		return err
	})
}

// StoreFile sets the row stored, only while it is pending.
func (s *Store) StoreFile(ctx context.Context, id string, size int64, sum string) error {
	return s.run(ctx, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `UPDATE z0_files SET state = 'stored', size = $2, sha256 = $3 WHERE id = $1 AND state = 'pending'`, id, size, sum)
		if err == nil && ct.RowsAffected() == 0 {
			err = model.ErrFileNotPending
		}
		return err
	})
}

// DropFile deletes the row; its chunks go with it (the foreign key cascades).
func (s *Store) DropFile(ctx context.Context, id string) error {
	return s.run(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM z0_files WHERE id = $1`, id)
		return err
	})
}

// DefaultStorage is the PostgreSQL storage of the store.
func (s *Store) DefaultStorage() model.Storage { return s.Files() }
