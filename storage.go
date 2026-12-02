// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
)

// Storage keeps the bytes of the files that a [File] field names. The key is the file id and nothing else. The default is the
// PostgreSQL storage with a PostgreSQL store (chunks of 256 KiB in z0_file_chunks) and a memory one with the memory store; give another
// with [WithStorage]. Experimental.
type Storage interface {
	// Put reads r to its end, keeps the bytes under id and says how many they are and their SHA-256 in hex. It writes nothing it
	// cannot finish: a read error leaves the file to the caller, who calls Delete.
	Put(ctx context.Context, id string, r io.Reader) (size int64, sum string, err error)
	// Open returns the bytes of id, or an error that wraps [io/fs.ErrNotExist] when there are none.
	Open(ctx context.Context, id string) (io.ReadSeekCloser, error)
	// Delete removes the bytes of id; no bytes is no error.
	Delete(ctx context.Context, id string) error
}

// WithStorage keeps the bytes of the files in s instead of the default. Experimental.
func WithStorage(s Storage) Option { return func(c *config) { c.storage = s } }
