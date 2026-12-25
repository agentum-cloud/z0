// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

func keysResource(u model.Unique) model.Resource {
	r := model.Resource{Name: "signing_key", Plural: "signing_keys", Fields: []model.Field{
		{Name: "alg", Type: model.String, MaxLength: 10},
		{Name: "status", Type: model.String, Enum: []string{"next", "active", "retired"}},
		{Name: "revoked_at", Type: model.Time, Optional: true},
	}}
	if u.Names != nil {
		r.Uniques = []model.Unique{u}
	}
	return r
}

var deferredTuple = model.Unique{Names: []string{"alg", "status"}, Field: "status", In: []string{"active", "next"}, Deferred: true}

// TestDiffWritesADeferredExclusion: a deferred tuple is an EXCLUDE constraint with its predicate and DEFERRABLE INITIALLY DEFERRED, in
// the CREATE TABLE of a diff from empty and in the ALTER TABLE of a table that exists; the directory then reaches the declaration (check
// is clean), the database that ran it has no drift, and the same constraint that is not deferrable is listed as missing.
func TestDiffWritesADeferredExclusion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const want = `EXCLUDE ("alg" WITH =, "status" WITH =) WHERE ((status = ANY (ARRAY['active'::text, 'next'::text])) AND (deleted_at IS NULL)) DEFERRABLE INITIALLY DEFERRED`
	for _, existing := range []bool{false, true} {
		rs := []model.Resource{keysResource(deferredTuple)}
		_, devURL := scratch(t)
		cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
		if existing {
			if _, err := migrate.Diff(ctx, cfg, []model.Resource{keysResource(model.Unique{})}, "a_table"); err != nil {
				t.Fatal(err)
			}
		}
		file, err := migrate.Diff(ctx, cfg, rs, "b_exclusion")
		if err != nil || file == "" {
			t.Fatalf("existing %v: %q, %v", existing, file, err)
		}
		text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
		if !strings.Contains(string(text), want) || strings.Contains(string(text), "CONCURRENTLY") {
			t.Errorf("existing %v: the diff has not the deferred exclusion, or builds it concurrently:\n%s", existing, text)
		}
		if existing != strings.Contains(string(text), "ALTER TABLE") {
			t.Errorf("existing %v: the file is a CREATE TABLE or an ALTER TABLE the other way:\n%s", existing, text)
		}
		if err := migrate.Check(ctx, cfg, rs); err != nil {
			t.Errorf("existing %v: check after the diff: %v", existing, err)
		}
		db, _ := scratch(t)
		for _, f := range sqlFiles(t, cfg.Dir) {
			b, _ := os.ReadFile(f)
			if _, err := db.ExecContext(ctx, string(b)); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
		}
		if ds, err := migrate.Drift(ctx, db, rs); err != nil || len(ds) != 0 {
			t.Errorf("existing %v: drift of the database the files made: %v, %v", existing, ds, err)
		}
		// the same constraint that checks at each write is not the declared one
		for _, q := range []string{
			`ALTER TABLE signing_keys DROP CONSTRAINT signing_keys_alg_status_key`,
			`ALTER TABLE signing_keys ADD CONSTRAINT signing_keys_alg_status_key EXCLUDE USING btree (alg WITH =, status WITH =) WHERE (status IN ('active', 'next') AND deleted_at IS NULL)`,
		} {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		ds, err := migrate.Drift(ctx, db, rs)
		if err != nil || len(ds) != 1 || ds[0].Kind != migrate.UniqueMissing || !ds[0].Kind.Blocking() {
			t.Errorf("existing %v: drift of a constraint that is not deferrable: %v, %v", existing, ds, err)
		}
	}
}

// TestAPredicateMatchesAHandIndex: a unique index written by hand, under any name, with the predicate WhereNull gives plus the live
// one, is the declared tuple: no change is planned and no drift is told. One with another predicate is not.
func TestAPredicateMatchesAHandIndex(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := keysResource(model.Unique{Names: []string{"alg", "status"}, Field: "revoked_at"})
	rs := []model.Resource{r}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ddl, `WHERE ((revoked_at IS NULL) AND (deleted_at IS NULL))`) {
		t.Errorf("the declared index has not the two predicates:\n%s", ddl)
	}
	for _, c := range []struct {
		hand    string
		matches bool
	}{
		{`CREATE UNIQUE INDEX other_name ON signing_keys (alg, status) WHERE revoked_at IS NULL AND deleted_at IS NULL`, true},
		{`CREATE UNIQUE INDEX other_name ON signing_keys (alg, status) WHERE deleted_at IS NULL`, false},
		{`CREATE UNIQUE INDEX other_name ON signing_keys (alg, status) WHERE status = 'active' AND deleted_at IS NULL`, false},
	} {
		db, _ := scratch(t)
		base, err := migrate.DDL([]model.Resource{keysResource(model.Unique{})})
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{base, c.hand} {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		ds, err := migrate.Drift(ctx, db, rs)
		if err != nil {
			t.Fatal(err)
		}
		if c.matches && len(ds) != 0 {
			t.Errorf("%s: drift %v, want none", c.hand, ds)
		}
		if !c.matches && !hasKind(ds, migrate.UniqueMissing) {
			t.Errorf("%s: drift %v, want the declared index missing", c.hand, ds)
		}
	}
}

func hasKind(ds []migrate.Difference, k migrate.Kind) bool {
	for _, d := range ds {
		if d.Kind == k {
			return true
		}
	}
	return false
}
