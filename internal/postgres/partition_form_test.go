// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// formWorld is a store of notes with a required edge to a company (company_id, NOT NULL) and an optional one (stamp_id, nullable: the shape of
// the partition stamp of a flow table), and the SQL a list of the request makes of a scope on either column.
type formWorld struct {
	t    *testing.T
	s    *postgres.Store
	note model.Resource
}

func newFormWorld(t *testing.T) *formWorld {
	t.Helper()
	company := model.Resource{Name: "company", Plural: "companies", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}}
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{
		{Name: "company_id", Type: model.Ref, Target: "company", Immutable: true},
		{Name: "stamp_id", Type: model.Ref, Target: "stamp", Optional: true},
	}}
	stamp := model.Resource{Name: "stamp", Plural: "stamps", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}}
	peers := map[string]model.Resource{"company": company, "note": note, "stamp": stamp}
	company.Peers, note.Peers, stamp.Peers = peers, peers, peers
	return &formWorld{t: t, s: newStore(t, []model.Resource{company, stamp, note}).(*postgres.Store), note: note}
}

// listOf is the list the generated row makes of a column and the ids: the allow side is every record, the deny side the column not in the
// list of the request; the SQL, the parameters and the notes the store answers.
func (w *formWorld) listOf(field string, ids []any) (string, []any, []model.Record) {
	w.t.Helper()
	ws, err := w.note.Scope([]model.Cond{model.CondUnless(model.CondAll(), model.CondNotInArray(field, ids))})
	if err != nil {
		w.t.Fatal(err)
	}
	q := model.Query{Filters: ws, SortField: "created_at", SortType: model.Time, Limit: 50}
	var (
		sql  string
		args []any
		got  []model.Record
	)
	if err := w.s.ViewForTest(w.t.Context(), func(tx pgx.Tx) (err error) {
		sql, args, err = w.s.ListSQLForTest(w.t.Context(), tx, "note", q)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	if err := w.s.View(w.t.Context(), func(tx model.Tx) (err error) { got, err = tx.List("note", q); return err }); err != nil {
		w.t.Fatal(err)
	}
	return sql, args, got
}

// seed makes two companies, two stamps and three notes: company_id is the first company's for the first note and the second's for the others;
// stamp_id is the first stamp's for the first two, and NULL for the third. It returns the ids of the companies, of the stamps and of the notes.
func (w *formWorld) seed() (a, b, sa, sb string, notes []string) {
	w.t.Helper()
	if err := w.s.Do(w.t.Context(), func(tx model.Tx) error {
		for resource, name := range map[*string]string{&a: "company", &b: "company", &sa: "stamp", &sb: "stamp"} {
			rec := model.NewRecord(model.Record{}, model.Stamp{})
			*resource = rec["id"].(string)
			if err := tx.Insert(name, rec); err != nil {
				return err
			}
		}
		for _, n := range []model.Record{{"company_id": a, "stamp_id": sa}, {"company_id": b, "stamp_id": sa}, {"company_id": b}} {
			rec := model.NewRecord(n, model.Stamp{})
			notes = append(notes, rec["id"].(string))
			if err := tx.Insert("note", rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		w.t.Fatal(err)
	}
	return a, b, sa, sb, notes
}

// C16: the list of the request on a NOT NULL column is written as the positive form `col = ANY($n)`, which an index of the column serves.
func TestThePositiveFormNeedsANotNullColumn(t *testing.T) {
	w := newFormWorld(t)
	a, _, _, _, notes := w.seed()
	sql, _, got := w.listOf("company_id", []any{a})
	if !strings.Contains(sql, `"company_id" = ANY($`) || strings.Contains(sql, "<> ALL") || strings.Contains(sql, "IS FALSE") {
		t.Errorf("the list on a NOT NULL column is not the positive form:\n%s", sql)
	}
	if len(got) != 1 || got[0]["id"] != notes[0] {
		t.Errorf("the notes of the first company: %v, want [%s]", got, notes[0])
	}
}

// C16: a nullable column (the stamp of a flow table) keeps the deny form `(col <> ALL($n)) IS FALSE`: with the positive form the answer would be
// the same here, but a NULL is not FALSE and the rewrite is sound only for a NOT NULL column. A note with no stamp is outside the list.
func TestTheStampTableKeepsTheDenyForm(t *testing.T) {
	w := newFormWorld(t)
	_, _, sa, sb, notes := w.seed()
	sql, _, got := w.listOf("stamp_id", []any{sa})
	if strings.Contains(sql, `"stamp_id" = ANY`) || !strings.Contains(sql, `"stamp_id" <> ALL($`) || !strings.Contains(sql, "IS FALSE") {
		t.Errorf("the list on a nullable column is not the deny form:\n%s", sql)
	}
	ids := []string{}
	for _, r := range got {
		ids = append(ids, r["id"].(string))
	}
	slices.Sort(ids)
	if want := slices.Sorted(slices.Values(notes[:2])); !slices.Equal(ids, want) {
		t.Errorf("the notes stamped with the first company: %v, want %v (the note with no stamp is out)", ids, want)
	}
	if _, _, got := w.listOf("stamp_id", []any{sb}); len(got) != 0 {
		t.Errorf("a list of the second stamp reads %d notes, want none: none holds it, and the NULL stamp denies", len(got))
	}
}

// C17: the list the engine computed is the one array parameter of the statement, whole and in order, and a list of 5,000 ids binds no more
// parameters than a list of two.
func TestTheRowBindsTheListAsOneArray(t *testing.T) {
	w := newFormWorld(t)
	for _, n := range []int{2, 5000} {
		ids := make([]any, n)
		want := make([]string, n)
		for i := range ids {
			want[i] = model.NewID()
			ids[i] = want[i]
		}
		_, args, _ := w.listOf("company_id", ids)
		var got []string
		arrays := 0
		for _, a := range args {
			if list, ok := a.([][16]byte); ok {
				arrays++
				for _, id := range list {
					got = append(got, fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:]))
				}
			}
		}
		if arrays != 1 || !slices.Equal(got, want) || len(args) != 2 { // the array and the LIMIT
			t.Errorf("a list of %d ids: %d array parameters of %d members, %d parameters in all, want one array equal to the list and the limit", n, arrays, len(got), len(args))
		}
	}
}
