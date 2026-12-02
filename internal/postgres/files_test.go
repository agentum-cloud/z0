// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// fileRow writes a file row in the given state and returns its id (a UUID v4).
func fileRow(t *testing.T, db *pgxpool.Pool, state string) string {
	t.Helper()
	id := model.NewID()
	if _, err := db.Exec(t.Context(), `INSERT INTO z0_files (id, name, content_type, size, sha256, created_by, created_at, state) VALUES ($1, 'f', 'image/png', 0, '', 'a', now(), $2)`, id, state); err != nil {
		t.Fatal(err)
	}
	return id
}

func filesOver(t *testing.T) (*postgres.Files, *pgxpool.Pool) {
	db := newDB(t, storetest.Resources())
	s := newStoreOver(t, db).(*postgres.Store)
	return s.Files(), db
}

func random(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rand.IntN(256))
	}
	return b
}

func chunks(t *testing.T, db *pgxpool.Pool, id string) (n int) {
	t.Helper()
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM z0_file_chunks WHERE file_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// the bytes of 0, 1, one chunk, a chunk and one byte and 20 MiB go in and come out the same, with their sha256 and their size
func TestFilesRoundTrip(t *testing.T) {
	f, db := filesOver(t)
	for _, size := range []int{0, 1, model.ChunkSize, model.ChunkSize + 1, 20 << 20} {
		id := fileRow(t, db, model.FilePending)
		body := random(size)
		n, sum, err := f.Put(t.Context(), id, bytes.NewReader(body))
		want := sha256.Sum256(body)
		if err != nil || n != int64(size) || sum != hex.EncodeToString(want[:]) {
			t.Fatalf("size %d: Put = %d %s %v", size, n, sum, err)
		}
		r, err := f.Open(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("size %d: read back %d bytes, %v", size, len(got), err)
		}
		_ = r.Close()
	}
}

// Open seeks across chunks: a read that starts in the middle of one chunk and ends in the next, one from the end, one past it
func TestFilesOpenSeeks(t *testing.T) {
	f, db := filesOver(t)
	id := fileRow(t, db, model.FilePending)
	body := random(2*model.ChunkSize + 100)
	if _, _, err := f.Put(t.Context(), id, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	r, err := f.Open(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	at := int64(model.ChunkSize - 10)
	if pos, err := r.Seek(at, io.SeekStart); err != nil || pos != at {
		t.Fatalf("Seek = %d %v", pos, err)
	}
	got := make([]byte, 30)
	if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, body[at:at+30]) {
		t.Fatalf("read across a chunk boundary: %v", err)
	}
	if pos, _ := r.Seek(-5, io.SeekEnd); pos != int64(len(body))-5 {
		t.Fatalf("Seek from the end = %d", pos)
	}
	tail, _ := io.ReadAll(r)
	if !bytes.Equal(tail, body[len(body)-5:]) {
		t.Fatal("the last five bytes differ")
	}
	if _, err := r.Seek(int64(len(body))+9, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, err := r.Read(got); n != 0 || err != io.EOF {
		t.Fatalf("a read past the end = %d %v", n, err)
	}
}

// bytes land only while the row is pending: a chunk after the row is doomed writes nothing, and nor does one for a row that is not there
func TestFilesNoBytesAfterPending(t *testing.T) {
	f, db := filesOver(t)
	id := fileRow(t, db, model.FileDoomed)
	if _, _, err := f.Put(t.Context(), id, bytes.NewReader([]byte("x"))); !errors.Is(err, model.ErrFileNotPending) {
		t.Fatalf("Put on a doomed row = %v", err)
	}
	if _, _, err := f.Put(t.Context(), model.NewID(), bytes.NewReader([]byte("x"))); !errors.Is(err, model.ErrFileNotPending) {
		t.Fatalf("Put on no row = %v", err)
	}
	stored := fileRow(t, db, model.FileStored)
	if _, _, err := f.Put(t.Context(), stored, bytes.NewReader([]byte("x"))); !errors.Is(err, model.ErrFileNotPending) {
		t.Fatalf("Put on a stored row = %v", err)
	}
	if n := chunks(t, db, id) + chunks(t, db, stored); n != 0 {
		t.Fatalf("%d chunks written", n)
	}
}

// the chunks of a file go with its row (ON DELETE CASCADE)
func TestFilesCascade(t *testing.T) {
	f, db := filesOver(t)
	id := fileRow(t, db, model.FilePending)
	if _, _, err := f.Put(t.Context(), id, bytes.NewReader(random(model.ChunkSize+5))); err != nil {
		t.Fatal(err)
	}
	if n := chunks(t, db, id); n != 2 {
		t.Fatalf("%d chunks, want 2", n)
	}
	if _, err := db.Exec(t.Context(), `DELETE FROM z0_files WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if n := chunks(t, db, id); n != 0 {
		t.Fatalf("%d chunks left after the row went", n)
	}
}

// Delete removes the bytes and says nothing of a file that has none; Open of a file with no row is fs.ErrNotExist
func TestFilesDeleteAndOpenMissing(t *testing.T) {
	f, db := filesOver(t)
	id := fileRow(t, db, model.FilePending)
	if _, _, err := f.Put(t.Context(), id, bytes.NewReader(random(10))); err != nil {
		t.Fatal(err)
	}
	if err := f.Delete(t.Context(), id); err != nil || chunks(t, db, id) != 0 {
		t.Fatalf("Delete = %v, %d chunks left", err, chunks(t, db, id))
	}
	if err := f.Delete(t.Context(), id); err != nil {
		t.Fatalf("Delete of nothing = %v", err)
	}
	if _, err := f.Open(t.Context(), model.NewID()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Open of no file = %v", err)
	}
}

// a chunk's transaction that PostgreSQL could not serialize (40001) is run again with the bytes it holds: the body is read once, and the
// stored bytes are the sent ones
func TestFilesRerunWritesTheSameBytes(t *testing.T) {
	f, db := filesOver(t)
	for _, q := range []string{
		`CREATE SEQUENCE hit`,
		`CREATE FUNCTION fail_once() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('hit') = 1 THEN RAISE EXCEPTION 'once' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER fail_once BEFORE INSERT ON z0_file_chunks FOR EACH ROW EXECUTE FUNCTION fail_once()`,
	} {
		if _, err := db.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	id := fileRow(t, db, model.FilePending)
	body := random(model.ChunkSize + 7)
	n, sum, err := f.Put(t.Context(), id, &onceReader{r: bytes.NewReader(body), t: t})
	want := sha256.Sum256(body)
	if err != nil || n != int64(len(body)) || sum != hex.EncodeToString(want[:]) {
		t.Fatalf("Put = %d %s %v", n, sum, err)
	}
	var hits int
	if err := db.QueryRow(t.Context(), `SELECT last_value FROM hit`).Scan(&hits); err != nil || hits < 3 {
		t.Fatalf("the trigger ran %d times: the 40001 was not forced (%v)", hits, err)
	}
	r, _ := f.Open(t.Context(), id)
	if got, _ := io.ReadAll(r); !bytes.Equal(got, body) {
		t.Fatal("the stored bytes are not the sent ones")
	}
}

// onceReader fails the test if a byte is asked for after the end was reported: a rerun must not read the body again
type onceReader struct {
	r    io.Reader
	t    *testing.T
	done bool
}

func (o *onceReader) Read(p []byte) (int, error) {
	n, err := o.r.Read(p)
	if o.done {
		o.t.Error("the body was read after its end")
	}
	o.done = err == io.EOF
	return n, err
}
