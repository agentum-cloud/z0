// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// outer is the open term of the field f of the record, as condition.RecordValue binds $record.f.
func outer(f string, t model.Type) *model.Expr {
	return &model.Expr{Op: model.ExprOuter, Type: t, Field: f}
}

func lit(t model.Type, v any) *model.Expr { return &model.Expr{Op: model.ExprLit, Type: t, Value: v} }

var priced = model.Resource{Name: "sale", Plural: "sales", Fields: []model.Field{
	{Name: "qty", Type: model.Int}, {Name: "price", Type: model.Decimal, Precision: 10, Scale: 2}, {Name: "title", Type: model.String, Optional: true}}}

// A generation expression is the twin of a filter with every literal written in the text (a statement of DDL takes no parameter) and each
// column of the row bare; where the value may not be computed (a division) it is a CASE, NULL there.
func TestColumnSQLWritesLiteralsAndBareColumns(t *testing.T) {
	t.Parallel()
	got, err := postgres.ColumnSQL(priced, &model.Expr{Op: model.ExprMul, Type: model.Decimal, Args: []*model.Expr{outer("qty", model.Int), outer("price", model.Decimal)}})
	if want := `("qty"::numeric * "price"::numeric::numeric)`; err != nil || got != want {
		t.Errorf("qty * price: %q %v, want %q", got, err, want)
	}
	got, err = postgres.ColumnSQL(priced, &model.Expr{Op: model.ExprFn, Fn: model.FnConcat, Type: model.String, Args: []*model.Expr{outer("title", model.String), lit(model.String, `it's \`)}})
	if want := `("title"::text || 'it''s \'::text::text)`; err != nil || got != want {
		t.Errorf("concat: %q %v, want %q", got, err, want)
	}
	got, err = postgres.ColumnSQL(priced, &model.Expr{Op: model.ExprDiv, Type: model.Decimal, Args: []*model.Expr{outer("qty", model.Int), lit(model.Decimal, "4")}})
	if err != nil || !strings.HasPrefix(got, "CASE WHEN ") || !strings.HasSuffix(got, " END") || !strings.Contains(got, "'4'::numeric") {
		t.Errorf("a division: %q %v, want a CASE over the literal 4", got, err)
	}
	// split_part with a literal delimiter: no comparison of two texts (PostgreSQL refuses one in a generation expression), the empty one NULL
	split := func(delim string) string {
		got, err := postgres.ColumnSQL(priced, &model.Expr{Op: model.ExprFn, Fn: model.FnSplitPart, Type: model.String,
			Args: []*model.Expr{outer("title", model.String), lit(model.String, delim), lit(model.Decimal, "2")}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := split("@"); strings.Contains(got, "NULLIF") || strings.Contains(got, "<> ''") || !strings.Contains(got, `split_part("title"::text, '@'::text::text, `) {
		t.Errorf("split_part at @: %s", got)
	}
	if got := split(""); !strings.HasPrefix(got, "CASE WHEN FALSE AND ") || !strings.Contains(got, "(CASE WHEN FALSE THEN ''::text::text END)") {
		t.Errorf("split_part at the empty text: %s, want NULL", got)
	}
	if _, err := postgres.ColumnSQL(priced, outer("nothing", model.Int)); err == nil {
		t.Error("a column the table lacks was written")
	}
}

// A CHECK is the filter of its condition, each value a literal of SQL of its kind; a value no literal writes, or a condition of nothing, is
// an error.
func TestCheckSQLWritesEachKindAsALiteral(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "k", Plural: "ks", Fields: []model.Field{{Name: "n", Type: model.Int}, {Name: "b", Type: model.Bool},
		{Name: "at", Type: model.Time}, {Name: "day", Type: model.Date}, {Name: "ip", Type: model.IP}, {Name: "s", Type: model.String},
		{Name: "ref", Type: model.Ref, Target: "k"}, {Name: "tags", Type: model.Strings}}}
	got, err := postgres.CheckSQL(r, []model.Where{{Field: "n", Cmp: model.Gt, Value: json.Number("12")}, {Field: "b", Cmp: model.Eq, Value: true},
		{Field: "at", Cmp: model.Lt, Value: "2026-01-02T03:04:05Z"}, {Field: "day", Cmp: model.Gte, Value: "2026-01-02"},
		{Field: "ip", Cmp: model.Eq, Value: "10.0.0.1"}, {Field: "s", Cmp: model.Eq, Value: "o'k"},
		{Field: "ref", Cmp: model.Eq, Value: "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c"},
		{Field: "s", Cmp: model.Eq, Value: &model.Expr{Op: model.ExprOuter, Type: model.String, Field: "s"}}})
	want := `"n" > 12 AND "b" = true AND "at" < '2026-01-02T03:04:05Z' AND "day" >= '2026-01-02T00:00:00Z' AND "ip" = '10.0.0.1/32' AND "s" = 'o''k' AND ` +
		`"ref" = '3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c' AND "s" = "s"`
	if err != nil || got != want {
		t.Errorf("the check:\n%s %v\nwant\n%s", got, err, want)
	}
	if _, err := postgres.CheckSQL(r, []model.Where{{Field: "tags", Cmp: model.Eq, Value: []any{"a"}}}); err == nil || !strings.Contains(err.Error(), "cannot be written") {
		t.Errorf("a list value: %v, want an error", err)
	}
	if _, err := postgres.CheckSQL(r, nil); err == nil {
		t.Error("a check of nothing was written")
	}
	if got, err := postgres.CheckSQL(r, []model.Where{{Field: "n", Cmp: model.In, Value: []any{}}}); err == nil { // the top of a filter: no empty in
		t.Errorf("an empty in at the top: %q", got)
	}
}

// A number past its column (SQLSTATE 22003: a generated total past numeric(p,s) or bigint, a cast of a row's text in an app's trigger) is a
// DatabaseRefusal, as a CHECK is, never a 500; its words are fixed, never PostgreSQL's, which quote the text of a cast (review L1).
func TestANumberPastItsColumnIsARefusal(t *testing.T) {
	t.Parallel()
	db := newDB(t, Resources())
	var n int64
	err := db.QueryRow(t.Context(), `SELECT '99999999999999999999'::bigint`).Scan(&n)
	pe, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pe.Code != "22003" || !strings.Contains(pe.Message, "99999999999999999999") {
		t.Fatalf("the cast: %v, want PostgreSQL's 22003 that quotes the text", err)
	}
	dr, ok := errors.AsType[*model.DatabaseRefusal](postgres.Refusal(err))
	if !ok || dr.Msg != postgres.OutOfRange || strings.Contains(dr.Error(), "9999") || !errors.Is(dr, pe) {
		t.Fatalf("22003: %v, want a DatabaseRefusal of fixed words that hold no value", dr)
	}
}

// A generated column stores what the grammar computes (the twin of each operation), NULL where it cannot be computed, and a value past the
// column refuses the write as a rule of the database; a fold column holds the app's fold of its field, written with every write and filled
// by the backfill for a row that lacks it, and refolded.
func TestAGeneratedColumnStoresWhatTheGrammarComputes(t *testing.T) {
	t.Parallel()
	total := &model.Expr{Op: model.ExprFn, Fn: model.FnRound, Type: model.Decimal, Args: []*model.Expr{{Op: model.ExprDiv, Type: model.Decimal,
		Args: []*model.Expr{{Op: model.ExprMul, Type: model.Decimal, Args: []*model.Expr{outer("qty", model.Int), outer("price", model.Decimal)}}, outer("parts", model.Int)}},
		lit(model.Decimal, "2")}}
	r := model.Resource{Name: "line", Plural: "lines", Fold: strings.ToUpper, Fields: []model.Field{
		{Name: "qty", Type: model.Int}, {Name: "parts", Type: model.Int}, {Name: "price", Type: model.Decimal, Precision: 10, Scale: 2},
		{Name: "title", Type: model.String, Optional: true, Filter: true, Search: true, MaxLength: 100},
		{Name: "total", Type: model.Decimal, Precision: 4, Scale: 2, Optional: true, Generated: true, GeneratedAs: "x"},
		{Name: "key", Type: model.String, Optional: true, Generated: true, GeneratedAs: "x", FoldFrom: "title"}}}
	sql, err := postgres.ColumnSQL(r, total)
	if err != nil {
		t.Fatal(err)
	}
	r.Fields[4].GeneratedSQL = sql
	rs := model.Link([]model.Resource{r})
	pgtest.Own(t) // the test drops a column
	pool := newDB(t, rs)
	store, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(id, qty, parts, price string) (model.Record, error) { // ids near the top: the backfill's walk from a random id meets them first
		rec := model.StampCreate(model.Record{"id": "ffffffff-ffff-4fff-bfff-fffffffffff" + id, "qty": json.Number(qty), "parts": json.Number(parts),
			"price": price, "title": "abc", "key": "mine"}, model.Stamp{})
		return rec, store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("line", rec) })
	}
	for _, c := range []struct{ id, qty, parts, price, want string }{
		{"1", "3", "2", "1.25", "1.88"}, // 3.75 / 2 = 1.875, half-even to 1.88
		{"2", "3", "4", "1.25", "0.94"}, // 0.9375
		{"3", "1", "0", "1.25", ""},     // a division by zero: NULL
	} {
		rec, err := insert(c.id, c.qty, c.parts, c.price)
		if got, _ := rec["total"].(string); err != nil || got != c.want || rec["key"] != "ABC" {
			t.Errorf("%s * %s / %s: total %v key %v (%v), want %q and the fold ABC", c.qty, c.price, c.parts, rec["total"], rec["key"], err, c.want)
		}
	}
	_, err = insert("4", "1000", "1", "1.00")
	if dr, ok := errors.AsType[*model.DatabaseRefusal](err); !ok || dr.Msg != postgres.OutOfRange {
		t.Errorf("a total past numeric(4,2): %v, want the refusal of a number past its column", err)
	}
	// the backfill fills a fold the row lacks, the field's own and the Search's; the refold writes them again
	folds := func() string {
		var k, s *string
		if err := pool.QueryRow(t.Context(), `SELECT "key", "title_fold" FROM lines WHERE "qty" = 3 AND "parts" = 2`).Scan(&k, &s); err != nil || k == nil || s == nil {
			t.Fatalf("the folds: %v", err)
		}
		return *k + " " + *s
	}
	exec := func(sql string) {
		if _, err := pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	version := func() (v int) {
		if err := pool.QueryRow(t.Context(), `SELECT "version" FROM lines WHERE "qty" = 3 AND "parts" = 2`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	exec(`UPDATE lines SET "key" = NULL, "title_fold" = NULL`)
	v := version()
	if err := store.BackfillFolds(t.Context()); err != nil || folds() != "ABC ABC" || version() != v+1 {
		t.Errorf("the backfill: %v, version %d after %d, want ABC in both and one version more for the key (review 18.61 L7)", err, version(), v)
	}
	exec(`UPDATE lines SET "key" = 'stale', "title_fold" = 'stale'`)
	if err := store.RefoldFolds(t.Context(), "line"); err != nil || folds() != "ABC ABC" {
		t.Errorf("the refold: %v, want ABC in both", err)
	}
	// the start fills what is NULL and refolds nothing that holds a text once the mark is written: a GeneratedAs fold whose field changed is
	// refolded by its mark (TestAStartRefoldsAFoldWhoseMarkDiffers), a change of the app's Fold is RefoldFolds's (review 18.61 L6)
	exec(`UPDATE lines SET "key" = 'admin', "title_fold" = 'stale'`)
	v = version()
	if err := store.BackfillFolds(t.Context()); err != nil || folds() != "admin stale" || version() != v {
		t.Errorf("the start: %v %q at version %d after %d, want no row written", err, folds(), version(), v)
	}
	if err := store.RefoldFolds(t.Context(), "line"); err != nil || folds() != "ABC ABC" || version() != v+1 {
		t.Errorf("the refold: %v %q at version %d after %d, want ABC in both and one version more for the key", err, folds(), version(), v)
	}
	exec(`UPDATE lines SET "title_fold" = 'stale'`)
	v = version()
	if err := store.RefoldFolds(t.Context(), "line"); err != nil || folds() != "ABC ABC" || version() != v {
		t.Errorf("the refold of the Search's text alone: %v, version %d after %d, want ABC and no new version (the text is in no body)", err, version(), v)
	}
	exec(`ALTER TABLE lines DROP COLUMN "key"`) // a fold the walk cannot write is the error of the backfill
	if err := store.BackfillFolds(t.Context()); err == nil {
		t.Error("the backfill of a column that is gone said nothing")
	}
}

// Review 18.61 L6 and e19-13d H1 (and L3, Seams: the stored value of a GeneratedAs fold is the fold of its field): the mark of a fold column
// (model.FoldsTable) names the field it was folded from; a start where it is missing or names another field refolds every row and writes it,
// and a start where it matches writes no row. key and other are folds; (b) a plain key a user wrote ("admin") becomes the fold of customer;
// (P1) the fold then reads name, a change no migration holds; (P3) the key is plain again, a user writes it, and the release that folds name
// comes back (a rollback). An empty field folds to NULL. A database without the table of the marks blocks the start.
func TestAStartRefoldsAFoldWhoseMarkDiffers(t *testing.T) {
	t.Parallel()
	plain := model.Resource{Name: "tag", Plural: "tags", Fold: strings.ToUpper, Fields: []model.Field{
		{Name: "customer", Type: model.String, Optional: true}, {Name: "name", Type: model.String, Optional: true},
		{Name: "key", Type: model.String, Optional: true}, {Name: "other", Type: model.String, Optional: true}}}
	foldOf := func(field string) []model.Resource { // other folds customer; key folds field, "" for none
		r := plain
		r.Fields = slices.Clone(plain.Fields)
		r.Fields[3].Generated, r.Fields[3].GeneratedAs, r.Fields[3].FoldFrom = true, "x", "customer"
		if field != "" {
			r.Fields[2].Generated, r.Fields[2].GeneratedAs, r.Fields[2].FoldFrom = true, "x", field
		}
		return model.Link([]model.Resource{r})
	}
	pgtest.Own(t) // the migration of the first fold creates a table
	pool := newDB(t, model.Link([]model.Resource{plain}))
	open := func(rs []model.Resource) *postgres.Store {
		s, err := postgres.New(t.Context(), pool, rs)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	written := open(model.Link([]model.Resource{plain}))
	ids := []string{"ffffffff-ffff-4fff-bfff-fffffffffff1", "ffffffff-ffff-4fff-bfff-fffffffffff2", "ffffffff-ffff-4fff-bfff-fffffffffff3"}
	for i, rec := range []model.Record{{"customer": "bo", "name": "ann", "key": "admin"}, {"name": "cy", "key": "admin"}, {"customer": "di", "key": "DI"}} {
		rec["id"] = ids[i]
		if err := written.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("tag", model.StampCreate(rec, model.Stamp{})) }); err != nil {
			t.Fatal(err)
		}
	}
	keys := func() (out, xmins, versions []string) {
		for _, id := range ids {
			var k *string
			var x, v string
			if err := pool.QueryRow(t.Context(), `SELECT "key", xmin::text, "version"::text FROM tags WHERE id = $1`, id).Scan(&k, &x, &v); err != nil {
				t.Fatal(err)
			}
			s := "NULL"
			if k != nil {
				s = *k
			}
			out, xmins, versions = append(out, s), append(xmins, x), append(versions, v)
		}
		return out, xmins, versions
	}
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: pgtest.Scratch(t, "")}
	// migration writes the file of rs and applies it to the app's database, which newDB made as the first file does; it returns the text
	migration := func(rs []model.Resource, name string, apply bool) string {
		t.Helper()
		file, err := migrate.Diff(t.Context(), cfg, rs, name)
		if err != nil || file == "" {
			t.Fatalf("diff %s: %q %v", name, file, err)
		}
		text, err := os.ReadFile(filepath.Join(cfg.Dir, file)) // #nosec G304 -- the test's own directory
		if err != nil {
			t.Fatal(err)
		}
		if apply {
			if _, err := pool.Exec(t.Context(), string(text)); err != nil {
				t.Fatalf("apply %s: %v\n%s", name, err, text)
			}
		}
		return string(text)
	}
	start := func(rs []model.Resource) (got, xmins, versions []string) {
		t.Helper()
		if err := open(rs).BackfillFolds(t.Context()); err != nil {
			t.Fatal(err)
		}
		return keys()
	}
	marks := func() (out []string) {
		rows, err := pool.Query(t.Context(), `SELECT "table" || '.' || "column" || ' ' || "mark" FROM z0_folds ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var m string
			if err := rows.Scan(&m); err != nil {
				t.Fatal(err)
			}
			out = append(out, m)
		}
		return out
	}
	migration(model.Link([]model.Resource{plain}), "a_plain", false)
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()
	ds, err := migrate.Drift(t.Context(), db, foldOf("customer"))
	if err != nil || !slices.ContainsFunc(ds, func(d migrate.Difference) bool {
		return d.Kind == migrate.TableMissing && d.Table == model.FoldsTable.Name
	}) {
		t.Errorf("a database without the table of the marks: %v %v, want the table missing, which blocks the start", ds, err)
	}
	if text := migration(foldOf("customer"), "b_fold", true); !strings.Contains(text, `CREATE TABLE "z0_folds"`) || strings.Contains(text, "UPDATE") { // (b)
		t.Errorf("the migration of the first fold does not create the table of the marks, or writes rows:\n%s", text)
	}
	// review 18.61 L7: the key is in the body, so a row whose key changed is a new version (a cached ETag would serve the old key); other
	// changes too where customer has a value
	got, before, versions := start(foldOf("customer"))
	if !slices.Equal(got, []string{"BO", "NULL", "DI"}) || !slices.Equal(versions, []string{"3", "2", "2"}) {
		t.Errorf("a plain key become the fold of customer: %v at versions %v, want BO NULL DI at 3 2 2", got, versions)
	}
	if m := marks(); !slices.Equal(m, []string{"tags.key customer", "tags.other customer"}) {
		t.Errorf("the marks after the refold: %v", m)
	}
	if again, err := migrate.Diff(t.Context(), cfg, foldOf("customer"), "b_again"); err != nil || again != "" {
		t.Errorf("a second diff of the same fold wrote %q, %v", again, err)
	}
	if got, after, again := start(foldOf("customer")); !slices.Equal(after, before) || !slices.Equal(again, versions) || !slices.Equal(got, []string{"BO", "NULL", "DI"}) {
		t.Errorf("a start with the same fold wrote rows: xmin %v then %v, versions %v then %v (review 18.61 L6)", before, after, versions, again)
	}
	// P1: the release that folds name starts with no migration applied (none holds the change: the column is the same)
	if file, err := migrate.Diff(t.Context(), cfg, foldOf("name"), "c_name"); err != nil || file != "" {
		t.Errorf("the change of a fold's field wrote a migration %q, %v", file, err)
	}
	if got, _, versions := start(foldOf("name")); !slices.Equal(got, []string{"ANN", "CY", "NULL"}) || !slices.Equal(versions, []string{"4", "3", "3"}) {
		t.Errorf("the fold of name in place of customer's: %v at versions %v, want ANN CY NULL at 4 3 3", got, versions)
	}
	// P3: the key is plain (its mark goes), a user writes it, and the release that folds name comes back
	if start(foldOf("")); !slices.Equal(marks(), []string{"tags.other customer"}) {
		t.Errorf("the marks once the key is plain: %v, want other's alone", marks())
	}
	if _, err := pool.Exec(t.Context(), `UPDATE tags SET "key" = 'ADMIN'`); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := start(foldOf("name")); !slices.Equal(got, []string{"ANN", "CY", "NULL"}) || !slices.Equal(marks(), []string{"tags.key name", "tags.other customer"}) {
		t.Errorf("the fold of name again, over a plain key a user wrote: %v, want ANN CY NULL", got)
	}
	// e19-13d F1 (probe Q2): a release with no fold at all, its DROP of the table of the marks not applied, still deletes every mark, so
	// the rollback to the release that folds name refolds what a user wrote
	if start(model.Link([]model.Resource{plain})); len(marks()) != 0 {
		t.Errorf("the marks once no field is a fold: %v, want none", marks())
	}
	if _, err := pool.Exec(t.Context(), `UPDATE tags SET "key" = 'ADMIN', "other" = 'ADMIN'`); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := start(foldOf("name")); !slices.Equal(got, []string{"ANN", "CY", "NULL"}) || !slices.Equal(marks(), []string{"tags.key name", "tags.other customer"}) {
		t.Errorf("the folds again after a release with none, over keys a user wrote: %v and marks %v, want ANN CY NULL", got, marks())
	}
}
