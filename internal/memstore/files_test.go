// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// the memory storage round-trips 0 bytes, 1, a chunk, a chunk and a byte and 20 MiB with their size and sha256, seeks, deletes, and
// Open of an id with no bytes is fs.ErrNotExist; a failed read keeps nothing
func TestFilesMemory(t *testing.T) {
	f := memstore.NewFiles()
	for _, size := range []int{0, 1, model.ChunkSize, model.ChunkSize + 1, 20 << 20} {
		body := bytes.Repeat([]byte{7, 9, 1}, size/3+1)[:size]
		id := model.NewID()
		n, sum, err := f.Put(t.Context(), id, bytes.NewReader(body))
		want := sha256.Sum256(body)
		if err != nil || n != int64(size) || sum != hex.EncodeToString(want[:]) {
			t.Fatalf("size %d: Put = %d %s %v", size, n, sum, err)
		}
		r, err := f.Open(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(r); !bytes.Equal(got, body) {
			t.Fatalf("size %d: read back %d bytes", size, len(got))
		}
		if pos, err := r.Seek(0, io.SeekEnd); err != nil || pos != int64(size) {
			t.Fatalf("Seek = %d %v", pos, err)
		}
		_ = r.Close()
		if err := f.Delete(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Open(t.Context(), id); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Open after Delete = %v", err)
		}
	}
	id := model.NewID()
	if _, _, err := f.Put(t.Context(), id, io.MultiReader(bytes.NewReader([]byte("ab")), errReader{})); err == nil {
		t.Fatal("a failed read was kept")
	}
	if _, err := f.Open(t.Context(), id); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a failed Put left bytes: %v", err)
	}
	if err := f.Delete(t.Context(), id); err != nil {
		t.Fatalf("Delete of nothing = %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("the client went away") }
