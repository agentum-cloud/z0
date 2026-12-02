// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package storagetest is the contract of a [z0.Storage], written once so that every adapter (the PostgreSQL and memory ones of z0,
// the S3 one of contrib/storage-s3, yours) runs the same tests. Experimental.
package storagetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// Storage is [z0.Storage], named here so that the tests of an adapter inside z0 (which may not import the root) can write mk.
type Storage = z0.Storage

const chunk = 256 << 10

// Run runs the contract on the storage that mk returns (once for each test: mk gets the *testing.T of that test, so it may register a
// cleanup). newID gives the id of a new file; nil means a random UUID v4. An adapter that keeps its bytes beside rows (the PostgreSQL
// one) makes the row in newID. Experimental.
func Run(t *testing.T, mk func(t *testing.T) (s Storage, newID func() string)) {
	setup := func(t *testing.T) (Storage, func() string) {
		t.Helper()
		s, newID := mk(t)
		if newID == nil {
			newID = uuidV4
		}
		return s, newID
	}
	// the bytes of 0, 1, a chunk, a chunk and a byte and 20 MiB go in and come out the same, with their size and their SHA-256
	t.Run("RoundTrip", func(t *testing.T) {
		s, newID := setup(t)
		for _, size := range []int{0, 1, chunk, chunk + 1, 20 << 20} {
			id := newID()
			body := random(t, size)
			n, sum, err := s.Put(t.Context(), id, bytes.NewReader(body))
			want := sha256.Sum256(body)
			if err != nil || n != int64(size) || sum != hex.EncodeToString(want[:]) {
				t.Fatalf("size %d: Put = %d %s %v", size, n, sum, err)
			}
			r, err := s.Open(t.Context(), id)
			if err != nil {
				t.Fatalf("size %d: Open = %v", size, err)
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, body) {
				t.Fatalf("size %d: read back %d bytes, %v", size, len(got), err)
			}
			if err := r.Close(); err != nil {
				t.Fatalf("size %d: Close = %v", size, err)
			}
		}
	})
	// a seek to the start, the middle (across a chunk boundary), the end and past it, then a read from there
	t.Run("Seek", func(t *testing.T) {
		s, newID := setup(t)
		id, body := newID(), random(t, 2*chunk+100)
		if _, _, err := s.Put(t.Context(), id, bytes.NewReader(body)); err != nil {
			t.Fatal(err)
		}
		r, err := s.Open(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		at := int64(chunk - 10)
		got := make([]byte, 30)
		if pos, err := r.Seek(at, io.SeekStart); err != nil || pos != at {
			t.Fatalf("Seek to the middle = %d %v", pos, err)
		}
		if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, body[at:at+30]) {
			t.Fatalf("a read across a chunk boundary: %v", err)
		}
		if pos, err := r.Seek(-5, io.SeekEnd); err != nil || pos != int64(len(body))-5 {
			t.Fatalf("Seek from the end = %d %v", pos, err)
		}
		if tail, _ := io.ReadAll(r); !bytes.Equal(tail, body[len(body)-5:]) {
			t.Fatal("the last five bytes differ")
		}
		if pos, err := r.Seek(0, io.SeekStart); err != nil || pos != 0 {
			t.Fatalf("Seek to the start = %d %v", pos, err)
		}
		if all, err := io.ReadAll(r); err != nil || !bytes.Equal(all, body) {
			t.Fatalf("a read from the start after the end: %d bytes, %v", len(all), err)
		}
		if _, err := r.Seek(int64(len(body))+9, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if n, err := r.Read(got); n != 0 || err != io.EOF {
			t.Fatalf("a read past the end = %d %v", n, err)
		}
		if _, err := r.Seek(-1, io.SeekStart); err == nil {
			t.Fatal("a seek before the start was accepted")
		}
	})
	// an id with no bytes opens as fs.ErrNotExist (the core answers 404)
	t.Run("Missing", func(t *testing.T) {
		s, _ := setup(t)
		if _, err := s.Open(t.Context(), uuidV4()); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Open of nothing = %v", err)
		}
	})
	// a body that is cut keeps nothing: after the error, and before any Delete, Open finds nothing
	t.Run("CutBody", func(t *testing.T) {
		s, newID := setup(t)
		for _, cut := range []error{errors.New("the client went away"), io.ErrUnexpectedEOF} {
			id := newID()
			if _, _, err := s.Put(t.Context(), id, io.MultiReader(bytes.NewReader([]byte("ab")), errReader{cut})); err == nil {
				t.Fatalf("a body cut by %v was kept", cut)
			}
			if n := bytesOf(t, s, id); n != 0 {
				t.Fatalf("a failed Put left %d bytes", n)
			}
		}
	})
	// Delete twice, and Delete of an id that never had bytes, are no error
	t.Run("DeleteTwice", func(t *testing.T) {
		s, newID := setup(t)
		id := newID()
		if _, _, err := s.Put(t.Context(), id, bytes.NewReader([]byte("x"))); err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			if err := s.Delete(t.Context(), id); err != nil {
				t.Fatalf("Delete %d = %v", i+1, err)
			}
		}
		if n := bytesOf(t, s, id); n != 0 {
			t.Fatalf("%d bytes after Delete", n)
		}
		if err := s.Delete(t.Context(), uuidV4()); err != nil {
			t.Fatalf("Delete of nothing = %v", err)
		}
	})
	// Delete with a canceled context comes back at once (with an error or without): the sweep must stop when the app closes
	t.Run("DeleteCanceled", func(t *testing.T) {
		s, newID := setup(t)
		id := newID()
		if _, _, err := s.Put(t.Context(), id, bytes.NewReader([]byte("x"))); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		start := time.Now()
		_ = s.Delete(ctx, id)
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("Delete with a canceled context took %v", d)
		}
	})
}

// bytesOf is how many bytes Open finds for id: none when it says fs.ErrNotExist (a storage that keeps its bytes beside a row, as the
// PostgreSQL one does, may still find the row and no bytes).
func bytesOf(t *testing.T, s Storage, id string) int {
	t.Helper()
	r, err := s.Open(t.Context(), id)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read = %v", err)
	}
	return len(b)
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func random(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// uuidV4 is a random UUID v4, the form of the ids the core gives.
func uuidV4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
