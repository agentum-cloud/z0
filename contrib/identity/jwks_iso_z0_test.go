// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// W6-ISO part 2 (inventory I6; the law SigningKeys, its fetch event): GET /jwks reads at REPEATABLE READ READ ONLY when the max-age it announces is
// the one last seen, and writes the horizon at SERIALIZABLE only when it changed.

// A fetch whose stored max-age is the one announced writes no row and takes no predicate lock: one REPEATABLE READ READ ONLY snapshot, which
// a public GET can repeat as fast as it likes without adding a SERIALIZABLE committer. After a change of the max-age the next fetch writes the
// horizon, at SERIALIZABLE (the control: its predicate locks are seen, so a missing one proves something).
func TestAFetchThatSeesTheMaxAgeWritesNothing(t *testing.T) {
	t.Parallel()
	r, _, _ := keysRig(t)
	ctx := context.Background()
	if c, _, _ := r.do(t, "GET", "/.well-known/jwks.json", "", ""); c != 200 { // the first sight writes the row
		t.Fatalf("the JWKS: %d", c)
	}
	app, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Rollback(ctx) }()
	if _, err := app.Exec(ctx, `SELECT txid_current()`); err != nil { // a snapshot and a read-write transaction, so the locks of the others stay
		t.Fatal(err)
	}
	const siRead = `FROM pg_locks l WHERE l.mode = 'SIReadLock' AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	var before []string
	if err := r.pool.QueryRow(ctx, `SELECT coalesce(array_agg(DISTINCT l.virtualtransaction), '{}') `+siRead).Scan(&before); err != nil {
		t.Fatal(err)
	}
	locks := func() (n int) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, `SELECT count(*) `+siRead+` AND l.relation IN (SELECT oid FROM pg_class WHERE relname LIKE 'signing%')
			AND l.virtualtransaction <> ALL($1::text[]) AND l.virtualtransaction <> '-1/0'`, before).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	version := func() (v int64) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, `SELECT version FROM signing_horizon`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := version()
	for range 3 {
		if c, _, h := r.do(t, "GET", "/.well-known/jwks.json", "", ""); c != 200 || h.Get("Cache-Control") != "public, max-age=600" {
			t.Fatalf("the JWKS: %d %q", c, h.Get("Cache-Control"))
		}
	}
	if n := locks(); n != 0 || version() != v {
		t.Errorf("fetches that saw the max-age announced: %d predicate locks, the horizon at version %d (was %d)", n, version(), v)
	}
	r.exec(t, `UPDATE signing_horizon SET max_age_ms = 1`) // the value last seen is not the one in force any more
	if c, _, _ := r.do(t, "GET", "/.well-known/jwks.json", "", ""); c != 200 {
		t.Fatalf("the JWKS: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM signing_horizon WHERE max_age_ms = 600000`); n != 1 || version() != v+1 {
		t.Errorf("the fetch after a change did not write the horizon: %d rows of 600000, version %d", n, version())
	}
	if locks() == 0 {
		t.Error("the control: the fetch that wrote the horizon left no predicate lock, so the test above proves nothing")
	}
}

// Review M1 of the Lean phase: the read-only fetch is sound only while every writer of signing_horizon is SERIALIZABLE and reads the keys a
// fetch lists, and every key insert reads the horizon in its transaction. The writers are listed here from the source, every declaration of
// every file (a function, and a package-level const or var, where this package keeps much of its SQL): the one statement that writes the row is
// in horizon, which reads the keys itself (keysIn, the predicate a fetch lists) before it writes; and horizon is called (or taken as a value)
// by the SERIALIZABLE branch of jwks, by addNextKey and by rotateKey alone (z0.Do and Module.serializable(false) are SERIALIZABLE; Do refuses
// ReadCommittedTx). A new writer or caller fails this test until it is shown to keep it.
func TestEveryWriterOfTheHorizonIsSerializableAndReadsTheKeys(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var writers, callers, readers []string
	keysRead := false // horizon calls keysIn
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			name := declName(d)
			ast.Inspect(d, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BasicLit:
					s, err := strconv.Unquote(x.Value)
					if err != nil || !strings.Contains(s, "signing_horizon") {
						return true
					}
					if writesHorizon(s) {
						writers = append(writers, name)
					}
					if strings.Contains(s, " ") { // a statement, not the resource's name (Plural, SQL)
						readers = append(readers, name)
					}
				case *ast.SelectorExpr:
					if x.Sel.Name == "horizon" {
						callers = append(callers, name)
					}
				case *ast.CallExpr:
					if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "keysIn" && name == "horizon" {
						keysRead = true
					}
				}
				return true
			})
		}
	}
	if !slices.Equal(writers, []string{"horizon"}) {
		t.Errorf("the statements that write signing_horizon are in %v, want in horizon alone", writers)
	}
	if !keysRead {
		t.Error("horizon does not read the keys a fetch lists (keysIn) before it writes: the read-only fetch rests on it")
	}
	slices.Sort(callers)
	if !slices.Equal(callers, []string{"addNextKey", "jwks", "rotateKey"}) {
		t.Errorf("horizon is called by %v, want addNextKey, jwks and rotateKey: each new caller must be SERIALIZABLE", callers)
	}
	slices.Sort(readers)
	if readers = slices.Compact(readers); !slices.Equal(readers, []string{"firstKey", "horizon", "jwks"}) {
		t.Errorf("the statements that name signing_horizon are in %v, want firstKey (its log), horizon and jwks: a new one must be read here", readers)
	}
	sql, err := os.ReadFile("identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	if writesHorizon(string(sql)) {
		t.Error("identity.sql writes signing_horizon: a writer the fence above does not see")
	}
}

// declName is the name of a top-level declaration: a function's, or the names of the consts, vars or types it declares.
func declName(d ast.Decl) string {
	if fd, ok := d.(*ast.FuncDecl); ok {
		return fd.Name.Name
	}
	var names []string
	for _, s := range d.(*ast.GenDecl).Specs {
		switch s := s.(type) {
		case *ast.ValueSpec:
			for _, n := range s.Names {
				names = append(names, n.Name)
			}
		case *ast.TypeSpec:
			names = append(names, s.Name.Name)
		}
	}
	return strings.Join(names, ",")
}

// writesHorizon says s holds a statement that writes signing_horizon.
func writesHorizon(s string) bool {
	s = strings.Join(strings.Fields(s), " ")
	return strings.Contains(s, "INTO signing_horizon") || strings.Contains(s, "UPDATE signing_horizon") || strings.Contains(s, "DELETE FROM signing_horizon") ||
		strings.Contains(s, "UPDATE public.signing_horizon") || strings.Contains(s, "INTO public.signing_horizon")
}

// What the list above rests on, against PostgreSQL: a create of a next key, held after its trigger read the horizon, and a fetch that writes the
// horizon and reads the keys (a change of the max-age) cannot both commit. The fetch commits, so a client may cache an answer without the key
// for the new max-age; the create aborts with 40001, so the key cannot sign from the old horizon (SigningKeys.signs_after_published).
func TestACreateThatReadTheOldHorizonAbortsWhenAFetchWritesIt(t *testing.T) {
	t.Parallel()
	r, _, _ := keysRig(t)
	ctx := context.Background()
	if c, _, _ := r.do(t, "GET", "/.well-known/jwks.json", "", ""); c != 200 {
		t.Fatalf("the JWKS: %d", c)
	}
	r.exec(t, `UPDATE signing_horizon SET max_age_ms = 1`) // the next fetch writes the horizon
	create, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = create.Rollback(ctx) }()
	if _, err := create.Exec(ctx, `INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
		SELECT gen_random_uuid(), 1, now(), now(), 'k-' || gen_random_uuid(), 'RS256', public_jwk, private_enc, 'next', now()
		FROM signing_keys WHERE status = 'active'`); err != nil { // its trigger reads the horizon
		t.Fatal(err)
	}
	if c, _, h := r.do(t, "GET", "/.well-known/jwks.json", "", ""); c != 200 || h.Get("Cache-Control") != "public, max-age=600" {
		t.Fatalf("the fetch that writes the horizon: %d %q", c, h.Get("Cache-Control"))
	}
	err = create.Commit(ctx)
	if pe := (*pgconn.PgError)(nil); !errors.As(err, &pe) || pe.Code != "40001" {
		t.Fatalf("the create that read the old horizon: %v, want 40001", err)
	}
}
