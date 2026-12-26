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
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/agentum-cloud/z0/storagetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// fileRow writes a file row in the given status and returns its id (a UUID v4).
func fileRow(t *testing.T, db *pgxpool.Pool, status string) string {
	t.Helper()
	id := model.NewID()
	if _, err := db.Exec(t.Context(), `INSERT INTO z0_files (id, name, content_type, size, sha256, created_by, created_at, status) VALUES ($1, 'f', 'image/png', 0, '', 'a', now(), $2)`, id, status); err != nil {
		t.Fatal(err)
	}
	return id
}

func filesOver(t *testing.T) (*postgres.Files, *pgxpool.Pool) {
	db := newDB(t, Resources())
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

// every Storage adapter passes the contract of z0/storagetest; here each new id comes with a pending row, as the core makes it
func TestFilesContract(t *testing.T) {
	t.Parallel()
	storagetest.Run(t, func(t *testing.T) (storagetest.Storage, func() string) {
		f, db := filesOver(t)
		return f, func() string { return fileRow(t, db, model.FilePending) }
	})
}

// bytes land only while the row is pending: a chunk after the row is doomed writes nothing, and nor does one for a row that is not there
func TestFilesNoBytesAfterPending(t *testing.T) {
	t.Parallel()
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

// the bytes of a file are those of its chunks, and go with its row (ON DELETE CASCADE)
func TestFilesCascade(t *testing.T) {
	t.Parallel()
	f, db := filesOver(t)
	id, body := fileRow(t, db, model.FilePending), random(model.ChunkSize+5)
	if _, _, err := f.Put(t.Context(), id, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	if n := chunks(t, db, id); n != 2 {
		t.Fatalf("%d chunks, want 2", n)
	}
	var kept []byte
	if err := db.QueryRow(t.Context(), `SELECT string_agg(data, '' ORDER BY seq) FROM z0_file_chunks WHERE file_id = $1`, id).Scan(&kept); err != nil || !bytes.Equal(kept, body) {
		t.Fatalf("the chunks hold %d bytes that are not the %d of the file (%v)", len(kept), len(body), err)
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
	t.Parallel()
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
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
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
