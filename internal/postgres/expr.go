// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The SQL of an expression: its value, NULL when it cannot be computed, and the
// condition that it can be. The CASE are what keeps a list equal to the Go check: an aggregate has no record whose where is NULL
// (where_unknown_breaks), one other than count meets no NULL value (skip_null_breaks) and, but for a sum (0, empty_sum_zero), at least one row, and is_null of what cannot
// be computed is NULL (is_null_breaks, div_zero_breaks).
// Law: Cond3.compileE_faithful

package postgres

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Aggregate asks the database the same SQL a list inlines. The filters name no record judged: the caller has bound it.
func (t *pgTx) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	var args []any
	l := hoisting(t.s.depth(t.ctx), filters) // the inputs the filters read twice are computed once here too
	v, _, err := t.s.aggregate(&model.Expr{Op: model.ExprAgg, Resource: resource, Agg: g, Field: field, Where: filters}, nil, params(&args), l)
	if err != nil {
		return "", false, err
	}
	if err := tooMany(args); err != nil {
		return "", false, err
	}
	var out *string
	if err := t.q.QueryRow(t.ctx, l.with()+"SELECT trim_scale("+v+")::text"+l.from(), args...).Scan(&out); err != nil || out == nil {
		return "", false, err
	}
	return *out, true, nil
}

// Members asks the database for the list a filter inlines. e names no record judged: the caller has bound it.
func (t *pgTx) Members(e *model.Expr) ([]any, bool, error) { return t.membersUpTo(e, 0) }

// bounded is the Tx a List asks the lists it binds: at most MaxIn+1 members come back, enough to tell a list past MaxIn, so a very large
// set is never moved to Go.
type bounded struct{ *pgTx }

func (t bounded) Members(e *model.Expr) ([]any, bool, error) { return t.membersUpTo(e, model.MaxIn+1) }

// membersUpTo is Members with a LIMIT inside the ARRAY when limit is above 0.
func (t *pgTx) membersUpTo(e *model.Expr, limit int) ([]any, bool, error) {
	var args []any
	l := hoisting(t.s.depth(t.ctx), []model.Where{{Value: e}})
	q, ok, err := t.s.members(e, nil, params(&args), l)
	if err != nil {
		return nil, false, err
	}
	if err := tooMany(args); err != nil {
		return nil, false, err
	}
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	var out any // NULL: the list cannot be computed, which the empty array is not
	if err := t.q.QueryRow(t.ctx, l.with()+"SELECT CASE WHEN "+ok+" THEN ARRAY("+q+") END"+l.from(), args...).Scan(&out); err != nil || out == nil {
		return nil, false, err
	}
	cols, isArray := out.([]any)
	if !isArray {
		return nil, false, fmt.Errorf("postgres: a list came back as %T", out)
	}
	for i, c := range cols {
		cols[i] = model.FromColumn(e.Type, c)
	}
	return cols, true, nil
}

// Depth asks the database for the round of the walk e that Members reads its members from.
func (t *pgTx) Depth(e *model.Expr) (int, error) {
	var args []any
	l := hoisting(t.s.depth(t.ctx), []model.Where{{Value: e}})
	if e.Op != model.ExprPath {
		return 0, fmt.Errorf("postgres: %q is not a path", e.Op)
	}
	_, _, from, err := t.s.walk(e, nil, params(&args), l)
	if err != nil {
		return 0, err
	}
	if err := tooMany(args); err != nil {
		return 0, err
	}
	var d int
	err = t.q.QueryRow(t.ctx, l.with()+"SELECT (SELECT w.d"+from+")"+l.from(), args...).Scan(&d)
	return d, err
}

// exprCond is the SQL of a comparison with an expression on either side; a nil Left tests the column Field of t, named by alias.
func (s *Store) exprCond(t *table, alias string, root *table, f model.Where, arg func(any) string, n *laterals, inTree bool) (string, error) {
	if f.Cmp.IsSetCmp() {
		return s.setCmp(f, root, arg, n)
	}
	cannot := fmt.Errorf("postgres: cannot filter %q by %q", f.Field, f.Cmp)
	null := f.Cmp == model.IsNull || f.Cmp == model.NotNull
	base, neg := f.Cmp.Base()
	op, known := model.Cmps[base]
	var vals []any
	list, _ := f.Value.(*model.Expr)
	if list.IsList() && (!known || !op.List) {
		return "", cannot
	}
	if !null && !list.IsList() {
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
	lits, computed, bound, err := n.bind(list)
	if err != nil {
		return "", err
	}
	if c := map[bool]string{false: "FALSE", true: "TRUE"}[neg]; bound && (f.Left != nil || t.cols[f.Field]) && (!computed || len(lits) == 0) {
		if !computed { // no parameter of the left is taken, so none is left unused
			c = "NULL"
		}
		return c, nil
	}
	if bound { // the members are the values of an IN, written below as the literals of any In
		vals, list = lits, nil
	}
	var left, member string // member: a member of the list as f reads it, "" as it is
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
	left = compared(f.Left, root, left, ok)
	if f.ByID {
		if vals, left = idList(f, vals, left); list.IsList() {
			member = idText("m.v", list.Type)
		}
	}
	if list.IsList() { // ONE subquery, no values of its own: over an empty one the left is not read, a NULL included
		q, computes, err := s.members(list, root, arg, n)
		if err != nil {
			return "", err
		}
		if member != "" {
			q = "SELECT " + member + " FROM (" + q + ") AS m(v)"
		}
		if !list.Correlated() { // no member is NULL, so IN is = ANY and NOT IN is <> ALL, and PostgreSQL hashes the subquery once
			return "CASE WHEN " + computes + " THEN " + left + map[bool]string{false: " IN (", true: " NOT IN ("}[neg] + q + ") END", nil
		}
		cmp := " = ANY"
		if neg {
			cmp = " <> ALL"
		}
		return "CASE WHEN " + computes + " THEN " + left + cmp + "(ARRAY(" + q + ")) END", nil
	}
	rhs := make([]string, len(vals))
	for i, x := range vals {
		e, isExpr := x.(*model.Expr)
		if !isExpr {
			return "", cannot
		}
		var err error
		if rhs[i], ok, err = s.expr(e, root, arg, n); err != nil {
			return "", err
		}
		rhs[i] = compared(e, root, rhs[i], ok)
		if f.ByID && e.Op != model.ExprLit { // (a literal is turned in idList)
			if f.Left == nil && f.Type == model.Ref {
				rhs[i] = writerID(rhs[i])
			} else {
				rhs[i] = idText(rhs[i], e.Type)
			}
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

// idText is the text by which v, who wrote a record (a String) or an id (a Ref), is compared with the other (model.Where.ByID): the first in lower
// case, the second as PostgreSQL writes a uuid. Never the text as a uuid: one that is none would fail the statement.
// Law: Intersects.reads_of_lower
func idText(v string, t model.Type) string {
	if t == model.String {
		return "lower(" + v + ")"
	}
	return v + "::text"
}

// writerID is the id that v, who wrote a record, names, for a column of ids that stays as it is beside it, so that its index serves: NULL for no writer, and the
// nil UUID, the id of no record, for a name that is none. The form is asked before the cast, which fails the statement on any other text. It is the one form that
// Go reads as an id (model.CanonicalID): pg_input_is_valid takes others.
// Law: Intersects.turn_is_orNil
func writerID(v string) string {
	return "(CASE WHEN " + v + " IS NULL THEN NULL WHEN lower(" + v + ") ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN lower(" + v + ")::uuid ELSE '" + model.UUIDText([16]byte{}) + "'::uuid END)"
}

// idList is the values and the left of f, a comparison by id, as SQL compares them: a column of ids stays as it is, which its index serves, beside the ids
// that the values name, the nil UUID for one that names none (a stored edge never is it, and a value left out would make a list of names the empty
// one: reads_orNil); any other left is a text (idText) beside texts.
// Law: Intersects.dropped_stamp_quiets
func idList(f model.Where, vals []any, left string) ([]any, string) {
	column := f.Left == nil && f.Type == model.Ref && vals != nil
	if !column {
		left = idText(left, f.Type)
	}
	out := slices.Clone(vals)
	for i, x := range vals {
		if e, _ := x.(*model.Expr); e != nil && e.Op == model.ExprLit {
			if s, text := e.Value.(string); text && column {
				out[i] = &model.Expr{Op: model.ExprLit, Type: model.Ref, Value: cmp.Or(model.CanonicalID(s), model.UUIDText([16]byte{}))}
			} else if text {
				out[i] = &model.Expr{Op: model.ExprLit, Type: model.String, Value: strings.ToLower(s)}
			}
		}
	}
	return out, left
}

// bind asks the uncorrelated list e once for the statement (n.tx): its members, whether it can be computed, and bound, that exprCond writes
// the comparison over the values, the three values of the subquery's CASE (Cond3 SQ): NULL when it cannot be computed, FALSE (TRUE for a
// not in) over none, else left IN ($1, ...). The planner sees the values of an IN, so it answers each branch of an OR by its own index
// (BitmapOr); it has no estimate for a subquery. Not bound (the subquery stays): not a List, e not a list, a list inside a record tested
// or correlated with the record judged, or past MaxIn members.
func (n *laterals) bind(e *model.Expr) (lits []any, computed, bound bool, err error) {
	if !e.IsList() || n.tx == nil || n.row != nil || e.Correlated() {
		return nil, false, false, nil
	}
	ms, computed, err := n.tx.Members(e)
	if err != nil || len(ms) > model.MaxIn {
		return nil, false, false, err
	}
	for _, m := range ms {
		lits = append(lits, &model.Expr{Op: model.ExprLit, Type: e.Type, Value: m})
	}
	return lits, computed, true, nil
}

// expr is e as SQL: v its value, one operand that a cast or an operator may follow, and ok the condition that it can be computed. root is
// the table of the record judged. A failed intermediate may still have a numeric payload. Compare through compared.
// An aggregate or a list read in two places or more is a lateral (see laterals); a CASE or a division still writes an operand again,
// with the same parameters. The bounds of a tree (MaxScopeNodes, MaxScopeAggregates) are costs; the parameters of the statement are counted where it is sent.
func (s *Store) expr(e *model.Expr, root *table, arg func(any) string, n *laterals) (v, ok string, err error) {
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
		if v = `"` + e.Field + `"`; root.name != "" { // no name: a generation expression or a CHECK, which name the columns of their row bare
			v = root.name + "." + v
		}
		if e.Type == model.Decimal { // an Int too: it is computed and compared as an exact number
			v += "::numeric"
		}
		return v, "TRUE", nil
	case model.ExprRow:
		return s.row(e, n)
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
		v, ok = "("+a+" "+string(e.Op)+" "+b+")", both(aok, bok)
		if e.Op == model.ExprDiv {
			// Truncate toward zero at 12 places. A zero divisor fails even for a NULL dividend.
			v = "(div(" + a + " * 1e12, NULLIF(" + b + ", 0)) * 1e-12)"
			ok = both(ok, "("+b+" IS NULL OR ("+b+" = 0) IS FALSE)")
		}
		if wideArithmetic(e, root) {
			ok = both(ok, fitsNumber(v))
			// SQL may evaluate a parent even when a child failed. Bound the otherwise
			// unused payload too. This leaves every in-range value unchanged and
			// mentions the child once, even with deeply nested products.
			// Law: Expression.discard_failed
			limit := strconv.Itoa(model.MaxDecimalText)
			v = "trim_scale(mod(trunc(" + v + ", " + limit + "), 1e" + limit + "))"
		}
		return v, ok, nil
	case model.ExprFn:
		return s.call(e, root, arg, n)
	case model.ExprSet, model.ExprChain, model.ExprUnion, model.ExprMeet, model.ExprDiff, model.ExprSize:
		return s.setExpr(e, root, arg, n)
	}
	return "", "", fmt.Errorf("postgres: cannot compute %q", e.Op)
}

// row is the column of the record a where tests (ExprRow), named by the alias records gave it. The writers are the actor and each id of the chain
// of every element of the jsonb, an empty id dropped, a NULL column the NULL set (model.WriterIDs); a chain column that is NULL (a direct write)
// is the empty chain (model.ChainColumn).
func (s *Store) row(e *model.Expr, n *laterals) (v, ok string, err error) {
	if n.row == nil || !n.row.t.cols[e.Field] {
		return "", "", fmt.Errorf("postgres: no record tested has the field %q", e.Field)
	}
	col := n.row.alias + `."` + e.Field + `"`
	switch {
	case e.Field == model.WritersField:
		return "CASE WHEN " + col + " IS NULL THEN NULL ELSE ARRAY(SELECT i FROM jsonb_array_elements(" + col + ") AS w(a), unnest(ARRAY[w.a->>'actor'] || string_to_array(coalesce(w.a->>'via', ''), " +
			chainSep + ")) AS u(i) WHERE i <> '') END", "TRUE", nil
	case model.ChainColumn(e.Field):
		return "COALESCE(" + col + ", '')", "TRUE", nil
	case e.Type == model.Decimal:
		col += "::numeric"
	}
	return col, "TRUE", nil
}

// repeated binds operands once when a function uses them more than once.
// Generated columns and CHECKs cannot contain subqueries. Keep their text
// stable, refusing an excessive expansion before building the next level.
func repeated(root *table, args []string, ok string, body func([]string) string) (string, string, error) {
	if root == nil || root.name != "" {
		return once(args, body), ok, nil
	}
	v := body(args)
	if len(v)+len(ok) > 1<<20 {
		return "", "", fmt.Errorf("postgres: generated column or CHECK function expands beyond 1 MiB of SQL")
	}
	return v, ok, nil
}

// call is the twin of model.Call, written as that file's header gives it: each domain is in ok and
// each guarded argument in a CASE, so a twin never raises; a NULL in gives NULL. A text literal PostgreSQL cannot hold (U+0000, invalid
// UTF-8) is an argument that cannot be computed, as in Go.
// Law: Builtins.compile_faithful
func (s *Store) call(e *model.Expr, root *table, arg func(any) string, n *laterals) (v, ok string, err error) {
	x, ok := make([]string, len(e.Args)), "TRUE"
	for i, a := range e.Args {
		if e.Fn == model.FnRound && i == 1 { // S is written into the SQL, not sent
			continue
		}
		text := e.Fn == model.FnTrim || e.Fn == model.FnLength || e.Fn == model.FnConcat || e.Fn == model.FnSplitPart && i < 2
		cast, av, aok := "::numeric", "NULL", "FALSE"
		if text {
			cast = "::text"
		}
		if lit, _ := a.Value.(string); a.Op != model.ExprLit || model.TextOK(lit) {
			if av, aok, err = s.expr(a, root, arg, n); err != nil {
				return "", "", err
			}
		}
		x[i], ok = av+cast, both(ok, aok)
	}
	switch e.Fn {
	case model.FnRound:
		places, fits := e.RoundScale()
		if !fits {
			return "", "", fmt.Errorf("postgres: a round of %v places", e.Args[1].Value)
		}
		up, down := "1e"+strconv.Itoa(places), "1e-"+strconv.Itoa(places)
		return repeated(root, x[:1], ok, func(c []string) string {
			t := "floor(" + c[0] + " * " + up + " + 0.5)" // half-even: PostgreSQL's round breaks a tie away from zero
			return "((CASE WHEN " + t + " - " + c[0] + " * " + up + " = 0.5 AND mod(" + t + ", 2) <> 0 THEN " + t + " - 1 ELSE " + t + " END) * " + down + ")"
		})
	case model.FnTrim:
		return "btrim(" + x[0] + ", ' ')", ok, nil
	case model.FnLength:
		return "char_length(" + x[0] + ")::numeric", ok, nil
	case model.FnAbs:
		return "abs(" + x[0] + ")", ok, nil
	case model.FnConcat: // never concat(), which skips a NULL
		return "(" + x[0] + " || " + x[1] + ")", ok, nil
	case model.FnMin, model.FnMax: // never a bare LEAST, which skips a NULL
		g := map[model.Fn]string{model.FnMin: "LEAST", model.FnMax: "GREATEST"}[e.Fn]
		return repeated(root, x, ok, func(c []string) string {
			return "(CASE WHEN " + c[0] + " IS NULL OR " + c[1] + " IS NULL THEN NULL ELSE " + g + "(" + c[0] + ", " + c[1] + ") END)"
		})
	case model.FnSplitPart:
		whole := func(i string) string { return i + " >= 1 AND " + i + " = floor(" + i + ") AND " + i + " <= 2147483647" }
		// a comparison reads v alone, so v is NULL where ok is false: NULLIF for the empty delimiter (the header's twin reads v through ok)
		delim, set := "NULLIF("+x[1]+", '')", "("+x[1]+" IS NULL OR "+x[1]+" <> '')"
		if d, text := e.Args[1].Value.(string); text {
			// a literal delimiter is known here: no test of it, which a generation expression could not hold (PostgreSQL folds a comparison
			// of two texts there before it gives them a collation, and refuses it); the empty one cannot be computed, and is NULL. One
			// PostgreSQL cannot hold is the NULL of the loop above, and its FALSE is in ok already.
			delim, set = x[1], "TRUE"
			if d == "" {
				delim, set = "(CASE WHEN FALSE THEN "+x[1]+" END)", "FALSE"
			}
		}
		ok = both(both(ok, set), "("+x[2]+" IS NULL OR ("+whole(x[2])+"))")
		return repeated(root, []string{x[0], delim, x[2]}, ok, func(c []string) string {
			return "split_part(" + c[0] + ", " + c[1] + ", (CASE WHEN " + whole(c[2]) + " THEN " + c[2] + " END)::int)"
		})
	}
	return "", "", fmt.Errorf("postgres: no function %q", e.Fn)
}

// laterals is what one statement shares: the number of its last alias, the reads (by Canon) to compute once, and their joins: a lateral
// for a read correlated with the record judged, a CTE (named in once) for one that is not.
type laterals struct {
	k     int // K, the most steps a path walks
	n     int
	row   *rowOf   // the record the where being written tests (ExprRow), nil outside one
	tx    model.Tx // what a List asks its uncorrelated lists of, once each (model.AskOnce); nil: they stay subqueries
	hoist map[string]bool
	names map[string]string
	once  map[string]bool
	joins strings.Builder
	ctes  strings.Builder
}

// rowOf is the table t a where tests, named a in the statement.
type rowOf struct {
	alias string
	t     *table
}

// from is the FROM of a statement that has no table of its own: one row for the laterals to join.
func (l *laterals) from() string {
	if l.joins.Len() == 0 {
		return ""
	}
	return ` FROM (SELECT) AS "in 0"` + l.joins.String()
}

// mark is a function that puts l back as it is now: a compile that fails after it leaves no alias, join, CTE or name behind.
func (l *laterals) mark() (undo func()) {
	n, names, once, joins, ctes := l.n, maps.Clone(l.names), maps.Clone(l.once), l.joins.String(), l.ctes.String()
	return func() {
		l.n, l.names, l.once = n, names, once
		l.joins.Reset()
		l.joins.WriteString(joins)
		l.ctes.Reset()
		l.ctes.WriteString(ctes)
	}
}

// with is the WITH that starts a statement, its CTEs, or "".
func (l *laterals) with() string {
	if l.ctes.Len() == 0 {
		return ""
	}
	return "WITH " + l.ctes.String() + " "
}

// hoisting is the reads of a list to write once: every aggregate and list that ws read in two places or more, correlated or not (a copy
// takes its parameters again, past the bound of a scope), and every path. What is inside a read met again is not counted twice: it is
// compiled with the first.
func hoisting(k int, ws []model.Where) *laterals {
	l := &laterals{k: k, hoist: map[string]bool{}, names: map[string]string{}, once: map[string]bool{}}
	seen := map[string]bool{}
	model.WalkExprs(ws, func(e *model.Expr) bool {
		if !e.Read() {
			return true
		}
		key := e.Canon()
		if key == "" || !seen[key] {
			seen[key] = true
			if key != "" && e.Op == model.ExprPath {
				l.hoist[key] = true // a path is a lateral even read once (members)
			}
			return true
		}
		l.hoist[key] = true
		return false
	})
	return l
}

// read is the value v and the condition ok of the read e, as build writes them. A hoisted one is the columns of one row made at its first
// use, after the rows it reads. Correlated with the record judged, it is a lateral, one row for each record (no FROM; OFFSET 0 keeps
// PostgreSQL from writing it back into each use), Cond3 lateral_agrees; else a MATERIALIZED CTE, one row for the statement, each use an
// uncorrelated subquery: no read that holds it becomes correlated, and an IN of it is hashed. The names hold a space, which no table or
// field does.
func (l *laterals) read(e *model.Expr, build func() (v, ok string, err error)) (v, ok string, err error) {
	return l.readFrom(e, func() (string, string, string, error) {
		v, ok, err := build()
		return v, ok, "", err
	})
}

// readFrom is read for a read whose v and ok are two columns of one query, from (" FROM ..."): it is always a lateral or a CTE, so the
// query is written once, shared by each use of e when e is hoisted.
func (l *laterals) readFrom(e *model.Expr, build func() (v, ok, from string, err error)) (v, ok string, err error) {
	var key string
	if len(l.hoist) > 0 {
		key = e.Canon()
	}
	shared := l.hoist[key]
	name := l.names[key]
	if !shared || name == "" {
		var from string
		if v, ok, from, err = build(); err != nil {
			return "", "", err
		}
		if !shared && from == "" {
			return v, ok, nil
		}
		l.n++
		name = fmt.Sprintf(`"in %d"`, l.n)
		row := "SELECT " + v + ` AS "in v", ` + ok + ` AS "in ok"` + from
		if e.Correlated() {
			l.joins.WriteString(" CROSS JOIN LATERAL (" + row + " OFFSET 0) AS " + name)
		} else { // one row for the statement: a CTE each use reads by an uncorrelated subquery (an InitPlan), which an IN hashes
			if l.ctes.Len() > 0 {
				l.ctes.WriteString(", ")
			}
			l.ctes.WriteString(name + " AS MATERIALIZED (" + row + ")")
			l.once[name] = true
		}
		if shared {
			l.names[key] = name
		}
	}
	if l.once[name] {
		return `(SELECT "in v" FROM ` + name + ")", `(SELECT "in ok" FROM ` + name + ")", nil
	}
	return name + `."in v"`, name + `."in ok"`, nil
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

// records is the FROM and WHERE of the live records of t that satisfy ws, each named a and correlated to root, and the guard: ws is
// TRUE or FALSE on every live record (Cond3 rowsOk).
// The guard that looks for such a record is narrowed by each conjunct `column = v` of the where, v a constant or a column of the record
// judged: with v not NULL, a record neither TRUE nor FALSE has no FALSE conjunct (Cond3 allK_false_iff), so its column is v or NULL, which
// an index of the column finds. A declared NOT NULL is not trusted (the database may hold a NULL all the same): the column is always asked
// IS NULL too, and under an empty column of the record judged every record is read.
// ponytail: a where with no such conjunct (a range, `in`, an `any`) is still read whole for each record judged, and
// under SERIALIZABLE that read conflicts with any write of the table. Narrow by `in` too if it is met.
func (s *Store) records(t *table, ws []model.Where, root *table, arg func(any) string, n *laterals) (a, from, guard string, err error) {
	n.n++
	a = fmt.Sprintf("e%d", n.n)
	where := model.Conjuncts(ws)
	was := n.row
	n.row = &rowOf{a, t}
	parts, err := s.conds(t, a, root, where, arg, n, true)
	n.row = was
	if err != nil {
		return "", "", "", err
	}
	live := " FROM " + t.name + " AS " + a + " WHERE " + a + "." + model.LiveSQL
	// A list read for a control decision cannot depend on business votes.
	// Law: Duties.vote_dependency
	if s.privileged {
		if guard := controlRows(t.r.Name, a+"."); guard != "" {
			live += " AND " + guard
		}
	}
	from, guard = live, "TRUE"
	if len(parts) > 0 {
		w := strings.Join(parts, " AND ") // written twice, with the same parameters
		from += " AND " + w
		near := live
		var empty []string // the columns of the record judged that narrow: v is NULL where one is
		for i, f := range where {
			outer, ok := model.Narrow(f)
			if !ok {
				continue
			}
			if outer != nil {
				if root == nil {
					continue
				}
				empty = append(empty, root.name+`."`+outer.Field+`" IS NULL`)
			}
			near += " AND (" + parts[i] + " OR " + a + `."` + f.Field + `" IS NULL)`
		}
		none := func(rows string) string { return "NOT EXISTS (SELECT 1" + rows + " AND (" + w + ") IS NULL)" }
		guard = none(near)
		if len(empty) > 0 { // CASE: the whole read is not made, nor locked, unless it is needed
			guard = "CASE WHEN " + strings.Join(empty, " OR ") + " THEN " + none(live) + " ELSE " + guard + " END"
		}
	}
	return a, from, guard, nil
}

// aggregate is expr of an aggregate: a subquery on the records of its resource. It can be computed only if the guard of records holds.
func (s *Store) aggregate(e *model.Expr, root *table, arg func(any) string, n *laterals) (v, ok string, err error) {
	return n.read(e, func() (string, string, error) { return s.subquery(e, root, arg, n) })
}

func (s *Store) subquery(e *model.Expr, root *table, arg func(any) string, n *laterals) (v, ok string, err error) {
	t, err := s.table(e.Resource)
	if err != nil {
		return "", "", err
	}
	a, from, guard, err := s.records(t, e.Where, root, arg, n)
	if err != nil {
		return "", "", err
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
	// a NULL member: never the aggregate of the rest (skip_null_breaks); the guard of records is "no row errs"
	computes := "count(*) = count(" + col + ")"
	if e.Agg == model.AggSum { // the sum of no record is 0, as the judge's
		// Law: Cond3.empty_sum_zero
		g = "coalesce(" + g + ", 0)"
	} else { // no min, max, mean or median of no record
		computes += " AND count(*) > 0"
	}
	if e.Agg == model.AggSum || e.Agg == model.AggMean || e.Agg == model.AggMedian {
		computes = both(computes, fitsNumber(g))
	}
	return guarded("(SELECT CASE WHEN " + computes + " THEN " + g + " END" + from + ")"), both(guard, "(SELECT "+computes+from+")"), nil
}

// members is a values or path list as SQL (Cond3 SQ): q the subquery of its members, no NULL among them, and ok the condition that the
// list can be computed. Over a list that cannot, q says nothing: it is never read as the empty one.
// ponytail: a path from the record judged is a recursive query run again for each row listed, about 0.1 ms a row inside an aggregate; a join
// resource needs an index on its key column (declare Filter on the edge), else each step reads the whole table.
func (s *Store) members(e *model.Expr, root *table, arg func(any) string, n *laterals) (q, ok string, err error) {
	if e.Op == model.ExprPath { // always a lateral or a CTE: one walk gives the members and the condition
		v, ok, err := n.readFrom(e, func() (string, string, string, error) { return s.walk(e, root, arg, n) })
		return "SELECT unnest(" + v + ")", ok, err
	}
	if !n.hoist[e.Canon()] {
		return s.memberQuery(e, root, arg, n)
	}
	// in a lateral a list is an array, never NULL (over no member it is '{}'), read by its members (Cond3 SQ.outerL)
	v, ok, err := n.read(e, func() (string, string, error) {
		q, ok, err := s.memberQuery(e, root, arg, n)
		return "ARRAY(" + q + ")", ok, err
	})
	return "SELECT unnest(" + v + ")", ok, err
}

func (s *Store) memberQuery(e *model.Expr, root *table, arg func(any) string, n *laterals) (q, ok string, err error) {
	t, err := s.table(e.Resource)
	if err != nil {
		return "", "", err
	}
	switch e.Op {
	case model.ExprValues:
		a, from, guard, err := s.records(t, e.Where, root, arg, n)
		if err != nil {
			return "", "", err
		}
		if !t.cols[e.Field] {
			return "", "", fmt.Errorf("postgres: cannot list %q of %q", e.Field, e.Resource)
		}
		col := a + `."` + e.Field + `"`
		x := col
		if e.Type == model.Decimal { // an Int too, as ExprOuter
			x += "::numeric"
		}
		return "SELECT " + x + from + " AND " + col + " IS NOT NULL", guard, nil
	}
	return "", "", fmt.Errorf("postgres: %q is not a list", e.Op)
}

// walk is the members of a path as an array v and its condition ok of being computable, both columns of the one query from (Cond3 SQ;
// Path.levelCTE_agrees): over no id v is '{}' and ok is true.
func (s *Store) walk(e *model.Expr, root *table, arg func(any) string, n *laterals) (v, ok, from string, err error) {
	t, err := s.table(e.Resource)
	if err != nil {
		return "", "", "", err
	}
	// a self edge goes from a row by its id, deleted ones too; a join resource through its live link rows only
	key, live := "id", ""
	if e.Key != "" {
		key, live = e.Key, " AND p."+model.LiveSQL
	}
	if !t.cols[key] || !t.cols[e.Field] || len(e.Args) != 1 || e.Down && e.Key != "" {
		return "", "", "", fmt.Errorf("postgres: cannot walk %q of %q", e.Field, e.Resource)
	}
	var seeds string
	if from := e.Args[0]; from.IsList() {
		seeds, ok, err = s.members(from, root, arg, n)
	} else {
		var x string
		x, ok, err = s.expr(from, root, arg, n)
		seeds = "SELECT (" + x + ")::uuid" // a bare NULL would be text
	}
	if err != nil {
		return "", "", "", err
	}
	n.n++
	up := fmt.Sprintf(`"up %d"`, n.n) // the space: no table is named so, the walked one included
	edge, to, k := key, e.Field, strconv.Itoa(n.k)
	if e.Down {
		edge, to = to, edge
	}
	// The level query (Path.levelCTE_agrees): one row per round, f the ids first met in it, r every id met so far, d the round. A round
	// extends the last row only (UNION ALL) and keeps of the next ids those not in r, as a set (EXCEPT, not EXCEPT ALL:
	// level_except_breaks), so each id is extended once. The anchor is one row even with no seed; no next id ends the walk (array_agg of
	// none is NULL). It stops after round K + 1, the guard and the flag with the same K (level_flag_round_breaks).
	walk := "WITH RECURSIVE " + up + "(f, r, d) AS (SELECT a, a, 0 FROM (SELECT coalesce(array_agg(DISTINCT x), '{}') FROM (" + seeds +
		") t(x) WHERE x IS NOT NULL) s(a) UNION ALL SELECT n.f, " + up + ".r || n.f, " + up + ".d + 1 FROM " + up +
		" CROSS JOIN LATERAL (SELECT array_agg(y) FROM (SELECT p.\"" + to + "\" FROM " + t.name + " AS p WHERE p.\"" + edge + "\" = ANY(" + up +
		".f) AND p.\"" + to + "\" IS NOT NULL" + live + " EXCEPT SELECT unnest(" + up + ".r)) z(y)) n(f) WHERE " + up + ".d <= " + k +
		" AND n.f IS NOT NULL) SELECT r, d FROM " + up + " ORDER BY d DESC LIMIT 1"
	// the last round: its r are the members when it is at most K, and the list cannot be computed when it is K + 1
	return "(CASE WHEN w.d <= " + k + " THEN w.r END)", both(ok, "w.d <= "+k), " FROM (" + walk + ") AS w", nil
}
