// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// Check the positive and negative lists as well as the Go check in one snapshot.
// Law: Expression.every_intermediate
func TestTheCeilingOfANumberInGoAndInPostgreSQL(t *testing.T) {
	t.Parallel()
	s := newStore(t, Resources())
	rec := insert(t, s, "specimen", 1, model.Record{})
	number := func(s string) *model.Expr { return lit(model.Decimal, s) }
	power := func(n int) string { return "1" + strings.Repeat("0", n) }
	op := func(which model.ExprOp, a, b *model.Expr) *model.Expr {
		return &model.Expr{Op: which, Type: model.Decimal, Args: []*model.Expr{a, b}}
	}
	a, b := number(power(501)), number(power(502))
	over := op(model.ExprMul, a, b)
	shrink := op(model.ExprDiv, over, a)
	minus := number("-" + power(501))
	nilNum := lit(model.Decimal, nil)
	for _, tc := range []struct {
		name        string
		cmp         model.Cmp
		left, right *model.Expr
		want        model.Tri
	}{
		{"at ceiling", model.NotNull, op(model.ExprMul, a, a), nil, model.TriTrue},
		{"scale does not count", model.NotNull, op(model.ExprMul, a, number(power(501)+".00")), nil, model.TriTrue},
		{"one digit over", model.NotNull, over, nil, model.TriUnknown},
		{"sign counts", model.NotNull, op(model.ExprMul, minus, a), nil, model.TriUnknown},
		{"shrinking does not repair", model.Eq, shrink, b, model.TriUnknown},
		{"bad right side", model.Eq, b, shrink, model.TriUnknown},
		{"failed is not null", model.IsNull, op(model.ExprMul, over, nilNum), nil, model.TriUnknown},
		{"null divisor", model.IsNull, op(model.ExprDiv, b, nilNum), nil, model.TriTrue},
		{"null over zero", model.IsNull, op(model.ExprDiv, nilNum, number("0")), nil, model.TriUnknown},
		{"exact add", model.Eq, op(model.ExprAdd, number("0.1"), number("0.2")), number("0.3"), model.TriTrue},
		{"truncation before multiply", model.Eq, op(model.ExprMul, op(model.ExprDiv, number("1"), number("3")), number("3")), number("0.999999999999"), model.TriTrue},
		{"negative division", model.Eq, op(model.ExprDiv, number("-1"), number("3")), number("-0.333333333333"), model.TriTrue},
	} {
		w := model.Where{Cmp: tc.cmp, Type: model.Decimal, Left: tc.left}
		if tc.right != nil {
			w.Value = tc.right
		}
		got := threeValues(t, s, []model.Record{rec}, w, tc.name)[rec["id"].(string)]
		if got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestExpressionBounds(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	db := newDB(t, Resources())
	res := model.Resource{Name: "price", Plural: "prices", Fields: []model.Field{{Name: "x", Type: model.Decimal, Precision: 503}, {Name: "y", Type: model.Decimal, Precision: 503}}}
	x, y := outer("x", model.Decimal), outer("y", model.Decimal)
	product := &model.Expr{Op: model.ExprMul, Type: model.Decimal, Args: []*model.Expr{x, y}}
	reduced := &model.Expr{Op: model.ExprDiv, Type: model.Decimal, Args: []*model.Expr{product, x}}
	column, err := postgres.ColumnSQL(res, reduced)
	if err != nil {
		t.Fatal(err)
	}
	check, err := postgres.CheckSQL(res, []model.Where{{Cmp: model.Eq, Type: model.Decimal, Left: y, Value: reduced}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err = db.Exec(ctx, `CREATE TABLE prices (x numeric(503), y numeric(503), z numeric GENERATED ALWAYS AS (`+column+`) STORED, CHECK (`+check+`))`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		x, y    string
		unknown bool
	}{{"1e501", "1e502", true}, {"-1e501", "1e501", true}, {"1e501", "1e501", false}} {
		var n, c bool
		if err = db.QueryRow(ctx, "INSERT INTO prices (x,y) VALUES ($1::text::numeric,$2::text::numeric) RETURNING z IS NULL, ("+check+") IS NULL", tc.x, tc.y).Scan(&n, &c); err != nil {
			t.Fatal(err)
		}
		if n != tc.unknown || c != tc.unknown {
			t.Errorf("%+v: column null %t check unknown %t", tc, n, c)
		}
	}
}

// A large mean can exceed the limit even though every value fits its column.
// The direct Aggregate, the list and the judge in Go must all see failure.
func TestTheMeanRespectsTheDecimalCeiling(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "price", Plural: "prices", Fields: []model.Field{{Name: "x", Type: model.Decimal, Precision: 1000}}}
	s := newStore(t, []model.Resource{r})
	large := "1" + strings.Repeat("0", 999)
	var rows []model.Record
	for i, x := range []string{large, large, large[:999] + "1"} {
		rows = append(rows, insert(t, s, "price", i+1, model.Record{"x": x}))
	}
	mean := &model.Expr{Op: model.ExprAgg, Type: model.Decimal, Agg: model.AggMean, Resource: "price", Field: "x"}
	for _, tc := range []struct {
		cmp model.Cmp
		rhs any
	}{{model.NotNull, nil}, {model.IsNull, nil}, {model.Gte, dec(large)}} {
		filter := model.Where{Cmp: tc.cmp, Type: model.Decimal, Left: mean, Value: tc.rhs}
		got := threeValuesOf(t, s, map[string][]model.Record{"price": rows}, "price", filter, "mean")
		for _, rec := range rows {
			if tri := got[rec["id"].(string)]; tri != model.TriUnknown {
				t.Errorf("%s: got %v", tc.cmp, tri)
			}
		}
	}
}

// 10^1003 is out of range. Even if the discarded payload plus one is a
// valid split index, neither side of a set comparison may observe it.
func TestASetWithAnInvalidIntermediateIsUnknown(t *testing.T) {
	t.Parallel()
	a, b := dec("1"+strings.Repeat("0", 501)), dec("1"+strings.Repeat("0", 502))
	over := &model.Expr{Op: model.ExprMul, Type: model.Decimal, Args: []*model.Expr{a, b}}
	index := &model.Expr{Op: model.ExprAdd, Type: model.Decimal, Args: []*model.Expr{over, dec("1")}}
	bad, good := setx(split(txt("a,b"), txt(","), index)), setx(txt("a"))
	runSetRows(t, []setRow{
		cmpRow("invalid left", bad, model.Intersects, good, model.TriUnknown),
		cmpRow("invalid right", good, model.SetEq, bad, model.TriUnknown),
		cmpRow("invalid right negated", good, model.SetNe, bad, model.TriUnknown),
		cmpRow("valid index", good, model.SetEq, setx(split(txt("a,b"), txt(","), dec("1"))), model.TriTrue),
	})
}

// Round's half-even formula refers to its operand five times. A query
// binds that value once. A generated column or CHECK cannot use a subquery.
func TestNestedRoundsStayBounded(t *testing.T) {
	t.Parallel()
	s := newStore(t, Resources()).(*postgres.Store)
	rec := insert(t, s, "specimen", 1, model.Record{})
	nest := func(depth int) *model.Expr {
		e := round(dec("2.51"), "1")
		for range depth {
			e = round(e, "0")
		}
		return e
	}
	length := func(e *model.Expr) (n int) {
		w := model.Where{Cmp: model.Eq, Type: model.Decimal, Left: e, Value: dec("2")}
		err := s.ViewForTest(ctx, func(tx pgx.Tx) error {
			sql, _, err := s.ListSQLForTest(ctx, tx, "specimen", model.Query{Filters: []model.Where{w}, SortField: "created_at", SortType: model.Time, Limit: 1})
			n = len(sql)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := threeValues(t, s, []model.Record{rec}, w, "round twice")[rec["id"].(string)]; got != model.TriTrue {
			t.Fatalf("round twice: %v", got)
		}
		return n
	}
	if short, long := length(nest(2)), length(nest(12)); long > 10*short {
		t.Fatalf("SQL length for nested round: %d to %d", short, long)
	}
	r := model.Resource{Name: "price", Plural: "prices"}
	if _, err := postgres.ColumnSQL(r, nest(12)); err == nil {
		t.Fatal("unbounded round expansion in generated column")
	}
	if _, err := postgres.CheckSQL(r, []model.Where{{Cmp: model.Eq, Type: model.Decimal, Left: nest(12), Value: dec("2")}}); err == nil {
		t.Fatal("unbounded round expansion in CHECK")
	}
}
