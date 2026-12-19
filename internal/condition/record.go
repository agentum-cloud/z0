// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// A generation expression and a CHECK constraint read one record, the row PostgreSQL computes them on at each write: the slot record alone,
// each $record.f the field f of that row (model.ExprOuter, which the store writes as the bare column), and nothing a request, a clock or another
// row gives. PostgreSQL takes only an IMMUTABLE expression with no subquery there.

// RecordValue binds v over fields, the fields of one record (FieldsOf): its expression and the kind it computes ("" for NULL). A slot
// other than record, a now, a read of records (an aggregate, values, a path), a set, fold or date is a fault, as every check of a bind is.
func RecordValue(v Value, fields []Field) (*model.Expr, string, error) {
	w := recordWalker(fields)
	w.recordOnly(v)
	if err := w.f.err(); err != nil {
		return nil, "", err
	}
	o, _ := w.expr(v, Field{})
	if err := w.f.err(); err != nil {
		return nil, "", err
	}
	return o.e, o.kind, nil
}

// RecordNode binds n over fields as RecordValue binds a value: a bare name tests the field of the record, as $record.f does.
func RecordNode(n Node, fields []Field) (model.Cond, error) {
	w := recordWalker(fields)
	var walk func(n Node)
	walk = func(n Node) {
		if n.Op == model.All || n.Op == model.Any || n.Op == model.Not {
			for _, s := range n.Subs {
				walk(s)
			}
			return
		}
		if rest, bound := strings.CutPrefix(n.Field, "$"); bound && !strings.HasPrefix(rest, RecordSlot+".") {
			w.f.add(FaultBadReference, "a generated value and a CHECK read the record alone: %s is no $record.f", cut(n.Field, maxTokenLen))
		}
		if n.Op.IsSetCmp() || n.Op == has || n.Op == lacks {
			w.f.add(FaultKindMismatch, "a CHECK compares values of a column: %s reads a set", gram(n.Op))
		}
		for _, v := range n.Vals {
			w.recordOnly(v)
		}
	}
	walk(n)
	if err := w.f.err(); err != nil {
		return model.Cond{}, err
	}
	c := w.node(n, Subject)
	if err := w.f.err(); err != nil {
		return model.Cond{}, err
	}
	return c, nil
}

// recordWalker binds over one record with no record in hand: inInput makes each $record.f the open term of the record judged.
func recordWalker(fields []Field) walker {
	return walker{slots: map[string]Slot{Subject: {Fields: fields}}, inInput: true, declared: map[string]bool{}, bound: map[string]operand{}}
}

// recordOnly records a fault for every part of v that is not of one record and IMMUTABLE.
func (w *walker) recordOnly(v Value) {
	v.Each(func(x *Value) {
		switch {
		case x.Kind == Ref && x.Slot != RecordSlot:
			w.f.add(FaultBadReference, "a generated value and a CHECK read the record alone: %s is no $record.f", cut(x.RefText(), maxTokenLen))
		case x.Kind == Now:
			w.f.add(FaultKindMismatch, "now changes from one write to the next: PostgreSQL takes an IMMUTABLE expression only")
		case x.Kind == Aggregate || x.Kind == Values || x.Kind == Path || x.Kind == Items:
			w.f.add(FaultNotScalar, "PostgreSQL computes a column from its own row: no read of records")
		case x.Kind == SetVal:
			w.f.add(FaultNotScalar, "a set is no value of a column")
		case x.Kind == Call && (x.Fn == FnFold || x.Fn == FnDate):
			w.f.add(FaultKindMismatch, "%s is computed by Go alone: PostgreSQL has no twin of it", x.Fn)
		}
	})
}
