// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"sync"
)

// Files keeps the bytes of the files in memory, by file id. It implements z0.Storage for the memory store.
//
// Put does not check the pending state that the PostgreSQL storage checks (the rows are the store's own, in filerows.go); it is a store for tests and demos, and the bytes go with the process.
type Files struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

// NewFiles returns an empty storage.
func NewFiles() *Files { return &Files{blobs: map[string][]byte{}} }

// Put reads r to its end and keeps the bytes under id (nothing is kept when r fails).
func (f *Files) Put(_ context.Context, id string, r io.Reader) (int64, string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, "", err
	}
	sum := sha256.Sum256(b)
	f.mu.Lock()
	f.blobs[id] = b
	f.mu.Unlock()
	return int64(len(b)), hex.EncodeToString(sum[:]), nil
}

// Open returns the bytes of id; fs.ErrNotExist when there are none.
func (f *Files) Open(_ context.Context, id string) (io.ReadSeekCloser, error) {
	f.mu.Lock()
	b, ok := f.blobs[id]
	f.mu.Unlock()
	if !ok {
		return nil, fs.ErrNotExist
	}
	return nopCloser{bytes.NewReader(b)}, nil
}

// Delete forgets id; it is no error when there is nothing under it.
func (f *Files) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	delete(f.blobs, id)
	f.mu.Unlock()
	return nil
}

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }
