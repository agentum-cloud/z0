// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"slices"
)

// widenSteps is the work the widening search may do for one resource, counted as the lint's steps are (the columns, each candidate, each
// row judged on it). It is the search's own: a lint search that ran out never makes a change look narrower, and this one running out is
// "incomplete", which blocks the activation.
const widenSteps = 200_000 // ponytail: unmeasured beyond the documents of the tests; measure on real documents

// widenBudget is widenSteps as a variable only so that a test can make the search run out.
var widenBudget = widenSteps

// ---- the cover: what proves a row of this version no wider than the version in force, with no search

// fieldsCover says the fields the allow row y lets a patch change include the ones x does.
func fieldsCover(x, y Row) bool {
	switch {
	case !y.HasFields:
		return true
	case !x.HasFields:
		return false
	}
	return !slices.ContainsFunc(x.Fields, func(f string) bool { return !slices.Contains(y.Fields, f) })
}

// covers says the allow row y of the version in force matches whatever the allow row x of this version matches: y names the fields x does
// (or more) and each cell of y is implied by a cell of x.
func covers(x, y *crow) bool {
	return fieldsCover(x.r, y.r) && rowImp(x, y)
}

// nonempty says a cell takes at least one value (a cell of no value is never true, so a deny row that has one never fires on a value, but it
// does on a NULL: it is no stand-in for a cell that is).
func nonempty(c ccell) bool {
	return c.plain && (len(c.set.fin) > 0 || len(c.set.iv) > 0)
}

// keeps says the deny row d2 of this version fires wherever the deny row d of the version in force does: each cell of d2 is implied by a cell
// of d on its column, and is that very cell or a cell that takes a value (so it reads a NULL as d's does).
func keeps(d, d2 *crow) bool {
	return !slices.ContainsFunc(d2.cells, func(q ccell) bool {
		return !slices.ContainsFunc(d.cells, func(p ccell) bool { return implies(p, q) && (sameCell(p, q) || nonempty(q)) })
	})
}

// ---- masked by a union of deny rows

// unionMasks says the allow row x lies inside the union of the deny rows: one of its cells takes a finite set of values, and for each value
// some deny row has every other cell implied by x and holds that value on this column.
func unionMasks(x *crow, denies []*crow, p ccell) bool {
	if !p.plain || p.cc.Source == srcExists || p.set.step != nil {
		return false
	}
	for _, v := range p.set.fin {
		if !slices.ContainsFunc(denies, func(d *crow) bool { return denyHolds(x, d, p.id, v) }) {
			return false
		}
	}
	return true
}

// denyHolds says every cell of d off the column is implied by a cell of x, and each cell of d on the column holds the value v.
func denyHolds(x, d *crow, id, v string) bool {
	for _, q := range d.cells {
		if q.id == id {
			if !q.plain || q.set.step != nil || !slices.Contains(q.set.fin, v) {
				return false
			}
		} else if !slices.ContainsFunc(x.cells, func(p ccell) bool { return implies(p, q) }) {
			return false
		}
	}
	return true
}

// maskedUnion: an allow row no single deny row masks, but the deny rows together do (a refusal: the row admits nothing).
func (l *lint) maskedUnion() {
	s := l.draft
	for _, x := range s.allow {
		if slices.ContainsFunc(s.denies, func(d *crow) bool { return rowImp(x, d) }) {
			continue // masked: said already
		}
		for _, p := range x.cells {
			if unionMasks(x, s.denies, p) {
				w := l.search([]*crow{x}, false, func(w *wit) bool { return s.holds(w.facts(s.res), w, x) })
				l.add("masked_by_union", x, append([]*crow{x}, s.denies...), w, "the deny rows together refuse every request this allow row admits")
				break
			}
		}
	}
}

// ---- the widening search

// widen is the search for what this version admits and the version in force refuses. A row of this version no row of the version in force
// covers, and a deny row of the version in force no deny row of this one keeps, is searched: the candidates of the grid are judged by both
// versions, and the first that this version admits and the version in force refuses is a widening with that witness. A row with no such
// candidate may still widen (the cover is sound, not complete): may_widen. A search that ran out of its own budget is incomplete. Nothing
// is said when every row is covered and every deny row kept. With no version in force there is nothing to widen.
func (l *lint) widen() {
	if !l.hasActive {
		return
	}
	old := l.old
	if old == nil { // the version in force names no table of this resource: every request is refused (the resource is closed)
		old = &ruleSet{res: l.draft.res}
	}
	sl := &lint{cat: l.cat, name: l.name, doc: l.doc, draft: l.draft, old: old, sets: []*ruleSet{l.draft, old}, budget: widenBudget}
	test := func(w *wit) bool { return l.draft.answer(w, true) && !old.answer(w, true) }
	for _, x := range l.draft.allow {
		if !slices.ContainsFunc(old.allow, func(y *crow) bool { return covers(x, y) }) {
			if w, r := sl.searchWiden([]*crow{x}, test); !sl.proved(r) {
				l.verdict(r, w, x, nil)
			}
		}
	}
	for _, d := range old.denies {
		if !slices.ContainsFunc(l.draft.denies, func(d2 *crow) bool { return keeps(d, d2) }) {
			guides := []*crow{d} // only an allow row that can fire together with d can open what d refused
			for _, x := range l.draft.allow {
				if !disj(d, x) {
					guides = append(guides, x)
				}
			}
			if len(guides) == 1 {
				continue
			}
			if w, r := sl.searchWiden(guides, test); !sl.proved(r) {
				l.verdict(r, w, nil, d)
			}
		}
	}
}

// proved says a search that walked its whole grid and found nothing has shown the row covered: every row of both versions holds plain cells
// only (finite sets and intervals: no reference, instant, exists, writers, set of scopes or fields), no column was cut short and none has a
// domain too big to try whole, so the grid holds a value of every class the rows tell apart.
func (l *lint) proved(r result) bool {
	if r != done || l.base.truncated {
		return false
	}
	if slices.ContainsFunc(l.base.keys, func(k *gkey) bool { return len(k.cc.domain) > maxDomain }) {
		return false
	}
	return !slices.ContainsFunc(l.sets, func(s *ruleSet) bool {
		return slices.ContainsFunc(s.all, func(x *crow) bool {
			return x.r.HasFields || slices.ContainsFunc(x.cells, func(c ccell) bool { return !c.plain })
		})
	})
}

// searchWiden walks the grid under the widening budget: the witness, and whether the walk ran out.
func (l *lint) searchWiden(guides []*crow, test func(*wit) bool) (*wit, result) {
	if l.base == nil {
		l.base = newBase(l.sets, l.cat.Scopes(), func(n int) { l.spend(n) })
		l.base.signedIn()
	}
	rows := len(l.draft.all) + len(l.old.all)
	return l.base.forGuides(guides).walk(l, rows, test)
}

// verdict turns the result of a search into a finding about the draft allow row x, or about the deny row d of the version in force.
func (l *lint) verdict(r result, w *wit, x, d *crow) {
	code := map[result]string{hit: "widens", done: "may_widen", out: "incomplete"}[r]
	f := finding{Code: code, Severity: severityOf[code], Resource: l.name}
	switch {
	case x != nil:
		f.Table, f.Pointer, f.Rows, f.New = x.t.Key, x.ptr, []string{x.key()}, x.key()
		f.Detail = "no row of the version in force admits all this allow row admits"
	default:
		f.Table, f.Rows, f.Old = d.t.Key, []string{d.key()}, d.key()
		f.Detail = "no deny row of this version refuses all this deny row of the version in force refuses"
	}
	if w != nil {
		f.Witness = w.out()
	}
	l.findings = append(l.findings, f)
}
