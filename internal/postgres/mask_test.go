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
	s := sacks(t, 12, 1<<20)
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 50, Answer: true,
		Mask: map[string][]model.Where{"body": {{Field: "title", Type: model.String, Cmp: model.Eq, Value: "open"}}}}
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
	if sent > 2<<20 {
		t.Errorf("the database sent %d bytes: the hidden bodies were read", sent)
	}
	var recs []model.Record
	if err := s.View(t.Context(), func(tx model.Tx) (err error) { recs, err = tx.List("sack", q); return err }); err != nil {
		t.Fatal(err)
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

// A mask condition SQL cannot compile loads the raw value, judged in Go after the read, and the raw bytes loaded stop the page at
// 4 x model.PageBytes: ten hidden bodies of 4 MiB do not all load.
func TestMaskAConditionSQLCannotCompileCapsTheRawBytes(t *testing.T) {
	s := sacks(t, 10, 4<<20)
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 50, Answer: true,
		Mask: map[string][]model.Where{"body": {{Field: "nope", Type: model.String, Cmp: model.Eq, Value: "open"}}}}
	var recs []model.Record
	if err := s.View(t.Context(), func(tx model.Tx) (err error) { recs, err = tx.List("sack", q); return err }); err != nil {
		t.Fatal(err)
	}
	if len(recs) < 2 || len(recs) >= 10 {
		t.Errorf("%d records, want the page stopped by the raw cap", len(recs))
	}
	for _, r := range recs {
		if _, has := r["body"]; has {
			t.Errorf("a body is shown under a condition that does not hold")
		}
	}
}
