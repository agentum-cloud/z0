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
// neither TRUE nor FALSE, by it; Narrowed asks the same function, so the rule and the SQL cannot drift. `in` does not narrow. Nor does who wrote a record
// beside an id, which is read in lower case; the other way round the column of the ids stays as it is, and does.
func Narrow(f Where) (outer *Expr, ok bool) {
	if f.Cmp != Eq || f.Left != nil || f.ByID && f.Type == String {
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
// first name of an Indexes() entry. A partial one (live rows) serves, as every read but a walk's is of live rows.
func (r Resource) Indexed(field string) bool { return r.indexed(field, false) }

// indexed is Indexed; with all, only an index that holds deleted rows too serves (a walk over a self edge reads them).
func (r Resource) indexed(field string, all bool) bool {
	if field == "id" {
		return true
	}
	for _, ix := range r.Table().Indexes {
		if len(ix.Columns) > 0 && ix.Columns[0] == field && (!all || !ix.Live && ix.Where == "") {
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

// Narrowed says e is not a read that scans: a path up a self edge walks by the primary key, down it by the full index of the edge, and
// through a join resource by an index of its key (live link rows); an aggregate or `values` is Narrowed on the resource it reads (peers
// by name), and anything else reads no table. A resource that peers lacks is not narrowed.
func (e *Expr) Narrowed(peers map[string]Resource) bool {
	switch e.Op {
	case ExprAgg, ExprValues, ExprPath:
		r, ok := peers[e.Resource]
		switch {
		case !ok:
			return false
		case e.Op != ExprPath:
			return r.Narrowed(e.Where)
		case e.Key != "":
			return r.Indexed(e.Key)
		}
		return !e.Down || r.indexed(e.Field, true)
	}
	return true
}
