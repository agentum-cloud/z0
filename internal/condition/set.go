// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Sets in a condition (Lean Z0laws.Intersects and SetTheory): the atoms intersects, subset, superset, and eq and ne of two sets
// (the binder's SetEq and SetNe), in and not_in over a set value (x in S is {x} intersects S), and the values {"set": [..]}, union,
// intersection, difference and size. A set is a list of texts (ids, scopes, token kinds); a NULL set, or one with a NULL
// member, is NULL. The left side is a set field or slot ($request.writers, $actor.via), or a text read as a chain of ids split by
// model.ViaSep (a String field: created_via, proposed_via). A comparison of two closed sides folds at bind by model.Eval, which is
// model.SetCmp; else it is a CondExpr whose twin is in internal/postgres/sets.go.

package condition

import (
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

var textKind = model.Types[model.String].Name

// setAtom is the atom of a set comparison, bound or checked.
func (w *walker) setAtom(n Node, ctx string) model.Cond {
	fld, left, set, bound, ok := w.setLeft(n, ctx, false)
	if ok {
		ok = w.allows(n.Op, fld, typeOfKind[fld.Kind], set, bound, false, false)
	}
	c, _ := w.setCompare(n, n.Op, left, ok)
	return c
}

// setIn is x in S and x not_in S, S a set value: {x} intersects S, and its Kleene not for not_in. x is one text (an id, a scope, a kind), so a
// NULL x or a NULL S is NULL, as it is for a list.
func (w *walker) setIn(n Node, ctx string) model.Cond {
	fld, left, set, _, ok := w.setLeft(n, ctx, true)
	if ok && (set || fld.Kind != "" && fld.Kind != textKind && fld.Kind != refKind) {
		w.f.addAt("field", FaultKindMismatch, "%s reads one text or id, not %q, a %s", n.Op, cut(fld.Name, maxTokenLen), cut(fld.Kind, maxTokenLen))
		ok = false
	}
	if left != nil {
		left = &model.Expr{Op: model.ExprSet, Type: model.String, Args: []*model.Expr{left}}
	}
	c, valid := w.setCompare(n, model.Intersects, left, ok)
	if valid && n.Op == model.NotIn {
		return model.CondNot(c)
	}
	return c
}

var refKind = model.Types[model.Ref].Name

// setLeft reads the field of a set atom into the expression of its left side: a set, or a text read as a chain of ids; for member (the field
// of an in or a not_in) the text itself. set says the field is a set, bound that it is a $slot.f.
func (w *walker) setLeft(n Node, ctx string, member bool) (fld Field, left *model.Expr, set, bound, ok bool) {
	bound = strings.HasPrefix(n.Field, "$")
	slot, name, _ := strings.Cut(strings.TrimPrefix(n.Field, "$"), ".")
	read := func(e *model.Expr) *model.Expr { // the text e as the left side
		if member {
			return e
		}
		return &model.Expr{Op: model.ExprChain, Type: model.String, Args: []*model.Expr{e}}
	}
	switch {
	case !bound && w.inAgg: // a column of the record the where tests, read as the row (ExprRow)
		var e *model.Expr
		if fld, e, set, ok = w.rowRead(n.Field); ok {
			left = e
			if !set {
				left = read(e)
			}
		}
	case !bound:
		if fld, ok = w.tested(n.Field, ctx); ok {
			left = read(&model.Expr{Op: model.ExprOuter, Type: typeOfKind[fld.Kind], Field: n.Field})
		}
	case w.isInput(slot) || w.recordOuter(slot):
		w.f.push("field")
		var o operand
		if o, ok = w.expr(Value{Kind: Ref, Slot: slot, Field: name}, Field{}); ok {
			fld, left = Field{Name: n.Field, Kind: o.kind}, read(o.e)
		}
		w.f.pop()
	default:
		var v any
		fld, v, ok = w.left(n.Field)
		if fld.Kind, set = strings.CutPrefix(fld.Kind, "[]"); ok && set {
			left = setLit(v)
		} else if ok {
			left = read(constant(fld.Kind, v))
		}
	}
	return fld, left, set, bound, ok
}

// rowRead is the read of the field name of the record an aggregate's where tests, and its declaration; set says it is the set of writers.
func (w *walker) rowRead(name string) (fld Field, e *model.Expr, set, ok bool) {
	if f, found := find(w.slots[w.rowSlot].Fields, name); found && f.Kind == writersKind {
		return f, &model.Expr{Op: model.ExprRow, Type: model.String, Field: model.WritersField}, true, true
	}
	if fld, ok = w.tested(name, w.rowSlot); ok {
		e = &model.Expr{Op: model.ExprRow, Type: typeOfKind[fld.Kind], Field: name}
	}
	return fld, e, false, ok
}

// setCompare reads the right side of a set atom and builds op over left and it: a constant when both sides are closed. valid is false
// when the atom is faulted or only checked, and the Cond is then the zero one.
func (w *walker) setCompare(n Node, op model.Cmp, left *model.Expr, ok bool) (c model.Cond, valid bool) {
	var right *model.Expr
	w.f.push(gram(n.Op))
	if len(n.Vals) == 1 {
		var read bool
		right, read = w.setOperand(n.Vals[0])
		ok = ok && read
	} else {
		ok = false
		w.f.add(FaultWrongType, "%s takes one set", gram(n.Op))
	}
	w.f.pop()
	if !ok || w.check {
		return model.Cond{}, false
	}
	if computable(left) && computable(right) {
		v, _ := model.Eval(nil, model.Where{Left: left, Type: model.String, Cmp: op, Value: right}, nil) // closed sides read no record and no transaction
		return model.CondTri(v), true
	}
	return model.CondExpr("", left, op, right), true
}

// computable says e reads no record and no table: it can be computed now.
func computable(e *model.Expr) bool {
	open := false
	model.WalkExprs([]model.Where{{Left: e}}, func(x *model.Expr) bool {
		open = open || x.Op == model.ExprOuter || x.Op == model.ExprRow || x.Read()
		return !open
	})
	return !open
}

// settled says e is a constant, or a size of sets that need no record: a comparison of two settled sides folds at bind.
func settled(e *model.Expr) bool { return e.Closed() || e.Op == model.ExprSize && computable(e) }

// setLit is the expression of a set read from a slot: a nil set is one that cannot be computed.
func setLit(v any) *model.Expr {
	members, _ := v.([]any)
	if members == nil {
		return &failed
	}
	e := &model.Expr{Op: model.ExprSet, Type: model.String}
	for _, m := range members {
		e.Args = append(e.Args, &model.Expr{Op: model.ExprLit, Type: model.String, Value: m})
	}
	return e
}

// setOperand reads a value that must be a set: a ref to a set slot ($actor.via, $request.writers), or a union, intersection,
// difference or {"set": [..]}.
func (w *walker) setOperand(v Value) (*model.Expr, bool) {
	switch {
	case v.Kind == Ref && !w.isInput(v.Slot) && !w.recordOuter(v.Slot):
		w.f.push("ref")
		defer w.f.pop()
		fld, x, ok := w.left(v.RefText())
		switch {
		case !ok:
			return nil, false
		case !strings.HasPrefix(fld.Kind, "[]"):
			w.f.add(FaultKindMismatch, "%q is not a set", cut(v.RefText(), maxTokenLen))
			return nil, false
		}
		return setLit(x), true
	case v.Kind == SetVal && v.Fn != "size":
		return w.setForm(v)
	}
	w.f.add(FaultKindMismatch, `a set is {"set": [..]}, a union, intersection or difference, or a ref to a set`)
	return nil, false
}

// setMember reads a member of {"set": [..]}: a text, a ref to a text or to a set (flattened), or a set form.
func (w *walker) setMember(v Value) (*model.Expr, bool) {
	switch {
	case v.Kind == Literal && v.Str:
		return &model.Expr{Op: model.ExprLit, Type: model.String, Value: v.Text}, true
	case v.Kind == Ref && v.Slot == RowSlot && w.inAgg: // a field of the record the where tests: text, a chain column read as its ids, or the writers
		w.f.push("ref")
		defer w.f.pop()
		fld, e, set, ok := w.rowRead(v.Field)
		switch {
		case !ok:
			return nil, false
		case !set && fld.Kind != textKind && fld.Kind != refKind:
			w.f.add(FaultKindMismatch, "a member of a set is text or an id, not the %s %q", fld.Kind, cut(v.Field, maxTokenLen))
			return nil, false
		case !set && model.ChainColumn(v.Field):
			e = &model.Expr{Op: model.ExprChain, Type: model.String, Args: []*model.Expr{e}}
		}
		return e, true
	case v.Kind == Ref && !w.isInput(v.Slot) && !w.recordOuter(v.Slot):
		w.f.push("ref")
		defer w.f.pop()
		fld, x, ok := w.left(v.RefText())
		switch {
		case !ok:
			return nil, false
		case strings.HasPrefix(fld.Kind, "[]"):
			return setLit(x), true
		case fld.Kind != textKind && fld.Kind != model.Types[model.Ref].Name:
			w.f.add(FaultKindMismatch, "a member of a set is text or an id, not the %s %q", fld.Kind, cut(v.RefText(), maxTokenLen))
			return nil, false
		}
		return constant(textKind, x), true
	case v.Kind == SetVal && v.Fn != "size":
		return w.setForm(v)
	}
	w.f.add(FaultKindMismatch, "a member of a set is a text, a ref to a text or a set, or a set")
	return nil, false
}

// setForm is the expression of a set form that makes a set: set, union, intersection or difference.
func (w *walker) setForm(v Value) (*model.Expr, bool) {
	w.f.push(v.Fn)
	defer w.f.pop()
	op, read := model.ExprOp(v.Fn), w.setOperand
	if op == model.ExprSet {
		read = w.setMember
	}
	e, ok := &model.Expr{Op: op, Type: model.String}, true
	for i, a := range v.Args {
		w.f.pushIdx(i)
		x, got := read(a)
		w.f.pop()
		ok = ok && got
		e.Args = append(e.Args, x)
	}
	return e, ok
}

// sizeOf is {"size": a}: the number of distinct members of a set, NULL for a NULL set. Any other set form is no number.
func (w *walker) sizeOf(v Value) (operand, bool) {
	if v.Fn != "size" || len(v.Args) != 1 {
		w.f.add(FaultNotScalar, "a set is read by a set comparison only; size gives a number")
		return operand{}, false
	}
	w.f.push("size")
	defer w.f.pop()
	a, ok := w.setOperand(v.Args[0])
	if !ok {
		return operand{}, false
	}
	return operand{e: &model.Expr{Op: model.ExprSize, Type: model.Decimal, Args: []*model.Expr{a}}, kind: decimalKind}, true
}
