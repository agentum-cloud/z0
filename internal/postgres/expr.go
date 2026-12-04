// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The SQL of an expression, as Z0laws.Cond3 compiles it (compileE and okS): its value, NULL when it cannot be computed, and the
// condition that it can be. The CASE are what keeps a list equal to the Go check: an aggregate has no record whose where is NULL
// (where_unknown_breaks), one other than count meets no NULL value and at least one row (skip_null_breaks), and is_null of what cannot
// be computed is NULL (is_null_breaks, div_zero_breaks).

package postgres

import (
	"errors"
	"fmt"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Aggregate asks the database the same SQL a list inlines. The filters name no record judged: the caller has bound it.
func (t *pgTx) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	var args []any
	n := 0
	v, _, err := t.s.aggregate(&model.Expr{Op: model.ExprAgg, Resource: resource, Agg: g, Field: field, Where: filters}, nil, params(&args), &n)
	if err != nil {
		return "", false, err
	}
	var out *string
	if err := t.q.QueryRow(t.ctx, "SELECT trim_scale("+v+")::text", args...).Scan(&out); err != nil || out == nil {
		return "", false, err
	}
	return *out, true, nil
}

// Members is not compiled yet: story 15.4b, phase P4.
func (t *pgTx) Members(*model.Expr) ([]any, bool, error) {
	return nil, false, errors.New("postgres: a values or path list cannot be read yet")
}

// exprCond is the SQL of a comparison with an expression on either side; a nil Left tests the column Field of t, named by alias.
func (s *Store) exprCond(t *table, alias string, root *table, f model.Where, arg func(any) string, n *int, inTree bool) (string, error) {
	cannot := fmt.Errorf("postgres: cannot filter %q by %q", f.Field, f.Cmp)
	null := f.Cmp == model.IsNull || f.Cmp == model.NotNull
	base, neg := f.Cmp.Base()
	op, known := model.Cmps[base]
	var vals []any
	if e, _ := f.Value.(*model.Expr); e.IsList() { // read as no values it would be an empty list: refuse until the SQL is here
		return "", cannot
	}
	if !null {
		vals = []any{f.Value}
		if op.List {
			vals, _ = f.Value.([]any)
		}
		if !known || len(vals) > model.MaxIn || len(vals) == 0 && !inTree {
			return "", cannot
		}
		if len(vals) == 0 { // as leaf: an empty In is FALSE, an empty NotIn TRUE; before any parameter is taken
			return map[bool]string{false: "FALSE", true: "TRUE"}[neg], nil
		}
	}
	var left string
	ok := "TRUE"
	switch {
	case f.Left != nil:
		var err error
		if left, ok, err = s.expr(f.Left, root, arg, n); err != nil {
			return "", err
		}
	case t.cols[f.Field]:
		left = `"` + f.Field + `"`
		if alias != "" {
			left = alias + "." + left
		}
	default:
		return "", cannot
	}
	switch f.Cmp {
	case model.IsNull:
		return "CASE WHEN " + ok + " THEN " + left + " IS NULL END", nil
	case model.NotNull:
		return "CASE WHEN " + ok + " THEN (" + left + " IS NULL) IS FALSE END", nil
	}
	rhs := make([]string, len(vals))
	for i, x := range vals {
		e, isExpr := x.(*model.Expr)
		if !isExpr {
			return "", cannot
		}
		var err error
		if rhs[i], _, err = s.expr(e, root, arg, n); err != nil {
			return "", err
		}
	}
	sql := op.SQL
	if neg {
		sql = map[string]string{"=": "<>", "IN": "NOT IN"}[sql]
	}
	if op.List {
		return left + " " + sql + " (" + strings.Join(rhs, ", ") + ")", nil
	}
	return left + " " + sql + " " + rhs[0], nil
}

// expr is e as SQL: v its value, one operand that a cast or an operator may follow, and ok the condition that it can be computed. root is
// the table of the record judged. Every parameter of ok is one of v too, so v may be used alone.
// ponytail: an input is inlined at each use, and a CASE or a division writes it again; the bounds of a tree (MaxScopeNodes, MaxScopeExists)
// are the only limit, and a text past PostgreSQL's 65535 parameters is an error (nothing listed). A CTE for each input if it is met.
func (s *Store) expr(e *model.Expr, root *table, arg func(any) string, n *int) (v, ok string, err error) {
	switch e.Op {
	case model.ExprFail:
		return "NULL", "FALSE", nil
	case model.ExprLit:
		if e.Value == nil {
			return "NULL", "TRUE", nil
		}
		col, fits := model.ColumnLiteral(e.Type, e.Value)
		if !fits {
			return "", "", fmt.Errorf("postgres: an expression holds %v, which is not a %s", e.Value, model.Types[e.Type].Name)
		}
		return arg(col) + "::" + model.Types[e.Type].SqlType, "TRUE", nil
	case model.ExprOuter:
		if root == nil || !root.cols[e.Field] {
			return "", "", fmt.Errorf("postgres: no record judged has the field %q", e.Field)
		}
		v = root.name + `."` + e.Field + `"`
		if e.Type == model.Decimal { // an Int too: it is computed and compared as an exact number
			v += "::numeric"
		}
		return v, "TRUE", nil
	case model.ExprAgg:
		return s.aggregate(e, root, arg, n)
	case model.ExprAdd, model.ExprSub, model.ExprMul, model.ExprDiv:
		if len(e.Args) != 2 {
			return "", "", fmt.Errorf("postgres: %q takes two values", e.Op)
		}
		a, aok, err := s.expr(e.Args[0], root, arg, n)
		if err != nil {
			return "", "", err
		}
		b, bok, err := s.expr(e.Args[1], root, arg, n)
		if err != nil {
			return "", "", err
		}
		a, b = a+"::numeric", b+"::numeric"
		if e.Op != model.ExprDiv {
			return "(" + a + " " + string(e.Op) + " " + b + ")", both(aok, bok), nil
		}
		// truncated toward zero at 12 places, as the Go judge; by zero it cannot be computed, a NULL divisor stays NULL
		return "(div(" + a + " * 1e12, NULLIF(" + b + ", 0)) * 1e-12)", both(both(aok, bok), "("+b+" IS NULL OR ("+b+" = 0) IS FALSE)"), nil
	}
	return "", "", fmt.Errorf("postgres: cannot compute %q", e.Op)
}

// both is a AND b.
func both(a, b string) string {
	switch {
	case a == "TRUE":
		return b
	case b == "TRUE":
		return a
	}
	return a + " AND " + b
}

// aggregate is expr of an aggregate: a subquery on the live records of its resource, correlated to root by its filters. It can be
// computed only if the where is TRUE or FALSE on every one of them (Cond3 rowsOk).
// The guard that looks for such a record is narrowed by each conjunct `column = v` of the where, v never NULL: a record neither TRUE nor
// FALSE has no FALSE conjunct (Cond3 allK_false_iff), so its column is v or NULL, which an index of the column finds.
// ponytail: a where with no such conjunct (a range, `in`, an `any`, a v that may be NULL) is still read whole for each record judged, and
// under SERIALIZABLE that read conflicts with any write of the table. Narrow by `in` too if it is met.
func (s *Store) aggregate(e *model.Expr, root *table, arg func(any) string, n *int) (v, ok string, err error) {
	t, err := s.table(e.Resource)
	if err != nil {
		return "", "", err
	}
	*n++
	a := fmt.Sprintf("e%d", *n)
	where := conjuncts(e.Where)
	parts, err := s.conds(t, a, outerRef{root: root}, where, arg, n, true)
	if err != nil {
		return "", "", err
	}
	live := " FROM " + t.name + " AS " + a + " WHERE " + a + "." + model.LiveSQL
	from, guard := live, "TRUE"
	if len(parts) > 0 {
		w := strings.Join(parts, " AND ") // written twice, with the same parameters
		from += " AND " + w
		near := live
		for i, f := range where {
			if f.Cmp != model.Eq || f.Left != nil || !neverNull(f.Value, root) {
				continue
			}
			if c := parts[i]; t.notNull[f.Field] {
				near += " AND " + c
			} else {
				near += " AND (" + c + " OR " + a + `."` + f.Field + `" IS NULL)`
			}
		}
		guard = "NOT EXISTS (SELECT 1" + near + " AND (" + w + ") IS NULL)"
	}
	guarded := func(v string) string {
		if guard == "TRUE" {
			return v
		}
		return "(CASE WHEN " + guard + " THEN " + v + " END)"
	}
	if e.Agg == model.AggCount {
		return guarded("(SELECT count(*)::numeric" + from + ")"), guard, nil
	}
	if !t.cols[e.Field] {
		return "", "", fmt.Errorf("postgres: cannot aggregate %q of %q", e.Field, e.Resource)
	}
	col := a + `."` + e.Field + `"`
	x := col + "::numeric"
	var g string
	switch e.Agg {
	case model.AggSum, model.AggMin, model.AggMax:
		g = string(e.Agg) + "(" + x + ")"
	case model.AggMean:
		g = "div(sum(" + x + ") * 1e12, NULLIF(count(" + col + "), 0)) * 1e-12"
	case model.AggMedian: // the mean of the two middles, exact: percentile_cont would go through a float
		g = "(percentile_disc(0.5) WITHIN GROUP (ORDER BY " + x + ") + percentile_disc(0.5) WITHIN GROUP (ORDER BY " + x + " DESC)) * 0.5"
	default:
		return "", "", fmt.Errorf("postgres: no aggregate %q", e.Agg)
	}
	computes := "count(*) = count(" + col + ") AND count(*) > 0"
	return guarded("(SELECT CASE WHEN " + computes + " THEN " + g + " END" + from + ")"), both(guard, "(SELECT "+computes+from+")"), nil
}

// conjuncts are the filters ws, every All among them replaced by its own: the same condition.
func conjuncts(ws []model.Where) []model.Where {
	var out []model.Where
	for _, w := range ws {
		if w.Cmp == model.All && w.Left == nil {
			out = append(out, conjuncts(w.Sub)...)
		} else {
			out = append(out, w)
		}
	}
	return out
}

// neverNull says the value v of a filter is not NULL for any record judged of the table root: a constant, or a column that holds no NULL.
func neverNull(v any, root *table) bool {
	e, ok := v.(*model.Expr)
	switch {
	case !ok:
		return v != nil
	case e.Op == model.ExprLit:
		return e.Value != nil
	case e.Op == model.ExprOuter:
		return root != nil && root.notNull[e.Field]
	}
	return false
}
