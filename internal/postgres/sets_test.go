// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The sets of Z0laws.Intersects and SetTheory: each row is one comparison or value, judged by the Go check (model.SetCmp and setValue,
// through the get) and by its SQL twin (the list, and the deny side of an Unless), which must give the same three values on one record.

package postgres_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

func setx(args ...*model.Expr) *model.Expr {
	return &model.Expr{Op: model.ExprSet, Type: model.String, Args: args}
}
func chainx(e *model.Expr) *model.Expr {
	return &model.Expr{Op: model.ExprChain, Type: model.String, Args: []*model.Expr{e}}
}
func unionx(a, b *model.Expr) *model.Expr {
	return &model.Expr{Op: model.ExprUnion, Type: model.String, Args: []*model.Expr{a, b}}
}
func meetx(a, b *model.Expr) *model.Expr {
	return &model.Expr{Op: model.ExprMeet, Type: model.String, Args: []*model.Expr{a, b}}
}
func diffx(a, b *model.Expr) *model.Expr {
	return &model.Expr{Op: model.ExprDiff, Type: model.String, Args: []*model.Expr{a, b}}
}
func sizex(a *model.Expr) *model.Expr {
	return &model.Expr{Op: model.ExprSize, Type: model.Decimal, Args: []*model.Expr{a}}
}

// nullSet is a set with a NULL member: a NULL (Lean same_sv).
func nullSet() *model.Expr { return setx(txt("a"), nullLit()) }

// failed cannot be computed: a NULL set too.
func failedSet() *model.Expr { return &model.Expr{Op: model.ExprFail} }

type setRow struct {
	name string
	w    model.Where
	want model.Tri
	rec  model.Record
}

func cmpRow(name string, l *model.Expr, c model.Cmp, r *model.Expr, want model.Tri) setRow {
	return setRow{name: name, w: model.Where{Left: l, Type: model.String, Cmp: c, Value: r}, want: want}
}

func runSetRows(t *testing.T, rows []setRow) {
	t.Helper()
	s := newStore(t, Resources())
	for i, row := range rows {
		rec := insert(t, s, "specimen", i+1, copyRec(row.rec))
		if got := threeValues(t, s, []model.Record{rec}, row.w, row.name)[rec["id"].(string)]; got != row.want {
			t.Errorf("%s: %v, want %v", row.name, got, row.want)
		}
		if err := update(s, "specimen", deleted(rec)); err != nil { // the lists read at most a hundred live records
			t.Fatal(err)
		}
	}
}

// intersects, subset, superset, eq and ne (Lean pred_twin, subset_iff, eq_iff, eq_empty_iff, array_eq_breaks, inter_null_iff, null_fires):
// order and repeats never count, the empty set is within every set, and a NULL on either side is NULL, never FALSE.
func TestSetPredicatesTwin(t *testing.T) {
	t.Parallel()
	T, F, N := model.TriTrue, model.TriFalse, model.TriUnknown
	ab, ba, c, empty := setx(txt("a"), txt("b")), setx(txt("b"), txt("a"), txt("a")), setx(txt("c")), setx()
	rows := []setRow{
		cmpRow("intersects/share", ab, model.Intersects, setx(txt("b"), txt("c")), T),
		cmpRow("intersects/disjoint", ab, model.Intersects, c, F),
		cmpRow("intersects/empty", empty, model.Intersects, empty, F), // the empty set does not meet itself
		cmpRow("intersects/NULL right", ab, model.Intersects, nullSet(), N),
		cmpRow("intersects/NULL left", nullSet(), model.Intersects, ab, N),
		cmpRow("intersects/failed", failedSet(), model.Intersects, ab, N),
		cmpRow("intersects/NULL member only", setx(nullLit()), model.Intersects, ab, N),
		cmpRow("subset/within", setx(txt("a")), model.Subset, ab, T),
		cmpRow("subset/outside", setx(txt("a"), txt("c")), model.Subset, ab, F),
		cmpRow("subset/empty", empty, model.Subset, c, T),
		cmpRow("subset/NULL", ab, model.Subset, nullSet(), N),
		cmpRow("superset/covers", ab, model.Superset, setx(txt("a")), T),
		cmpRow("superset/misses", setx(txt("a")), model.Superset, ab, F),
		cmpRow("superset/empty", ab, model.Superset, empty, T),
		cmpRow("superset/NULL", nullSet(), model.Superset, ab, N),
		cmpRow("set_eq/order and repeats", ab, model.SetEq, ba, T), // an array = would say FALSE
		cmpRow("set_eq/smaller", setx(txt("a")), model.SetEq, ab, F),
		cmpRow("set_eq/empty", empty, model.SetEq, empty, T),
		cmpRow("set_eq/empty known only", nullSet(), model.SetEq, empty, N),
		cmpRow("set_eq/not empty", ab, model.SetEq, empty, F),
		cmpRow("set_ne/differ", setx(txt("a")), model.SetNe, ab, T),
		cmpRow("set_ne/same", ab, model.SetNe, ba, F),
		cmpRow("set_ne/NULL", ab, model.SetNe, nullSet(), N),
	}
	runSetRows(t, rows)
}

// union, intersection, difference and size (Lean mem_union, mem_meet, mem_diff, value_null_iff, size_twin, size_dups_breaks): a NULL
// operand makes the value NULL, and size counts distinct members.
func TestSetValuesTwin(t *testing.T) {
	t.Parallel()
	T, F, N := model.TriTrue, model.TriFalse, model.TriUnknown
	a, b, ab := setx(txt("a")), setx(txt("b")), setx(txt("a"), txt("b"))
	size := func(name string, e *model.Expr, n string, want model.Tri) setRow {
		return setRow{name: name, w: model.Where{Left: e, Type: model.Decimal, Cmp: model.Eq, Value: dec(n)}, want: want}
	}
	rows := []setRow{
		cmpRow("union", unionx(a, b), model.SetEq, ab, T),
		cmpRow("union/repeats", unionx(ab, ab), model.SetEq, ab, T),
		cmpRow("union/smaller", unionx(a, a), model.SetEq, ab, F),
		cmpRow("union/NULL right", unionx(a, nullSet()), model.Intersects, a, N), // never {a}: a bare || keeps the other operand
		cmpRow("union/NULL left", unionx(nullSet(), a), model.Intersects, a, N),
		cmpRow("union/failed", unionx(a, failedSet()), model.Intersects, a, N),
		cmpRow("intersection", meetx(ab, setx(txt("b"), txt("c"))), model.SetEq, b, T),
		cmpRow("intersection/disjoint", meetx(a, b), model.SetEq, setx(), T),
		cmpRow("intersection/NULL", meetx(ab, nullSet()), model.SetEq, setx(), N),
		cmpRow("difference", diffx(ab, b), model.SetEq, a, T),
		cmpRow("difference/all", diffx(ab, ab), model.SetEq, setx(), T),
		cmpRow("difference/of nothing", diffx(a, setx()), model.SetEq, a, T),
		cmpRow("difference/NULL right", diffx(ab, nullSet()), model.SetEq, ab, N), // never ab: a bare EXCEPT of NULL is empty
		cmpRow("difference/NULL left", diffx(nullSet(), ab), model.SetEq, setx(), N),
		cmpRow("nested", unionx(diffx(ab, a), meetx(ab, setx(txt("a"), txt("z")))), model.SetEq, ab, T),
		size("size/distinct", sizex(setx(txt("a"), txt("a"), txt("b"))), "2", T),
		size("size/empty", sizex(setx()), "0", T),
		size("size/of a union", sizex(unionx(a, a)), "1", T),
		size("size/not two", sizex(setx(txt("a"), txt("a"))), "2", F),
		{name: "size/NULL", w: model.Where{Left: sizex(nullSet()), Type: model.Decimal, Cmp: model.Gte, Value: dec("0")}, want: N}, // not the 0 of a cardinality
		{name: "size/failed", w: model.Where{Left: sizex(failedSet()), Type: model.Decimal, Cmp: model.Gte, Value: dec("0")}, want: N},
		{name: "size/is_null", w: model.Where{Left: sizex(nullSet()), Type: model.Decimal, Cmp: model.IsNull}, want: T},
	}
	runSetRows(t, rows)
}

// A text of a record read as the ids of a chain (Q1; Lean chain field): NULL is NULL, ” the empty set, an empty id is never a member, and
// the SQL splits as model.ChainSet does.
func TestChainFieldIsSplit(t *testing.T) {
	t.Parallel()
	T, F, N := model.TriTrue, model.TriFalse, model.TriUnknown
	if model.ViaSep != "\x1e" {
		t.Fatalf("the SQL splits at U+001E, ViaSep is %q", model.ViaSep)
	}
	col := chainx(fld("v_string", model.String))
	rec := func(s string) model.Record { return model.Record{"v_string": s} }
	var rows []setRow
	for _, s := range []string{"", "a", "a\x1eb", "a\x1e\x1eb", "\x1ea\x1e", "a\x1ea"} {
		members := model.ChainSet(s)
		lit := make([]*model.Expr, len(members))
		for i, m := range members {
			lit[i] = txt(m.(string))
		}
		r := cmpRow("chain "+strings.ReplaceAll(s, "\x1e", "|"), col, model.SetEq, setx(lit...), T)
		r.rec = rec(s)
		rows = append(rows, r)
	}
	rows = append(rows, []setRow{
		{name: "chain/a|b meets b", w: model.Where{Left: col, Type: model.String, Cmp: model.Intersects, Value: setx(txt("b"))}, want: T, rec: rec("a\x1eb")},
		{name: "chain/a|b misses ab", w: model.Where{Left: col, Type: model.String, Cmp: model.Intersects, Value: setx(txt("ab"))}, want: F, rec: rec("a\x1eb")},
		{name: "chain/the middle id", w: model.Where{Left: col, Type: model.String, Cmp: model.Intersects, Value: setx(txt("m"))}, want: T, rec: rec("a\x1em\x1eb")},
		{name: "chain/empty is not an id", w: model.Where{Left: col, Type: model.String, Cmp: model.Intersects, Value: setx(txt(""))}, want: F, rec: rec("a\x1e\x1eb")},
		{name: "chain/empty text meets nothing", w: model.Where{Left: col, Type: model.String, Cmp: model.Intersects, Value: setx(txt(""), txt("a"))}, want: F, rec: rec("")},
		{name: "chain/NULL", w: model.Where{Left: col, Type: model.String, Cmp: model.Intersects, Value: setx(txt("a"))}, want: N},
		{name: "chain/NULL is not empty", w: model.Where{Left: col, Type: model.String, Cmp: model.SetEq, Value: setx()}, want: N},
		{name: "chain/of a NULL literal", w: model.Where{Left: chainx(nullLit()), Type: model.String, Cmp: model.SetEq, Value: setx()}, want: N},
	}...)
	runSetRows(t, rows)
}

// Controls: PostgreSQL 18 is what the twins assume (the headers of Intersects and SetTheory, "Assumed of PostgreSQL 18").
func TestPostgreSQLSetFacts(t *testing.T) {
	t.Parallel()
	db := newDB(t, Resources())
	for query, want := range map[string]string{
		"SELECT coalesce((ARRAY['a'] && NULL::text[])::text, 'null')":                                              "null",  // strict: NULL, not FALSE
		"SELECT coalesce((ARRAY['a', NULL] && ARRAY['a'])::text, 'null')":                                          "true",  // a member that is NULL is no reason to say NULL: the twin never sends one
		"SELECT coalesce((ARRAY[NULL]::text[] && ARRAY[NULL]::text[])::text, 'null')":                              "false", // a NULL element overlaps nothing
		"SELECT (ARRAY['a'] || NULL::text[])::text":                                                                "{a}",   // a bare || keeps the other operand
		"SELECT array_position(ARRAY['a', NULL], NULL)::text":                                                      "2",
		"SELECT coalesce((ARRAY['a'] <@ NULL::text[])::text, 'null')":                                              "null",
		"SELECT coalesce((NULL::text[] @> ARRAY['a'])::text, 'null')":                                              "null",
		"SELECT (ARRAY['a','b'] = ARRAY['b','a','a'])::text":                                                       "false", // the = of arrays counts order and repeats
		"SELECT (ARRAY['a','b'] <@ ARRAY['b','a','a'] AND ARRAY['a','b'] @> ARRAY['b','a','a'])::text":             "true",
		"SELECT count(*)::text FROM (SELECT unnest(ARRAY['a','a']) INTERSECT SELECT unnest(ARRAY['a','a','b'])) x": "1", // INTERSECT dedupes
		"SELECT count(*)::text FROM (SELECT unnest(ARRAY['a','a','b']) EXCEPT SELECT unnest(ARRAY['b'])) x":        "1", // EXCEPT dedupes
		"SELECT count(*)::text FROM (SELECT unnest(NULL::text[])) x":                                               "0",
		"SELECT coalesce(cardinality(NULL::text[])::text, 'null')":                                                 "null",
		"SELECT cardinality(ARRAY(SELECT DISTINCT unnest(NULL::text[])))::text":                                    "0", // why the twin guards NULL before it counts
		"SELECT cardinality(string_to_array('', E'\\x1e'))::text":                                                  "0",
		"SELECT array_to_string(string_to_array('a' || E'\\x1e\\x1e' || 'b', E'\\x1e'), '|')":                      "a||b", // the empty id is in it: the twin filters it
		"SELECT coalesce(string_to_array(NULL, E'\\x1e')::text, 'null')":                                           "null",
	} {
		var got string
		if err := db.QueryRow(t.Context(), query).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", query, got, err, want)
		}
	}
}

// Nested set values are written once each: the text of a depth of 12 is a small multiple of the one of depth 2, not 2^10 times it (Lean L5,
// unguarded_breaks).
func TestNestedSetValuesGrowLinearly(t *testing.T) {
	t.Parallel()
	s := newStore(t, Resources()).(*postgres.Store)
	nest := func(depth int) *model.Expr {
		e := setx(txt("a"), txt("b"))
		for i := range depth {
			switch i % 3 {
			case 0:
				e = unionx(e, setx(txt("c")))
			case 1:
				e = meetx(e, setx(txt("a"), txt("c")))
			default:
				e = diffx(e, setx(txt("z")))
			}
		}
		return e
	}
	length := func(depth int) (n int) {
		err := s.ViewForTest(ctx, func(tx pgx.Tx) error {
			f := model.Where{Left: nest(depth), Type: model.String, Cmp: model.SetEq, Value: setx(txt("a"))}
			sql, _, err := s.ListSQLForTest(ctx, tx, "specimen", model.Query{Filters: []model.Where{f}, SortField: "created_at", SortType: model.Time, Limit: 1})
			n = len(sql)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if short, long := length(2), length(12); long > 10*short {
		t.Errorf("a depth of 12 is %d bytes of SQL, a depth of 2 is %d: the operands are written more than once", long, short)
	}
}

// The save check of a rule with a set (Resource.exprAtom and expr): a set is compared with a set by a set comparison and by nothing else;
// the members and the operands are text or sets; a size is a number; each node counts against the bound of the tree.
func TestSetsAreCheckedAtSave(t *testing.T) {
	t.Parallel()
	r := specimen
	r.Peers = map[string]model.Resource{"specimen": specimen}
	scope := func(c model.Cond) error { _, err := r.Scope([]model.Cond{c}); return err }
	ab, col := setx(txt("a"), txt("b")), chainx(fld("v_string", model.String))
	for name, c := range map[string]model.Cond{
		"intersects":             model.CondExpr("", ab, model.Intersects, ab),
		"a chain of a column":    model.CondExpr("", col, model.SetEq, ab),
		"a union of a chain":     model.CondExpr("", unionx(col, ab), model.Subset, ab),
		"a size of a union":      model.CondExpr("", sizex(unionx(ab, col)), model.Gte, dec("1")),
		"a size of a column set": model.CondExpr("", dec("2"), model.Lt, sizex(meetx(col, diffx(ab, ab)))),
		"a ref in a set":         model.CondExpr("", setx(fld("v_ref", model.Ref), txt("a")), model.Superset, ab),
		"a set in a set":         model.CondExpr("", setx(ab, txt("c")), model.Superset, ab),
	} {
		if err := scope(c); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]model.Cond{
		"a text against a set":    model.CondExpr("", txt("a"), model.Intersects, ab),
		"a set against a text":    model.CondExpr("", ab, model.Intersects, txt("a")),
		"a set with eq":           model.CondExpr("", ab, model.Eq, ab),
		"a set with in":           model.CondExpr("", txt("a"), model.In, ab),
		"a set is not null":       model.CondExpr("", ab, model.NotNull),
		"a decimal member":        model.CondExpr("", setx(dec("1")), model.Intersects, ab),
		"an int member":           model.CondExpr("", setx(fld("v_int", model.Int)), model.Intersects, ab),
		"a chain of a decimal":    model.CondExpr("", chainx(fld("v_decimal", model.Decimal)), model.Intersects, ab),
		"a union of a text":       model.CondExpr("", unionx(txt("a"), ab), model.Intersects, ab),
		"a size of a text":        model.CondExpr("", sizex(txt("a")), model.Gte, dec("1")),
		"a union of three":        model.CondExpr("", &model.Expr{Op: model.ExprUnion, Type: model.String, Args: []*model.Expr{ab, ab, ab}}, model.Intersects, ab),
		"a size of two":           model.CondExpr("", &model.Expr{Op: model.ExprSize, Type: model.Decimal, Args: []*model.Expr{ab, ab}}, model.Gte, dec("1")),
		"a chain of no text":      model.CondExpr("", &model.Expr{Op: model.ExprChain, Type: model.String}, model.Intersects, ab),
		"a size against a string": model.CondExpr("", sizex(ab), model.Eq, txt("2")),
		"a field not of the type": model.CondExpr("", chainx(fld("nope", model.String)), model.Intersects, ab),
	} {
		if err := scope(c); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
}
