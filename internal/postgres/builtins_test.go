// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The built-in functions of Z0laws.Builtins (story 18.53): each row is one term, judged by the Go check (model.Call, through the get and
// the plain judge) and by its SQL twin (the list, and the deny side of an Unless), which must give the same three values on one record.
// The assumptions of the law's header about PostgreSQL are the controls here; its Go test list is the rows.

package postgres_test

import (
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func nullLit() *model.Expr { return &model.Expr{Op: model.ExprLit} }
func dec(s string) *model.Expr {
	return &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: s}
}
func txt(s string) *model.Expr { return &model.Expr{Op: model.ExprLit, Type: model.String, Value: s} }
func fld(name string, ty model.Type) *model.Expr {
	return &model.Expr{Op: model.ExprOuter, Field: name, Type: ty}
}
func builtin(fn model.Fn, out model.Type, args ...*model.Expr) *model.Expr {
	return &model.Expr{Op: model.ExprFn, Fn: fn, Type: out, Args: args}
}

func round(x *model.Expr, places string) *model.Expr {
	return builtin(model.FnRound, model.Decimal, x, dec(places))
}

func split(x, d, n *model.Expr) *model.Expr { return builtin(model.FnSplitPart, model.String, x, d, n) }

// fnRow is a term, the value both judges must give (want nil is NULL), or that it cannot be computed.
type fnRow struct {
	name   string
	e      *model.Expr
	want   any // a string, or nil for NULL
	cannot bool
	rec    model.Record // the record judged, for a term that reads a field
}

func val(name string, e *model.Expr, want string) fnRow { return fnRow{name: name, e: e, want: want} }
func null(name string, e *model.Expr) fnRow             { return fnRow{name: name, e: e} }
func cannot(name string, e *model.Expr) fnRow           { return fnRow{name: name, e: e, cannot: true} }

func builtinRows() []fnRow {
	d, s := model.Decimal, model.String
	text := func(x string) model.Record { return model.Record{"v_string": x} }
	rows := []fnRow{
		// 1. round is half-even; the S of 12 places works
		val("round/2.345@2", round(dec("2.345"), "2"), "2.34"),
		val("round/2.355@2", round(dec("2.355"), "2"), "2.36"),
		val("round/-2.5@0", round(dec("-2.5"), "0"), "-2"),
		val("round/-1.5@0", round(dec("-1.5"), "0"), "-2"),
		val("round/0.5@0", round(dec("0.5"), "0"), "0"),
		val("round/1.5@0", round(dec("1.5"), "0"), "2"),
		val("round/2.5@0", round(dec("2.5"), "0"), "2"),
		val("round/-0.25@1", round(dec("-0.25"), "1"), "-0.2"),
		val("round/-0.26@1", round(dec("-0.26"), "1"), "-0.3"),
		val("round/-2.345@2", round(dec("-2.345"), "2"), "-2.34"),
		val("round/0", round(dec("0"), "2"), "0"),
		val("round/12 places", round(dec("0.1234567890125"), "12"), "0.123456789012"),
		null("round/NULL", round(nullLit(), "2")),
		{name: "round/field", e: round(fld("v_decimal", d), "0"), want: "-2", rec: model.Record{"v_decimal": "-2.50"}},
		null("round/field NULL", round(fld("v_decimal", d), "0")),
		// 2. trim strips U+0020 only
		{name: "trim/tab", e: builtin(model.FnTrim, s, fld("v_string", s)), want: "\tA", rec: text("\tA")},
		{name: "trim/spaces", e: builtin(model.FnTrim, s, fld("v_string", s)), want: "a", rec: text("  a  ")},
		{name: "trim/empty", e: builtin(model.FnTrim, s, fld("v_string", s)), want: "", rec: text("")},
		val("trim/lit", builtin(model.FnTrim, s, txt("  x ")), " x"),
		null("trim/NULL", builtin(model.FnTrim, s, nullLit())),
		// 3. length counts code points
		val("length/ễ", builtin(model.FnLength, d, txt("ễ")), "1"),
		val("length/Straße", builtin(model.FnLength, d, txt("Straße")), "6"),
		val("length/emoji", builtin(model.FnLength, d, txt("😀")), "1"),
		val("length/empty", builtin(model.FnLength, d, txt("")), "0"),
		null("length/NULL", builtin(model.FnLength, d, nullLit())),
		val("abs/-3", builtin(model.FnAbs, d, dec("-3")), "3"),
		{name: "abs/field", e: builtin(model.FnAbs, d, fld("v_decimal", d)), want: "1.25", rec: model.Record{"v_decimal": "-1.25"}},
		null("abs/NULL", builtin(model.FnAbs, d, nullLit())),
		// 4. concat, min and max: a NULL in gives NULL
		val("concat", builtin(model.FnConcat, s, txt("a"), txt("b")), "ab"),
		val("concat/empty", builtin(model.FnConcat, s, txt(""), txt("")), ""),
		null("concat/NULL right", builtin(model.FnConcat, s, txt("a"), nullLit())),
		null("concat/NULL left", builtin(model.FnConcat, s, nullLit(), txt("a"))),
		null("concat/NULL field", builtin(model.FnConcat, s, fld("v_string", s), txt("a"))),
		val("min", builtin(model.FnMin, d, dec("1"), dec("2")), "1"),
		val("max", builtin(model.FnMax, d, dec("1"), dec("2")), "2"),
		val("min/negative", builtin(model.FnMin, d, dec("-1.5"), dec("-2")), "-2"),
		{name: "max/field", e: builtin(model.FnMax, d, fld("v_decimal", d), dec("3")), want: "3", rec: model.Record{"v_decimal": "2.50"}},
		{name: "min/field", e: builtin(model.FnMin, d, fld("v_decimal", d), dec("3")), want: "2.5", rec: model.Record{"v_decimal": "2.50"}},
		null("min/NULL", builtin(model.FnMin, d, nullLit(), dec("1"))),
		null("max/NULL", builtin(model.FnMax, d, dec("1"), nullLit())),
		null("max/NULL field", builtin(model.FnMax, d, fld("v_decimal", d), dec("1"))),
		// 5. split_part: where Go cannot compute, PostgreSQL does not raise
		val("split/2", split(txt("a,b,c"), txt(","), dec("2")), "b"),
		val("split/past the end", split(txt("a,b"), txt(","), dec("3")), ""),
		val("split/overlap", split(txt("aaa"), txt("aa"), dec("2")), "a"),
		val("split/two code points", split(txt("a--b--c"), txt("--"), dec("3")), "c"),
		val("split/non-ASCII", split(txt("é→ü→x"), txt("→"), dec("2")), "ü"),
		val("split/empty x", split(txt(""), txt(","), dec("1")), ""),
		val("split/empty x past", split(txt(""), txt(","), dec("2")), ""),
		val("split/trailing 2", split(txt("a,"), txt(","), dec("2")), ""),
		val("split/trailing 3", split(txt("a,"), txt(","), dec("3")), ""),
		val("split/1.0", split(txt("a,b"), txt(","), dec("1.0")), "a"),
		val("split/max n", split(txt("a,b"), txt(","), dec("2147483647")), ""),
		cannot("split/n=0", split(txt("a,b"), txt(","), dec("0"))),
		cannot("split/n=-1", split(txt("a,b"), txt(","), dec("-1"))),
		cannot("split/n=1.5", split(txt("a,b"), txt(","), dec("1.5"))),
		cannot("split/n=2^31", split(txt("a,b"), txt(","), dec("2147483648"))),
		cannot("split/d empty", split(txt("a,b"), txt(""), dec("1"))),
		null("split/NULL x", split(nullLit(), txt(","), dec("1"))),
		null("split/NULL d", split(txt("a"), nullLit(), dec("1"))),
		null("split/NULL n", split(txt("a"), txt(","), nullLit())),
		cannot("split/NULL x, d empty", split(nullLit(), txt(""), dec("1"))),
		cannot("split/NULL x, n=0", split(nullLit(), txt(","), dec("0"))),
		cannot("split/NULL n, d empty", split(txt("a"), txt(""), nullLit())),
		// a delimiter no literal gives (the twin's NULLIF of the delimiter, not of n): a field, whose value differs from n's; an empty one
		{name: "split/d a field", e: split(txt("a;b"), fld("v_string", s), fld("v_int", model.Int)), want: "b", rec: model.Record{"v_string": ";", "v_int": json.Number("2")}},
		{name: "split/d an empty field", e: split(txt("a;b"), fld("v_string", s), dec("1")), cannot: true, rec: text("")},
		// 6. each domain is ANDed into ok, through the terms around it
		cannot("ok/concat of a failure", builtin(model.FnConcat, s, split(txt("a"), txt(","), dec("0")), txt("x"))),
		cannot("ok/round of a failure", round(builtin(model.FnLength, d, split(txt("a"), txt(""), dec("1"))), "0")),
		cannot("ok/min of a failure", builtin(model.FnMin, d, dec("1"), builtin(model.FnAbs, d, &model.Expr{Op: model.ExprFail}))),
		val("ok/nested", builtin(model.FnLength, d, builtin(model.FnConcat, s, split(txt("a,bc"), txt(","), dec("2")), txt("é"))), "3"),
		// 8. a text PostgreSQL cannot hold cannot be computed; it is the judge's answer, never an error
		cannot("text/U+0000", builtin(model.FnConcat, s, txt("a\x00b"), txt("c"))),
		cannot("text/U+0000 trim", builtin(model.FnTrim, s, txt("a\x00"))),
		cannot("text/invalid UTF-8", builtin(model.FnLength, d, txt("\xff"))),
		cannot("text/U+0000 in a delimiter", split(txt("a"), txt("\x00"), dec("1"))),
	}
	return rows
}

func TestBuiltinsAgreeOnGoAndPostgreSQL(t *testing.T) {
	t.Parallel()
	s := newStore(t, Resources())
	for i, row := range builtinRows() {
		t.Run(row.name, func(t *testing.T) {
			typ := row.e.Type
			against := &model.Expr{Op: model.ExprLit, Type: typ, Value: row.want}
			if row.want == nil { // a NULL or a failure is compared with the zero of its type
				against.Value = map[model.Type]any{model.String: "", model.Decimal: "0"}[typ]
			}
			probe := func(cmp model.Cmp) model.Where {
				w := model.Where{Cmp: cmp, Type: typ, Left: row.e}
				if cmp != model.IsNull && cmp != model.NotNull {
					w.Value = against
				}
				return w
			}
			unknown, yes, no := model.TriUnknown, model.TriTrue, model.TriFalse
			wants := [4]model.Tri{yes, no, no, yes} // eq, ne, is_null, not_null
			switch {
			case row.cannot:
				wants = [4]model.Tri{unknown, unknown, unknown, unknown}
			case row.want == nil:
				wants = [4]model.Tri{unknown, unknown, yes, no}
			}
			rec := insert(t, s, "specimen", i+1, copyRec(row.rec))
			for k, f := range []model.Where{probe(model.Eq), probe(model.Ne), probe(model.IsNull), probe(model.NotNull)} {
				what := row.name + " " + string(f.Cmp)
				got := threeValues(t, s, []model.Record{rec}, f, what)[rec["id"].(string)]
				if got != wants[k] {
					t.Errorf("%s: %v, want %v", what, got, wants[k])
				}
			}
			if err := update(s, "specimen", deleted(rec)); err != nil { // the lists read at most a hundred live records
				t.Fatal(err)
			}
		})
	}
}

// Controls: what the twins are written against, as PostgreSQL 18 gives it (the header of Z0laws.Builtins, "Assumed of PostgreSQL 18").
func TestPostgreSQLIsWhatTheTwinsAssume(t *testing.T) {
	t.Parallel()
	db := newDB(t, Resources())
	for query, want := range map[string]string{
		"SELECT round(2.345::numeric, 2)::text":        "2.35", // pg_round_breaks: a tie goes away from zero
		"SELECT round(-2.5::numeric, 0)::text":         "-3",
		"SELECT mod(-1, 2)::text":                      "-1", // mod_one_breaks: the dividend's sign
		"SELECT LEAST(1, NULL)::text":                  "1",  // least_breaks: LEAST skips a NULL
		"SELECT concat('a', NULL)":                     "a",  // concat_fn_breaks
		"SELECT btrim(E'\\tA ', ' ')":                  "\tA",
		"SELECT length(convert_to('ễ', 'UTF8'))::text": "3", // byte_length_breaks
		"SELECT char_length('ễ')::text":                "1",
		"SELECT split_part('aaa', 'aa', 2)":            "a",
		"SELECT current_setting('server_encoding')":    "UTF8",
		"SELECT (1e-0 * 1e0)::text":                    "1", // the literals of S = 0
	} {
		var got string
		if err := db.QueryRow(t.Context(), query).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", query, got, err, want)
		}
	}
	// split_part raises on field 0 and reads from the end for a negative one: the twin's CASE is what keeps Go's answer
	var got string
	if err := db.QueryRow(t.Context(), "SELECT split_part('a,b', ',', 0)").Scan(&got); err == nil {
		t.Errorf("split_part field 0 did not raise: %q", got)
	}
	if err := db.QueryRow(t.Context(), "SELECT split_part('a,b', ',', -1)").Scan(&got); err != nil || got != "b" {
		t.Errorf("split_part field -1: %q, %v", got, err)
	}
}

// builtinScope is the scope of `term not_null` over a specimen.
func builtinScope(e *model.Expr) error {
	r := specimen
	r.Peers = map[string]model.Resource{"specimen": specimen}
	_, err := r.Scope([]model.Cond{model.CondExpr("", e, model.NotNull)})
	return err
}

// The save check: the S of a round is a literal whole number from 0 to 12 (review M2), and each argument has its type.
func TestBuiltinsAreCheckedAtSave(t *testing.T) {
	t.Parallel()
	d, s := model.Decimal, model.String
	for name, e := range map[string]*model.Expr{
		"round S=0":                 round(fld("v_decimal", d), "0"),
		"round S=12":                round(fld("v_decimal", d), "12"),
		"trim of a text":            builtin(model.FnTrim, s, fld("v_string", s)),
		"split n an expression":     split(fld("v_string", s), txt(","), fld("v_int", model.Int)),
		"concat of a NULL":          builtin(model.FnConcat, s, nullLit(), fld("v_string", s)),
		"min of an int and decimal": builtin(model.FnMin, d, fld("v_int", model.Int), fld("v_decimal", d)),
	} {
		if err := builtinScope(e); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, e := range map[string]*model.Expr{
		"round S=13":           round(fld("v_decimal", d), "13"),
		"round S=-1":           round(fld("v_decimal", d), "-1"),
		"round S=1.5":          round(fld("v_decimal", d), "1.5"),
		"round S=200000":       round(fld("v_decimal", d), "200000"),
		"round S a field":      builtin(model.FnRound, d, fld("v_decimal", d), fld("v_int", model.Int)),
		"round S NULL":         builtin(model.FnRound, d, fld("v_decimal", d), nullLit()),
		"round of a text":      round(fld("v_string", s), "2"),
		"trim of a number":     builtin(model.FnTrim, s, fld("v_decimal", d)),
		"concat of a number":   builtin(model.FnConcat, s, txt("a"), dec("1")),
		"split n a text":       split(txt("a"), txt(","), txt("1")),
		"min of a text":        builtin(model.FnMin, d, txt("a"), dec("1")),
		"abs with two":         builtin(model.FnAbs, d, dec("1"), dec("2")),
		"a function not known": builtin("upper", s, txt("a")),
	} {
		if err := builtinScope(e); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
}
