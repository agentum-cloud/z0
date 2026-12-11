// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Sets, as Z0laws Intersects and SetTheory give them: a set is a []any of texts in the Record form; nil is the NULL set, and so is a set
// with a NULL member (L5: a NULL poisons the whole value, as it does the SQL twin in internal/postgres/expr.go). The empty set is a non-nil
// []any{}. Order and repeats never count. Both the Go meaning of a Where with a set side (evalExpr) and the binder's fold of two closed sets
// (internal/condition) call these, so there is one meaning in Go.

package model

import (
	"slices"
	"strconv"
	"strings"
)

// The comparisons of two sets, tree-only like Ne and NotIn (never rows of Cmps: a client's filter does not offer them). The field or the
// expression of the Where is the left set, its value the right one.
const (
	Intersects = Cmp("intersects") // A and B share a member
	Subset     = Cmp("subset")     // every member of A is in B
	Superset   = Cmp("superset")   // every member of B is in A
	SetEq      = Cmp("set_eq")     // A and B have the same members, whatever the order and the repeats
	SetNe      = Cmp("set_ne")     // the not of SetEq
)

// IsSetCmp says c compares two sets.
func (c Cmp) IsSetCmp() bool {
	return c == Intersects || c == Subset || c == Superset || c == SetEq || c == SetNe
}

// IsSet says e is a set: the value of its Op is a []any of texts.
func (e *Expr) IsSet() bool {
	return e != nil && (e.Op == ExprSet || e.Op == ExprChain || e.Op == ExprUnion || e.Op == ExprMeet || e.Op == ExprDiff || e.Op == ExprRow && e.Field == WritersField)
}

// members is the distinct texts of s; ok is false for the NULL set (nil, or one with a NULL or a value that is no text).
func members(s []any) (m map[string]bool, ok bool) {
	if s == nil {
		return nil, false
	}
	m = make(map[string]bool, len(s))
	for _, x := range s {
		t, isText := x.(string)
		if !isText {
			return nil, false
		}
		m[t] = true
	}
	return m, true
}

// SetCmp is the comparison op of the sets a and b: a NULL set on either side is unknown.
func SetCmp(op Cmp, a, b []any) Tri {
	x, aok := members(a)
	y, bok := members(b)
	if !aok || !bok {
		return TriUnknown
	}
	in := func(x, y map[string]bool) bool { // x is within y
		for k := range x {
			if !y[k] {
				return false
			}
		}
		return true
	}
	switch op {
	case Intersects:
		for k := range x {
			if y[k] {
				return TriTrue
			}
		}
		return TriFalse
	case Subset:
		return triOf(in(x, y))
	case Superset:
		return triOf(in(y, x))
	case SetEq:
		return triOf(in(x, y) && in(y, x))
	case SetNe:
		return triOf(!in(x, y) || !in(y, x))
	}
	return TriUnknown
}

// SetUnion, SetMeet and SetDiff are a ∪ b, a ∩ b and a \ b, each member once, in the order of a then b; a NULL set in is NULL out.
func SetUnion(a, b []any) []any { return setOp(a, b, func(inA, inB bool) bool { return inA || inB }) }
func SetMeet(a, b []any) []any  { return setOp(a, b, func(inA, inB bool) bool { return inA && inB }) }
func SetDiff(a, b []any) []any  { return setOp(a, b, func(inA, inB bool) bool { return inA && !inB }) }

func setOp(a, b []any, keep func(inA, inB bool) bool) []any {
	x, aok := members(a)
	y, bok := members(b)
	if !aok || !bok {
		return nil
	}
	out := []any{}
	seen := map[string]bool{}
	for _, s := range slices.Concat(a, b) {
		if t := s.(string); !seen[t] {
			seen[t] = true
			if keep(x[t], y[t]) {
				out = append(out, t)
			}
		}
	}
	return out
}

// SetSize is the number of distinct members of a, as the text of a number; ok is false for the NULL set (the value is NULL).
func SetSize(a []any) (n string, ok bool) {
	m, ok := members(a)
	if !ok {
		return "", false
	}
	return strconv.Itoa(len(m)), true
}

// setValue is the value of an ExprSet, ExprChain, ExprUnion, ExprMeet, ExprDiff or ExprSize of args, each computed; nil is NULL.
func setValue(op ExprOp, args []any) any {
	switch op {
	case ExprChain:
		return ChainSet(args[0])
	case ExprUnion:
		return SetUnion(SetOf(args[0]), SetOf(args[1]))
	case ExprMeet:
		return SetMeet(SetOf(args[0]), SetOf(args[1]))
	case ExprDiff:
		return SetDiff(SetOf(args[0]), SetOf(args[1]))
	case ExprSize:
		if n, ok := SetSize(SetOf(args[0])); ok {
			return n
		}
		return nil
	}
	out := []any{} // ExprSet: a text or a set each, flattened; a NULL anywhere is NULL
	for _, a := range args {
		switch x := a.(type) {
		case string:
			out = append(out, x)
		case []any:
			if x == nil {
				return []any(nil)
			}
			out = append(out, x...)
		default:
			return []any(nil)
		}
	}
	return out
}

// SetOf is the set an Expr read gives: the []any of a value in the Record form; nil when v is no set.
func SetOf(v any) []any {
	s, _ := v.([]any)
	return s
}

// ChainSet is the ids of a text that holds a chain (ViaSep between ids): NULL stays NULL, "" is the empty set, an empty id is never one.
func ChainSet(v any) []any {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	out := []any{}
	for _, id := range strings.Split(s, ViaSep) {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}
