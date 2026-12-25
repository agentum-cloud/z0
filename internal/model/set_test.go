// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func set(xs ...string) []any {
	out := []any{}
	for _, x := range xs {
		out = append(out, x)
	}
	return out
}

// TestSetCmpIsKleene is the Go meaning of the five set comparisons (Lean Intersects, SetTheory pred_twin, subset_iff, eq_iff, eq_empty_iff,
// null_fires): order and repeats never count, the empty set is a set, and a NULL set or a NULL member on either side is unknown.
func TestSetCmpIsKleene(t *testing.T) {
	t.Parallel()
	T, F, U := model.TriTrue, model.TriFalse, model.TriUnknown
	null := []any(nil)
	withNull := []any{"a", nil}
	for _, c := range []struct {
		op   model.Cmp
		a, b []any
		want model.Tri
	}{
		{model.Intersects, set("a", "b"), set("b", "c"), T},
		{model.Intersects, set("a"), set("b"), F},
		{model.Intersects, set(), set(), F}, // the empty set meets nothing, not even itself
		{model.Intersects, null, set("a"), U},
		{model.Intersects, set("a"), null, U},
		{model.Intersects, withNull, set("a"), U}, // a NULL member poisons the set, even when "a" is shared
		{model.Subset, set("a"), set("a", "b"), T},
		{model.Subset, set("a", "c"), set("a", "b"), F},
		{model.Subset, set(), set("a"), T},
		{model.Subset, set("a"), null, U},
		{model.Superset, set("a", "b"), set("b"), T},
		{model.Superset, set("a"), set("a", "b"), F},
		{model.Superset, null, set(), U},
		{model.SetEq, set("a", "b"), set("b", "a", "a"), T}, // order and repeats do not count
		{model.SetEq, set("a"), set("a", "b"), F},
		{model.SetEq, set(), set(), T},
		{model.SetEq, set(), null, U},
		{model.SetNe, set("a", "b"), set("b", "a"), F},
		{model.SetNe, set("a"), set("b"), T},
		{model.SetNe, null, set("a"), U}, // not of NULL is NULL, as Not is
	} {
		if got := model.SetCmp(c.op, c.a, c.b); got != c.want {
			t.Errorf("%v %s %v: %v, want %v", c.a, c.op, c.b, got, c.want)
		}
	}
}

// TestSetValues is union, intersection, difference, size and a chain read: each member once, a NULL operand or member NULL.
func TestSetValues(t *testing.T) {
	t.Parallel()
	a, b := set("a", "b", "b"), set("b", "c")
	for name, c := range map[string]struct{ got, want []any }{
		"union":              {model.SetUnion(a, b), set("a", "b", "c")},
		"intersection":       {model.SetMeet(a, b), set("b")},
		"difference":         {model.SetDiff(a, b), set("a")},
		"union with NULL":    {model.SetUnion(a, nil), nil},
		"meet with a NULL":   {model.SetMeet([]any{"a", nil}, a), nil},
		"empty difference":   {model.SetDiff(set("a"), set("a")), set()},
		"chain":              {model.ChainSet("x\x1ey"), set("x", "y")},
		"chain with a gap":   {model.ChainSet("x\x1e\x1ey"), set("x", "y")}, // an empty id is never an id
		"the empty chain":    {model.ChainSet(""), set()},
		"a NULL chain":       {model.ChainSet(nil), nil},
		"a chain of a count": {model.ChainSet(3), nil},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: %#v, want %#v", name, c.got, c.want)
		}
	}
	if n, ok := model.SetSize(set("a", "a", "b")); !ok || n != "2" { // distinct members (Lean size_dups_breaks)
		t.Errorf("size of {a, a, b}: %q, %v, want 2", n, ok)
	}
	if _, ok := model.SetSize(nil); ok {
		t.Error("the size of NULL is NULL")
	}
}

// TestEvalOfASetWhere is the Go meaning of a Where with a set on each side: the chain of a field against a set of ids that may hold a set
// (flattened), and the same under a Not (the three values stay three).
func TestEvalOfASetWhere(t *testing.T) {
	t.Parallel()
	lit := func(v any) *model.Expr { return &model.Expr{Op: model.ExprLit, Type: model.String, Value: v} }
	outer := &model.Expr{Op: model.ExprOuter, Type: model.String, Field: "via"}
	chain := &model.Expr{Op: model.ExprChain, Type: model.String, Args: []*model.Expr{outer}}
	ids := &model.Expr{Op: model.ExprSet, Type: model.String, Args: []*model.Expr{lit("ann"), lit(set("bot", "svc"))}} // a set among the texts
	w := model.Where{Cmp: model.Intersects, Left: chain, Value: ids}
	for name, c := range map[string]struct {
		via  any
		want model.Tri
	}{
		"a chain with a member of the set": {"x\x1ebot", model.TriTrue},
		"a chain with none":                {"x\x1ey", model.TriFalse},
		"the empty chain":                  {"", model.TriFalse},
		"a NULL chain":                     {nil, model.TriUnknown},
	} {
		got, err := model.Eval(nil, w, model.Record{"via": c.via})
		if err != nil || got != c.want {
			t.Errorf("%s: %v, %v; want %v", name, got, err, c.want)
		}
		not, err := model.Eval(nil, model.Where{Cmp: model.Not, Sub: []model.Where{w}}, model.Record{"via": c.via})
		if err != nil || not != model.TriTrue-c.want {
			t.Errorf("not of %s: %v, %v; want %v", name, not, err, model.TriTrue-c.want)
		}
	}
	nullMember := model.Where{Cmp: model.Intersects, Left: chain, Value: &model.Expr{Op: model.ExprSet, Type: model.String, Args: []*model.Expr{lit("bot"), lit(nil)}}}
	if got, _ := model.Eval(nil, nullMember, model.Record{"via": "bot"}); got != model.TriUnknown {
		t.Errorf("a set with a NULL member shares nothing for sure: %v, want unknown", got)
	}
}

// A chain field is read as a set split by ViaSep, so no client may write one into a String or a Text: the separator is a control character,
// refused by the type, and only core or a HookSet stores it (Q1 of 18.20). A read of a text with a separator cannot be widened by a client.
func TestAClientCannotPlantTheChainSeparator(t *testing.T) {
	t.Parallel()
	for _, typ := range []model.Type{model.String, model.Text} {
		check := model.Types[typ].Check
		if !check("a") || check("a"+model.ViaSep+"b") || check(model.ViaSep) {
			t.Errorf("%s: a plain text passes %v, a text with the chain separator passes %v", model.Types[typ].Name, check("a"), check("a"+model.ViaSep+"b"))
		}
	}
	if got := model.ChainSet("a" + model.ViaSep + model.ViaSep + "b"); !reflect.DeepEqual(got, set("a", "b")) {
		t.Errorf("a chain is its ids, an empty one never: %v", got)
	}
}
