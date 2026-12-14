// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// sacks is a store of sack (a title, a long body) with n records of a body of size bytes, the first titled "open", the others "closed".
func sacks(t *testing.T, n, size int) *postgres.Store {
	t.Helper()
	sack := model.Resource{Name: "sack", Plural: "sacks", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "body", Type: model.String}}}
	s := newStore(t, []model.Resource{sack}).(*postgres.Store)
	for i := range n {
		title := map[bool]string{true: "open", false: "closed"}[i == 0]
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			return tx.Insert("sack", model.NewRecord(model.Record{"title": title, "body": strings.Repeat("x", size)}, model.Stamp{}))
		}); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// A list masks in SQL: a hidden value never leaves the database. Twelve bodies of 1 MiB, shown on the open sack only, send about one.
func TestMaskAHiddenValueIsNeverRead(t *testing.T) {
	t.Parallel()
	s := sacks(t, 12, 1<<20)
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 50, Answer: true,
		Mask: map[string][]model.Where{"body": {{Field: "title", Type: model.String, Cmp: model.Eq, Value: "open"}}}}
	recs, sent := listSack(t, s, q)
	if sent > 2<<20 {
		t.Errorf("the database sent %d bytes: the hidden bodies were read", sent)
	}
	shown := 0
	for _, r := range recs {
		if _, has := r["body"]; has {
			shown++
			if r["title"] != "open" {
				t.Errorf("a closed sack shows its body")
			}
		}
	}
	if len(recs) != 12 || shown != 1 {
		t.Errorf("%d records, %d bodies shown; want 12 and 1", len(recs), shown)
	}
}

// listSack is the records of a list of sack under q, and the bytes the database sends for its statement.
func listSack(t *testing.T, s *postgres.Store, q model.Query) ([]model.Record, int) {
	t.Helper()
	sent := 0
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		sql, args, err := s.ListSQLForTest(t.Context(), tx, "sack", q)
		if err != nil {
			return err
		}
		rows, err := tx.Query(t.Context(), sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			for _, v := range rows.RawValues() {
				sent += len(v)
			}
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	var recs []model.Record
	if err := s.View(t.Context(), func(tx model.Tx) (err error) { recs, err = tx.List("sack", q); return err }); err != nil {
		t.Fatal(err)
	}
	return recs, sent
}

// A mask condition SQL cannot compile hides its field (fail closed): no raw value is read to be judged after. Ten bodies of 1 MiB under
// a condition on a field with no column: every record listed, no body shown, none sent.
func TestMaskAConditionSQLCannotCompileHidesTheField(t *testing.T) {
	t.Parallel()
	s := sacks(t, 10, 1<<20)
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 50, Answer: true,
		Mask: map[string][]model.Where{"body": {{Field: "nope", Type: model.String, Cmp: model.Eq, Value: "open"}}}}
	recs, sent := listSack(t, s, q)
	if sent > 1<<20 {
		t.Errorf("the database sent %d bytes: a body under a condition SQL cannot compile was read", sent)
	}
	if len(recs) != 10 {
		t.Errorf("%d records, want 10", len(recs))
	}
	for _, r := range recs {
		if _, has := r["body"]; has {
			t.Errorf("a body is shown under a condition SQL cannot compile")
		}
	}
}

// A failed compile leaves nothing behind: the mask of body reads an aggregate (a CTE, read twice so shared, with its own parameter) and
// then a field with no column; the mask of title reads the same aggregate after it and must get its own CTE and parameters.
func TestMaskAFailedCompileLeavesNoState(t *testing.T) {
	t.Parallel()
	s := sacks(t, 3, 10)
	open := &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "sack",
		Where: []model.Where{{Field: "title", Type: model.String, Cmp: model.Eq, Value: "open"}}}
	one := &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "1"}
	some := model.Where{Left: open, Cmp: model.Gte, Value: one}
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 50, Answer: true, Mask: map[string][]model.Where{
		"body":  {some, {Field: "nope", Type: model.String, Cmp: model.Eq, Value: "x"}},
		"title": {some},
	}}
	recs, _ := listSack(t, s, q)
	if len(recs) != 3 {
		t.Fatalf("%d records, want 3", len(recs))
	}
	for _, r := range recs {
		if _, has := r["body"]; has {
			t.Errorf("a body is shown under a condition SQL cannot compile")
		}
		if _, has := r["title"]; !has {
			t.Errorf("a title is hidden: the count of open sacks is 1")
		}
	}
}
