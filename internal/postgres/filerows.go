// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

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

var _ model.FileTx = (*pgTx)(nil)

// ClaimFile is the one conditional UPDATE of the law: the check and the write are one statement, never a read and then a write.
func (tx *pgTx) ClaimFile(file, actor, resource, id, field string, accept []string, maxSize int64) (bool, error) {
	ct, err := tx.q.Exec(tx.ctx, `UPDATE z0_files SET owner_resource = $2, owner_id = $3, owner_field = $4, released_at = NULL
		WHERE id = $1 AND owner_resource IS NULL AND created_by = $5 AND state = 'stored' AND content_type = ANY($6) AND size <= $7`, file, resource, id, field, actor, accept, maxSize)
	return err == nil && ct.RowsAffected() == 1, err
}

// ReleaseFile only frees the file: no byte is deleted.
func (tx *pgTx) ReleaseFile(file, resource, id, field string, at time.Time) error {
	_, err := tx.q.Exec(tx.ctx, `UPDATE z0_files SET owner_resource = NULL, owner_id = NULL, owner_field = NULL, released_at = $5
		WHERE id = $1 AND owner_resource = $2 AND owner_id = $3 AND owner_field = $4`, file, resource, id, field, at)
	return err
}

// FileMeta reads the stored rows among ids in one statement.
func (tx *pgTx) FileMeta(ids []string) (map[string]model.FileMeta, error) {
	rows, err := tx.q.Query(tx.ctx, `SELECT id, name, content_type, sha256, size FROM z0_files WHERE id = ANY($1) AND state = 'stored'`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]model.FileMeta{}
	for rows.Next() {
		var m model.FileMeta
		if err := rows.Scan(&m.ID, &m.Name, &m.ContentType, &m.SHA256, &m.Size); err != nil {
			return nil, err
		}
		out[m.ID] = m
	}
	return out, rows.Err()
}
