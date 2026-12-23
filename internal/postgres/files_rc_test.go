// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// W6-ISO part 2 (inventory C7, C8, C9; the law Files). The statements of an upload and the wipe run at READ COMMITTED; a chunk holds its file
// row FOR SHARE.

// waiting returns once a backend of db's database waits for a lock; it fails when done ends first (the statement under test did not wait).
func waiting(t *testing.T, db *pgxpool.Pool, done <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(10 * time.Millisecond) {
		var n int
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("it ended without waiting for the row's lock: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing waits for the row's lock")
		}
	}
}

// held begins a transaction on db that runs q and stays open; the test commits it.
func held(t *testing.T, db *pgxpool.Pool, iso pgx.TxIsoLevel, q string, args ...any) pgx.Tx {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: iso})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(t.Context()) })
	if ct, err := tx.Exec(t.Context(), q, args...); err != nil || ct.RowsAffected() != 1 {
		t.Fatalf("%s: %d rows, %v", q, ct.RowsAffected(), err)
	}
	return tx
}

// Anomaly ruled out: bytes that land on a file the sweep doomed (Files.stale_put_outlives_wipe). A chunk blocked by an uncommitted doom of its
// row waits for it, reads the row again at its latest version, finds it doomed, writes nothing and answers not pending. Without FOR SHARE the
// chunk's EXISTS reads the row pending at its snapshot and does not wait.
func TestAChunkBlockedByADoomWritesNothing(t *testing.T) {
	t.Parallel()
	f, db := filesOver(t)
	id := fileRow(t, db, model.FilePending)
	doom := held(t, db, pgx.ReadCommitted, `UPDATE z0_files SET status = 'doomed' WHERE id = $1`, id)
	done := make(chan error, 1)
	go func() { _, _, err := f.Put(t.Context(), id, bytes.NewReader([]byte("abc"))); done <- err }()
	waiting(t, db, done)
	if err := doom.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, model.ErrFileNotPending) {
		t.Fatalf("a chunk after the doom: %v, want ErrFileNotPending", err)
	}
	if n := chunks(t, db, id); n != 0 {
		t.Fatalf("a chunk that waited for the doom wrote %d chunks", n)
	}
}

// Anomaly ruled out, the other order: a doom blocked by an uncommitted chunk waits for its commit (the chunk holds the row FOR SHARE, the doom's
// UPDATE needs it), so no chunk of a doomed row is in flight when the wipe runs: the wipe after the doom deletes the chunk, and the row goes.
func TestADoomWaitsForAChunkAndTheWipeDeletesIt(t *testing.T) {
	t.Parallel()
	db := newDB(t, Resources())
	s := newStoreOver(t, db).(*postgres.Store)
	id := fileRow(t, db, model.FilePending)
	chunk := held(t, db, pgx.ReadCommitted, postgres.ChunkInsertForTest(), id, int32(0), []byte("abc"))
	done := make(chan error, 1)
	var doomed []string
	go func() {
		var err error
		doomed, err = s.DoomFiles(t.Context(), time.Now().Add(time.Hour), time.Now(), 10) // every pending row is due
		done <- err
	}()
	waiting(t, db, done)
	if err := chunk.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || len(doomed) != 1 || doomed[0] != id {
		t.Fatalf("the doom after the chunk: %v %v", doomed, err)
	}
	if n := chunks(t, db, id); n != 1 {
		t.Fatalf("the chunk the doom waited for: %d chunks, want 1", n)
	}
	if err := s.Files().Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if n := chunks(t, db, id); n != 0 {
		t.Fatalf("the wipe after the doom left %d chunks", n)
	}
	if gone, err := s.DeleteDoomed(t.Context(), doomed); err != nil || len(gone) != 1 {
		t.Fatalf("the row after the wipe: %v %v", gone, err)
	}
}

// Anomaly ruled out: a file stored after the sweep doomed it. StoreFile is one conditional UPDATE of its own row at READ COMMITTED: blocked by an
// uncommitted doom, it checks status = 'pending' again on the row's latest version, writes nothing and answers not pending.
func TestAStoreFileBlockedByADoomWritesNothing(t *testing.T) {
	t.Parallel()
	db := newDB(t, Resources())
	s := newStoreOver(t, db).(*postgres.Store)
	id := fileRow(t, db, model.FilePending)
	doom := held(t, db, pgx.ReadCommitted, `UPDATE z0_files SET status = 'doomed' WHERE id = $1`, id)
	done := make(chan error, 1)
	go func() { done <- s.StoreFile(t.Context(), id, 3, "sum") }()
	waiting(t, db, done)
	if err := doom.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, model.ErrFileNotPending) {
		t.Fatalf("a StoreFile after the doom: %v, want ErrFileNotPending", err)
	}
	var status string
	if err := db.QueryRow(t.Context(), `SELECT status FROM z0_files WHERE id = $1`, id).Scan(&status); err != nil || status != model.FileDoomed {
		t.Fatalf("the row after a StoreFile that waited for the doom: %q %v", status, err)
	}
}

// Each statement of an upload, and the wipe, runs at READ COMMITTED, named by its BEGIN (the database's default is serializable here); the claim,
// the release, the doom and DeleteDoomed stay SERIALIZABLE. A trigger notes the level of every change of z0_files and z0_file_chunks.
func TestTheUploadStatementsRunAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes a setting of the database and adds a trigger
	db := newDB(t, Resources())
	ctx := t.Context()
	for _, q := range []string{
		`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = serializable', current_database()); END $$`,
		`CREATE TABLE iso_log (op text, iso text)`,
		`CREATE FUNCTION iso_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO iso_log VALUES (TG_TABLE_NAME || ' ' || TG_OP, current_setting('transaction_isolation')); RETURN NULL; END $$`,
		`CREATE TRIGGER iso_note AFTER INSERT OR UPDATE OR DELETE ON z0_files FOR EACH ROW EXECUTE FUNCTION iso_note()`,
		`CREATE TRIGGER iso_note AFTER INSERT OR UPDATE OR DELETE ON z0_file_chunks FOR EACH ROW EXECUTE FUNCTION iso_note()`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	db.Reset() // the new connections take the database's default
	s := newStoreOver(t, db).(*postgres.Store)
	step := func(name, want string, fn func() error) {
		t.Helper()
		if _, err := db.Exec(ctx, `DELETE FROM iso_log`); err != nil {
			t.Fatal(err)
		}
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rows, err := db.Query(ctx, `SELECT op, iso FROM iso_log`)
		if err != nil {
			t.Fatal(err)
		}
		ops, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Op, Iso string }])
		if err != nil {
			t.Fatal(err)
		}
		if len(ops) == 0 {
			t.Errorf("%s changed no row", name)
		}
		for _, o := range ops {
			if o.Iso != want {
				t.Errorf("%s: a %s ran at %s, want %s", name, o.Op, o.Iso, want)
			}
		}
	}
	const rc, ser = "read committed", "serializable"
	id, gone := model.NewID(), model.NewID()
	newFile := func(id string) func() error {
		return func() error {
			return s.NewFile(ctx, model.FileRow{ID: id, Name: "a.png", ContentType: "image/png", CreatedBy: "ann", CreatedAt: time.Now()})
		}
	}
	put := func(id string) func() error {
		return func() error { _, _, err := s.Files().Put(ctx, id, strings.NewReader("abc")); return err }
	}
	inTx := func(fn func(tx model.FileTx) error) func() error {
		return func() error { return s.Do(ctx, func(tx model.Tx) error { return fn(tx.(model.FileTx)) }) }
	}
	step("NewFile", rc, newFile(id))
	step("a chunk", rc, put(id))
	step("StoreFile", rc, func() error { return s.StoreFile(ctx, id, 3, "sum") })
	owner := model.NewID()
	step("the claim", ser, inTx(func(tx model.FileTx) error {
		ok, err := tx.ClaimFile(id, "ann", "receipt", owner, "scan", []string{"image/png"}, 10)
		if err == nil && !ok {
			err = errors.New("not claimed")
		}
		return err
	}))
	step("the release", ser, inTx(func(tx model.FileTx) error { return tx.ReleaseFile(id, "receipt", owner, "scan", time.Now()) }))
	step("NewFile of an upload that fails", rc, newFile(gone))
	step("its chunk", rc, put(gone))
	step("DropFile", rc, func() error { return s.DropFile(ctx, gone) }) // the row and, by the cascade, its chunk
	if _, err := db.Exec(ctx, `UPDATE z0_files SET released_at = now() - interval '1 year' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	var doomed []string
	step("the doom", ser, func() (err error) { doomed, err = s.DoomFiles(ctx, time.Now(), time.Now(), 10); return err })
	if len(doomed) != 1 || doomed[0] != id {
		t.Fatalf("the doom: %v, want %s", doomed, id)
	}
	step("the wipe", rc, func() error { return s.Files().Delete(ctx, id) })
	step("DeleteDoomed", ser, func() error { _, err := s.DeleteDoomed(ctx, doomed); return err })
}

// fileStatements are the statements of internal/postgres that name z0_files, each with what it reads of the table. The fence below holds
// them: NewFile inserts a row below SERIALIZABLE, so a SERIALIZABLE transaction must not read the table by a predicate a fresh pending row can
// match (PostgreSQL would not see the conflict with a READ COMMITTED writer). Each reads by id, or by the sweep's age, which a row younger than
// its pending window never matches. A new statement is added here with its reason.
var fileStatements = map[string]string{
	`INSERT INTO z0_file_chunks (file_id, seq, data) SELECT $1, $2, $3 WHERE EXISTS (SELECT 1 FROM z0_files WHERE id = $1 AND status = 'pending' FOR SHARE)`: "a chunk: by id",
	`SELECT EXISTS (SELECT 1 FROM z0_files WHERE id = $1)`: "Open, on the pool: by id",
	`INSERT INTO z0_files (id, name, content_type, size, sha256, created_by, created_at, status) VALUES ($1, $2, $3, 0, '', $4, $5, 'pending')`: "NewFile: reads nothing",
	`UPDATE z0_files SET status = 'stored', size = $2, sha256 = $3 WHERE id = $1 AND status = 'pending'`:                                        "StoreFile: by id",
	`DELETE FROM z0_files WHERE id = $1`: "DropFile: by id",
	`UPDATE z0_files SET status = 'doomed' WHERE owner_resource IS NULL AND id IN ( SELECT id FROM z0_files WHERE owner_resource IS NULL AND (status = 'doomed' OR (status = 'pending' AND created_at < $1) OR (status = 'stored' AND released_at IS NULL AND created_at < $2) OR (status = 'stored' AND released_at < $2)) LIMIT $3) RETURNING id`: "the doom: a pending row only once its window has passed",
	`DELETE FROM z0_files WHERE status = 'doomed' AND owner_resource IS NULL AND id = ANY($1) RETURNING id`:                                                                                                                     "DeleteDoomed: by id",
	`UPDATE z0_files SET owner_resource = $2, owner_id = $3, owner_field = $4, released_at = NULL WHERE id = $1 AND owner_resource IS NULL AND created_by = $5 AND status = 'stored' AND content_type = ANY($6) AND size <= $7`: "the claim: by id",
	`UPDATE z0_files SET owner_resource = NULL, owner_id = NULL, owner_field = NULL, released_at = $5 WHERE id = $1 AND owner_resource = $2 AND owner_id = $3 AND owner_field = $4`:                                             "the release: by id",
	`SELECT id, name, content_type, sha256, size FROM z0_files WHERE id = ANY($1) AND status = 'stored'`:                                                                                                                        "FileMeta: by id",
}

// folded is the text of a string literal, of a status of a file row (model.File...) and of a sum of these; a part it cannot read is "?", so
// the statement that holds it is none of fileStatements.
func folded(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.BasicLit:
		if s, err := strconv.Unquote(x.Value); err == nil {
			return s
		}
	case *ast.BinaryExpr:
		return folded(x.X) + folded(x.Y)
	case *ast.SelectorExpr:
		if s, ok := map[string]string{"FilePending": model.FilePending, "FileStored": model.FileStored, "FileDoomed": model.FileDoomed}[x.Sel.Name]; ok {
			return s
		}
	}
	return "?"
}

// sqlLiterals are the strings of the Go files (not tests) under dir that hold a statement naming table, spaces folded, by file: a literal, or
// a sum of literals and constants read as one ([folded]).
func sqlLiterals(t *testing.T, dir, table string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != dir && (n == "testdata" || n == "examples" || n == "contrib" || strings.HasPrefix(n, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(src, []byte(table)) {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			e, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			sum, isSum := e.(*ast.BinaryExpr)
			if lit, isLit := e.(*ast.BasicLit); !(isLit && lit.Kind == token.STRING) && !(isSum && sum.Op == token.ADD) {
				return true
			}
			if s := folded(e); strings.Contains(s, table) && strings.Contains(s, " ") {
				out[strings.Join(strings.Fields(s), " ")] = path
				return false // its parts are read
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Fence (Calvin 2026-12-17, as z0_outbox and attempt): no SERIALIZABLE transaction reads z0_files by a predicate that a fresh pending row can match.
// Every statement of the module that names the table is one of fileStatements, and none outside internal/postgres names it.
func TestNoSerializableReadOfTheFilesMatchesAFreshRow(t *testing.T) {
	t.Parallel()
	got := sqlLiterals(t, "../..", "z0_files")
	if len(got) < len(fileStatements) {
		t.Fatalf("the scan found %d statements, fewer than the %d listed: it finds nothing", len(got), len(fileStatements))
	}
	for q, path := range got {
		if _, ok := fileStatements[q]; !ok {
			t.Errorf("%s: a statement names z0_files and is not in fileStatements (say what it reads of the table, and why a fresh pending row cannot match it):\n%s", path, q)
		}
		if !strings.Contains(filepath.ToSlash(path), "internal/postgres/") {
			t.Errorf("%s names z0_files outside the store", path)
		}
	}
}
