// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

// countingTx counts what a judgement asks; every count is 0 and every list is {a}.
type countingTx struct {
	Tx
	aggs, lists int
}

func (t *countingTx) Aggregate(string, Agg, string, []Where) (string, bool, error) {
	t.aggs++
	return "0", true, nil
}

func (t *countingTx) Members(*Expr) ([]any, bool, error) {
	t.lists++
	return []any{"a"}, true, nil
}

// One input read by ten rows is one aggregate of the bound and one of the judgement; the next record is asked again.
func TestAReadInSeveralPlacesIsCountedAndAskedOnce(t *testing.T) {
	shares := func(level int) *Expr {
		return &Expr{Op: ExprAgg, Agg: AggCount, Resource: "share", Conds: []Cond{
			CondExpr("doc_id", nil, Eq, &Expr{Op: ExprOuter, Field: "id"}), CondEq("level", level),
		}}
	}
	levels := &Expr{Op: ExprValues, Field: "doc_id", Resource: "share"}
	one := &Expr{Op: ExprLit, Type: Decimal, Value: "1"}
	row := func(level int) Cond {
		// the list holds, the count does not: every row is judged, and asks both
		return CondAll(CondExpr("id", nil, NotIn, levels), CondExpr("", shares(level), Gte, one))
	}
	var rows []Cond
	for range 10 {
		rows = append(rows, row(1))
	}
	fs, err := treeApp().Scope([]Cond{CondAny(rows...)})
	if err != nil {
		t.Fatal(err)
	}
	size := func(rows int) (nodes, aggs int) {
		app := treeApp()
		size := &scopeSize{root: &app}
		var cs []Cond
		for range rows {
			cs = append(cs, row(1))
		}
		if _, err := app.scope([]Cond{CondAny(cs...)}, 0, size); err != nil {
			t.Fatal(err)
		}
		return size.nodes, size.aggs
	}
	one1, _ := size(1)
	two, _ := size(2)
	_, aggs := size(10)
	// a row more is its All, its two comparisons and the literal, which is no read: the count and the list add nothing; the list names no
	// record, so only the count is one of the 16
	if aggs != 1 || two-one1 != 4 {
		t.Errorf("%d aggregates, want 1; a second row adds %d nodes, want 4", aggs, two-one1)
	}
	tx := &countingTx{}
	for i, id := range []string{"x", "y"} {
		if _, err := Matches(tx, fs, Record{"id": id}); err != nil {
			t.Fatal(err)
		}
		if tx.aggs != i+1 || tx.lists != i+1 {
			t.Errorf("record %d: %d aggregates and %d lists asked, want %d of each", i, tx.aggs, tx.lists, i+1)
		}
	}
}

// A string that is not UTF-8 is written as U+FFFD, so two values would share an encoding: neither is shared.
func TestAnExpressionWithNoFaithfulEncodingIsNotShared(t *testing.T) {
	lit := func(s string) *Expr { return &Expr{Op: ExprLit, Type: String, Value: s} }
	if lit("a\xff").Canon() != "" || lit("a\xfe").Canon() != "" {
		t.Error("an invalid string has a Canon")
	}
	if a, b := lit("a").Canon(), lit("b").Canon(); a == "" || a == b {
		t.Errorf("%q and %q", a, b)
	}
}
