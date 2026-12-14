// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// A unique index is found by its columns and its predicate, never by its name: a renamed one passes, and one that is
// missing, or not partial, or over other columns, is a missing unique index, which blocks.
func TestAUniqueIndexIsFoundByItsColumnsAndPredicateNotItsName(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{{Name: "pair", Plural: "pairs", Fields: []model.Field{
		{Name: "code", Type: model.String, MaxLength: 20, Unique: true},
		{Name: "a", Type: model.String, MaxLength: 20},
		{Name: "b", Type: model.String, MaxLength: 20},
	}, Uniques: []model.Unique{{Names: []string{"a", "b"}}}}}
	for _, c := range []struct {
		name, index string // a declared unique index, the single one and the tuple (6.4)
		cols        string
	}{{"single", "pairs_code_key", "code"}, {"tuple", "pairs_a_b_key", "a, b"}} {
		for _, k := range []struct {
			name    string
			sql     []string
			missing bool
		}{
			{"renamed", []string{`ALTER INDEX ` + c.index + ` RENAME TO anything_else`}, false},
			{"dropped", []string{`DROP INDEX ` + c.index}, true},
			{"not partial, under the declared name", []string{`DROP INDEX ` + c.index, `CREATE UNIQUE INDEX ` + c.index + ` ON pairs (` + c.cols + `)`}, true},
			{"not partial, renamed", []string{`DROP INDEX ` + c.index, `CREATE UNIQUE INDEX anything_else ON pairs (` + c.cols + `)`}, true},
			{"partial but not unique", []string{`DROP INDEX ` + c.index, `CREATE INDEX anything_else ON pairs (` + c.cols + `) WHERE deleted_at IS NULL`}, true},
			{"partial over other columns", []string{`DROP INDEX ` + c.index, `CREATE UNIQUE INDEX anything_else ON pairs (id) WHERE deleted_at IS NULL`}, true},
		} {
			t.Run(c.name+" "+k.name, func(t *testing.T) {
				db, u := scratch(t)
				ddl, err := migrate.DDL(rs)
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range append([]string{ddl}, k.sql...) {
					if _, err := db.Exec(s); err != nil {
						t.Fatalf("%s: %v", s, err)
					}
				}
				got, err := migrate.Drift(context.Background(), readOnly(t, u), rs)
				if err != nil {
					t.Fatal(err)
				}
				var missing []migrate.Difference
				for _, d := range got {
					if d.Kind == migrate.UniqueMissing {
						missing = append(missing, d)
					}
				}
				if k.missing != (len(missing) == 1 && missing[0].Name == c.index && missing[0].Kind.Unwaivable()) || len(missing) > 1 {
					t.Errorf("missing=%v wanted %v: %+v", missing, k.missing, got)
				}
				if !k.missing && len(got) != 0 {
					t.Errorf("a renamed index is a difference: %+v", got)
				}
			})
		}
	}
}

// A unique index that PostgreSQL keeps but does not enforce (a CREATE UNIQUE INDEX CONCURRENTLY that failed on duplicates leaves
// one, invalid) is no index: the declared one is missing, under the declared name and under another.
func TestAnInvalidUniqueIndexIsAMissingOne(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{{Name: "pair", Plural: "pairs", Fields: []model.Field{{Name: "code", Type: model.String, MaxLength: 20, Unique: true}}}}
	for _, name := range []string{"pairs_code_key", "anything_else"} {
		t.Run(name, func(t *testing.T) {
			db, u := scratch(t)
			ddl, err := migrate.DDL(rs)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{ddl, `DROP INDEX pairs_code_key`,
				`INSERT INTO pairs (id, version, created_at, updated_at, code) VALUES (gen_random_uuid(), 1, now(), now(), 'x'), (gen_random_uuid(), 1, now(), now(), 'x')`} {
				if _, err := db.Exec(s); err != nil {
					t.Fatalf("%s: %v", s, err)
				}
			}
			if _, err := db.Exec(`CREATE UNIQUE INDEX CONCURRENTLY ` + name + ` ON pairs (code) WHERE deleted_at IS NULL`); err == nil {
				t.Fatal("the index was made over duplicates")
			}
			got, err := migrate.Drift(context.Background(), readOnly(t, u), rs)
			if err != nil || !slices.ContainsFunc(got, func(d migrate.Difference) bool { return d.Kind == migrate.UniqueMissing && d.Name == "pairs_code_key" }) {
				t.Errorf("%+v, %v", got, err)
			}
		})
	}
}

// A tuple is a set: an index over (b, a) is the declared (a, b), and a second copy of an index is still said to be not declared.
func TestATupleIndexInAnotherOrderPassesAndACopyIsNotDeclared(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{{Name: "pair", Plural: "pairs", Fields: []model.Field{
		{Name: "a", Type: model.String, MaxLength: 20}, {Name: "b", Type: model.String, MaxLength: 20},
	}, Uniques: []model.Unique{{Names: []string{"a", "b"}}}}}
	db, u := scratch(t)
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{ddl, `DROP INDEX pairs_a_b_key`, `CREATE UNIQUE INDEX pairs_a_b_key ON pairs (b, a) WHERE deleted_at IS NULL`} {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	got, err := migrate.Drift(context.Background(), readOnly(t, u), rs)
	if err != nil || slices.ContainsFunc(got, func(d migrate.Difference) bool { return d.Kind.Blocking() }) {
		t.Errorf("(b, a) blocks: %+v, %v", got, err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX a_copy ON pairs (b, a) WHERE deleted_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	got, err = migrate.Drift(context.Background(), readOnly(t, u), rs)
	if err != nil || !slices.ContainsFunc(got, func(d migrate.Difference) bool { return d.Kind == migrate.IndexExtra && d.Name == "a_copy" }) {
		t.Errorf("the copy is not said: %+v, %v", got, err)
	}
}
