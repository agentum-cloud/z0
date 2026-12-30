// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The SQL of sets, the twin of the Go meaning in internal/model/set.go. A set is a text[] that is NULL or holds no NULL member (a NULL operand
// makes the whole value NULL, as in internal/model/set.go), so every operator below sees a set or a NULL and nothing else. A bare `&&`, `||`,
// INTERSECT or EXCEPT would turn a NULL into FALSE or into the other operand (`ARRAY['a'] || NULL::text[]` is {a}): each is behind a CASE
// that returns NULL first. Each operand is bound ONCE, by a one-row subselect, so a nested value is written once and the text grows with
// its size, not with 2^depth.
// Law: Intersects.intersects_twin

package postgres

import (
	"fmt"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// chainSep is model.ViaSep as a PostgreSQL string literal (the test TestChainFieldIsSplit holds the two to each other).
const chainSep = `E'\x1e'`

// once is body over the columns of one row made of the operands cols: each operand is written once, and body names them r.c0, r.c1...
func once(cols []string, body func(c []string) string) string {
	sel, names := make([]string, len(cols)), make([]string, len(cols))
	for i, c := range cols {
		sel[i], names[i] = fmt.Sprintf("%s AS c%d", c, i), fmt.Sprintf(`"set row".c%d`, i)
	}
	return `(SELECT ` + body(names) + ` FROM (SELECT ` + strings.Join(sel, ", ") + ` OFFSET 0) AS "set row")`
}

// setOperand is the SQL of a, cast to a text (set false) or a text[]; ok is the condition that it can be computed. A text PostgreSQL cannot
// hold cannot be computed, as in call.
func (s *Store) setOperand(a *model.Expr, set bool, root *table, arg func(any) string, n *laterals) (v, ok string, err error) {
	cast := "::text"
	if set {
		cast = "::text[]"
	}
	if lit, _ := a.Value.(string); a.Op == model.ExprLit && !model.TextOK(lit) {
		return "NULL" + cast, "FALSE", nil
	}
	if v, ok, err = s.expr(a, root, arg, n); err != nil {
		return "", "", err
	}
	return "(" + v + ")" + cast, ok, nil
}

// setExpr is the value of a set, a chain or a size, and the condition that its operands can be computed.
func (s *Store) setExpr(e *model.Expr, root *table, arg func(any) string, n *laterals) (v, ok string, err error) {
	cols, ok := make([]string, len(e.Args)), "TRUE"
	isSet := make([]bool, len(e.Args))
	for i, a := range e.Args {
		isSet[i] = e.Op != model.ExprSet && e.Op != model.ExprChain || a.IsSet()
		var aok string
		if cols[i], aok, err = s.setOperand(a, isSet[i], root, arg, n); err != nil {
			return "", "", err
		}
		ok = both(ok, aok)
	}
	null := func(c []string) string { // the CASE guard: any operand NULL
		is := make([]string, len(c))
		for i, x := range c {
			is[i] = x + " IS NULL"
		}
		return strings.Join(is, " OR ")
	}
	switch e.Op {
	case model.ExprSet:
		if len(cols) == 0 {
			return "ARRAY[]::text[]", ok, nil
		}
		return once(cols, func(c []string) string {
			cat := "ARRAY[]::text[]"
			for i, x := range c {
				if isSet[i] {
					cat += " || " + x
				} else {
					cat += " || ARRAY[" + x + "]"
				}
			}
			return "CASE WHEN " + null(c) + " THEN NULL ELSE " + cat + " END"
		}), ok, nil
	case model.ExprChain: // NULL stays NULL, '' is the empty set, an empty id is never one (model.ChainSet)
		if len(cols) != 1 {
			return "", "", fmt.Errorf("postgres: a chain takes one text")
		}
		return once(cols, func(c []string) string {
			return "CASE WHEN " + c[0] + " IS NULL THEN NULL ELSE ARRAY(SELECT i FROM unnest(string_to_array(" + c[0] + ", " + chainSep + `)) AS i WHERE i <> '') END`
		}), ok, nil
	case model.ExprUnion, model.ExprMeet, model.ExprDiff:
		if len(cols) != 2 {
			return "", "", fmt.Errorf("postgres: %q takes two sets", e.Op)
		}
		op := map[model.ExprOp]string{model.ExprUnion: "UNION", model.ExprMeet: "INTERSECT", model.ExprDiff: "EXCEPT"}[e.Op]
		return once(cols, func(c []string) string {
			return "CASE WHEN " + null(c) + " THEN NULL ELSE ARRAY(SELECT m FROM unnest(" + c[0] + ") AS m " + op + " SELECT m FROM unnest(" + c[1] + ") AS m) END"
		}), ok, nil
	case model.ExprSize: // the distinct members; of a NULL set, NULL (never the 0 of a bare cardinality)
		if len(cols) != 1 {
			return "", "", fmt.Errorf("postgres: a size takes one set")
		}
		return once(cols, func(c []string) string {
			return "CASE WHEN " + c[0] + " IS NULL THEN NULL ELSE (SELECT count(DISTINCT m) FROM unnest(" + c[0] + ") AS m)::numeric END"
		}), ok, nil
	}
	return "", "", fmt.Errorf("postgres: %q is not a set", e.Op)
}

// setCmp is the comparison of two sets: NULL when either is NULL, else the array operator that is the law (&&, <@, @>; equal is both
// inclusions, never the = of two arrays, which counts the order and the repeats).
func (s *Store) setCmp(f model.Where, root *table, arg func(any) string, n *laterals) (string, error) {
	right, isExpr := f.Value.(*model.Expr)
	if f.Left == nil || !isExpr {
		return "", fmt.Errorf("postgres: %q compares two sets", f.Cmp)
	}
	l, lok, err := s.setOperand(f.Left, true, root, arg, n)
	if err != nil {
		return "", err
	}
	r, rok, err := s.setOperand(right, true, root, arg, n)
	if err != nil {
		return "", err
	}
	// Discard a failed numeric intermediate before a text function can
	// turn its capped payload into an apparently valid set member.
	l, r = compared(f.Left, root, l, lok), compared(right, root, r, rok)
	return once([]string{l, r}, func(c []string) string {
		var test string
		switch f.Cmp {
		case model.Intersects:
			test = c[0] + " && " + c[1]
		case model.Subset:
			test = c[0] + " <@ " + c[1]
		case model.Superset:
			test = c[0] + " @> " + c[1]
		case model.SetEq:
			test = "(" + c[0] + " <@ " + c[1] + " AND " + c[0] + " @> " + c[1] + ")"
		default:
			test = "NOT (" + c[0] + " <@ " + c[1] + " AND " + c[0] + " @> " + c[1] + ")"
		}
		return "CASE WHEN " + c[0] + " IS NULL OR " + c[1] + " IS NULL THEN NULL ELSE " + test + " END"
	}), nil
}
