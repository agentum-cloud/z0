// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"

	"github.com/agentum-cloud/z0/internal/model"
)

// Storage keeps the bytes of the files that a [File] field names. The key is the file id and nothing else. The default is the
// PostgreSQL storage (chunks of 256 KiB in z0_file_chunks); give another with [WithPlugin]. Experimental.
type Storage interface {
	// Put reads r to its end, keeps the bytes under id and says how many they are and their SHA-256 in hex. It writes nothing it
	// cannot finish: a read error leaves the file to the caller, who calls Delete.
	Put(ctx context.Context, id string, r io.Reader) (size int64, sum string, err error)
	// Open returns the bytes of id, or an error that wraps [io/fs.ErrNotExist] when there are none.
	Open(ctx context.Context, id string) (io.ReadSeekCloser, error)
	// Delete removes the bytes of id; no bytes is no error.
	Delete(ctx context.Context, id string) error
}

// codeStorage is the Storage of a plugin, each of whose calls runs as that plugin's code: its context carries the plugin's code mark.
type codeStorage struct {
	Storage
	plugin string
}

func (s codeStorage) Put(ctx context.Context, id string, r io.Reader) (int64, string, error) {
	return s.Storage.Put(model.WithCode(ctx, s.plugin), id, r)
}

func (s codeStorage) Open(ctx context.Context, id string) (io.ReadSeekCloser, error) {
	return s.Storage.Open(model.WithCode(ctx, s.plugin), id)
}

func (s codeStorage) Delete(ctx context.Context, id string) error {
	return s.Storage.Delete(model.WithCode(ctx, s.plugin), id)
}

// plugStorage: see Plugin.Storage.
func plugStorage(s Storage) Option {
	return func(c *config) { c.storage, c.storages = s, c.storages+1 }
}
