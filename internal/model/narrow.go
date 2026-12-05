// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

// Conjuncts are the filters ws, every All among them replaced by its own: the same condition.
func Conjuncts(ws []Where) []Where {
	var out []Where
	for _, w := range ws {
		if w.Cmp == All && w.Left == nil {
			out = append(out, Conjuncts(w.Sub)...)
		} else {
			out = append(out, w)
		}
	}
	return out
}

// Narrow says the conjunct f narrows a read of its resource: `column eq v`, v a constant that is not NULL, or a column of the record
// judged (outer, the ExprOuter that names it; nil for a constant). A Store narrows the read, and the guard that looks for a record
// neither TRUE nor FALSE, by it; Narrowed asks the same function, so the rule and the SQL cannot drift. `in` does not narrow.
func Narrow(f Where) (outer *Expr, ok bool) {
	if f.Cmp != Eq || f.Left != nil {
		return nil, false
	}
	if e, isExpr := f.Value.(*Expr); isExpr {
		switch {
		case e.Op == ExprOuter:
			return e, true
		case e.Op == ExprLit && e.Value != nil:
			return nil, true
		}
		return nil, false
	}
	return nil, f.Value != nil
}

// Indexed says field leads an index z0 declares on the table of r: the id, an edge, a Unique, Filter or Sort field, the stamps, the
// first name of an Indexes() entry. The table is partial (live rows), as every read of it is.
func (r Resource) Indexed(field string) bool {
	if field == "id" {
		return true
	}
	for _, ix := range r.Table().Indexes {
		if len(ix.Columns) > 0 && ix.Columns[0] == field {
			return true
		}
	}
	return false
}

// Narrowed says the read of r that holds every one of ws (the where of an aggregate or of values) has a top-level conjunct that
// Narrow accepts on a column that leads an index: it finds its records by that index, not by a scan.
func (r Resource) Narrowed(ws []Where) bool {
	for _, f := range Conjuncts(ws) {
		if _, ok := Narrow(f); ok && r.Indexed(f.Field) {
			return true
		}
	}
	return false
}

// Narrowed says e is not a read that scans: a path walks by the primary key or an edge, an aggregate or `values` is Narrowed on the
// resource it reads (peers by name), and anything else reads no table. A resource that peers lacks is not narrowed.
func (e *Expr) Narrowed(peers map[string]Resource) bool {
	switch e.Op {
	case ExprAgg, ExprValues:
		r, ok := peers[e.Resource]
		return ok && r.Narrowed(e.Where)
	}
	return true
}
