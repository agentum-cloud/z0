// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore

import (
	"context"
	"sync"

	"github.com/agentum-cloud/z0/internal/model"
)

// fileRows are the rows of z0_files the memory store keeps, by id, with the state of each.
type fileRows struct {
	mu      sync.Mutex
	rows    map[string]*fileRow
	storage *Files
}

type fileRow struct {
	model.FileRow
	state string
	size  int64
	sum   string
}

var _ model.FileStore = (*memStore)(nil)

func (s *memStore) fileRows() *fileRows {
	s.filesOnce.Do(func() { s.files = &fileRows{rows: map[string]*fileRow{}, storage: NewFiles()} })
	return s.files
}

// NewFile writes the row pending.
func (s *memStore) NewFile(_ context.Context, f model.FileRow) error {
	fr := s.fileRows()
	fr.mu.Lock()
	defer fr.mu.Unlock()
	fr.rows[f.ID] = &fileRow{FileRow: f, state: model.FilePending}
	return nil
}

// StoreFile sets the row stored, only while it is pending.
func (s *memStore) StoreFile(_ context.Context, id string, size int64, sum string) error {
	fr := s.fileRows()
	fr.mu.Lock()
	defer fr.mu.Unlock()
	r := fr.rows[id]
	if r == nil || r.state != model.FilePending {
		return model.ErrFileNotPending
	}
	r.state, r.size, r.sum = model.FileStored, size, sum
	return nil
}

// DropFile deletes the row and its bytes.
func (s *memStore) DropFile(ctx context.Context, id string) error {
	fr := s.fileRows()
	fr.mu.Lock()
	delete(fr.rows, id)
	fr.mu.Unlock()
	return fr.storage.Delete(ctx, id)
}

// DefaultStorage is the in-memory storage of the store.
func (s *memStore) DefaultStorage() model.Storage { return s.fileRows().storage }
