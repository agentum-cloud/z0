// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore

import (
	"context"
	"slices"
	"sync"
	"time"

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
	state    string
	size     int64
	sum      string
	owner    *owner // the record that holds the file, nil until one claims it
	released time.Time
}

// owner is the record and the field that hold a file.
type owner struct{ resource, id, field string }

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

// DoomFiles marks the old unclaimed rows doomed under the lock of the rows and returns their ids, those already doomed too.
func (s *memStore) DoomFiles(_ context.Context, cutPending, cutIdle time.Time, limit int) ([]string, error) {
	fr := s.fileRows()
	fr.mu.Lock()
	defer fr.mu.Unlock()
	var ids []string
	for id, r := range fr.rows {
		if len(ids) == limit {
			break
		}
		if r.owner == nil && (r.state == model.FileDoomed ||
			r.state == model.FilePending && r.CreatedAt.Before(cutPending) ||
			r.state == model.FileStored && r.released.IsZero() && r.CreatedAt.Before(cutIdle) ||
			r.state == model.FileStored && !r.released.IsZero() && r.released.Before(cutIdle)) {
			r.state = model.FileDoomed
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// DeleteDoomed deletes the doomed rows among ids; the bytes are the storage's.
func (s *memStore) DeleteDoomed(_ context.Context, ids []string) ([]string, error) {
	fr := s.fileRows()
	fr.mu.Lock()
	defer fr.mu.Unlock()
	var gone []string
	for _, id := range ids {
		if r := fr.rows[id]; r != nil && r.state == model.FileDoomed && r.owner == nil {
			delete(fr.rows, id)
			gone = append(gone, id)
		}
	}
	return gone, nil
}

// DefaultStorage is the in-memory storage of the store.
func (s *memStore) DefaultStorage() model.Storage { return s.fileRows().storage }

var _ model.FileTx = (*memTx)(nil)

// ClaimFile is one conditional change under the lock of the rows; a rollback of the transaction takes it back.
func (tx *memTx) ClaimFile(file, actor, resource, id, field string, accept []string, maxSize int64) (bool, error) {
	fr := tx.s.fileRows()
	fr.mu.Lock()
	defer fr.mu.Unlock()
	r := fr.rows[file]
	if r == nil || r.state != model.FileStored || r.owner != nil || r.CreatedBy != actor || !slices.Contains(accept, r.ContentType) || r.size > maxSize {
		return false, nil
	}
	prev := *r
	r.owner, r.released = &owner{resource, id, field}, time.Time{}
	tx.undos = append(tx.undos, func() { fr.mu.Lock(); *r = prev; fr.mu.Unlock() })
	return true, nil
}

// ReleaseFile sets the owner nil and the release time, only while the record holds the file through field.
func (tx *memTx) ReleaseFile(file, resource, id, field string, at time.Time) error {
	fr := tx.s.fileRows()
	fr.mu.Lock()
	defer fr.mu.Unlock()
	r := fr.rows[file]
	if r == nil || r.owner == nil || *r.owner != (owner{resource, id, field}) {
		return nil
	}
	prev := *r
	r.owner, r.released = nil, at
	tx.undos = append(tx.undos, func() { fr.mu.Lock(); *r = prev; fr.mu.Unlock() })
	return nil
}

// FileMeta reads the stored rows among ids.
func (tx *memTx) FileMeta(ids []string) (map[string]model.FileMeta, error) {
	fr := tx.s.fileRows()
	fr.mu.Lock()
	defer fr.mu.Unlock()
	out := map[string]model.FileMeta{}
	for _, id := range ids {
		if r := fr.rows[id]; r != nil && r.state == model.FileStored {
			out[id] = model.FileMeta{ID: id, Name: r.Name, ContentType: r.ContentType, SHA256: r.sum, Size: r.size}
		}
	}
	return out, nil
}
