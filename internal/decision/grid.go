// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The bounds of the grid, whose cost is its cells times the rows. Past them
// a save is silent and a comparison is null.
const (
	gridNames = 10
	gridRows  = 1000
	idleTold  = 100
)

// Bounds in FALSE < NULL < TRUE. A fact not asked spans all three.
// An empty id gives NULL on a comparison with a name, even under not.
type bounds struct{ low, high model.Tri }

var openBounds = bounds{model.TriFalse, model.TriTrue}

type atomKey struct {
	atom  *condition.Node
	value any
}

// Work is what the questions of one grid share: the comparisons with literals
// by their one argument, and how often one was bound and a row was looked at,
// which a test holds to the rows times the cells.
type work struct {
	cache          map[atomKey]bounds
	bound, visited int
}

func newWork() *work { return &work{cache: map[atomKey]bounds{}} }

// A question is what the requests being described have in common, bound once.
type question struct {
	Facts
	env  condition.Env
	work *work
}

func (f Facts) question(w *work) question { return question{f, f.asking(), w} }

// bounds keeps only facts common to those requests.
// Law: Controls.known_sound
func (q question) bounds(n *condition.Node) bounds {
	if n == nil {
		return bounds{model.TriTrue, model.TriTrue}
	}
	switch n.Op {
	case model.Not:
		b := q.bounds(&n.Subs[0])
		return bounds{model.TriTrue - b.high, model.TriTrue - b.low}
	case model.All, model.Any:
		b := q.bounds(&n.Subs[0])
		for i := 1; i < len(n.Subs); i++ {
			if n.Op == model.All && b.high == model.TriFalse || n.Op == model.Any && b.low == model.TriTrue {
				break
			}
			x := q.bounds(&n.Subs[i])
			if n.Op == model.All {
				b = bounds{min(b.low, x.low), min(b.high, x.high)}
			} else {
				b = bounds{max(b.low, x.low), max(b.high, x.high)}
			}
		}
		return b
	}
	if q.actor == "" && (n.Op == model.Eq || n.Op == model.Ne) && n.Vals[0].Kind == condition.Ref && n.Vals[0].RefText() == "$actor.id" {
		return bounds{model.TriUnknown, model.TriUnknown} // nothing is equal to an id that is not there, nor unequal
	}
	value, ok := q.asked(n.Field)
	if !ok {
		return openBounds
	}
	literal := true
	for _, x := range n.Vals {
		switch x.Kind {
		case condition.Ref:
			if _, ok := q.asked(x.RefText()); !ok {
				return openBounds
			}
			literal = false
		case condition.Literal, condition.Nil:
		default:
			return openBounds
		}
	}
	key := atomKey{n, value}
	if b, ok := q.work.cache[key]; ok {
		return b
	}
	q.work.bound++
	v, ok := known(q.env, *n)
	if !ok {
		return openBounds
	}
	b := bounds{v, v}
	if literal {
		q.work.cache[key] = b
	}
	return b
}

// asked gives a fact that holds for every request being described.
// Law: Untouched.defaulted_fact_breaks
func (f Facts) asked(name string) (any, bool) {
	if slices.Contains(f.unasked, name) {
		return nil, false
	}
	switch name {
	case "$actor.id":
		return f.actor, true
	case "$actor.present":
		return f.present, true
	case "$actor.owner":
		if !f.present {
			return false, true
		}
		if f.owner != nil {
			return *f.owner, true
		}
	case "$request.kind":
		return f.kind, true
	case "$request.action":
		return f.action, true
	case "$request.anonymous":
		return f.anonymous, true
	case "$request.handler":
		return f.handler, true
	case "$request.token":
		return f.token, true
	}
	return nil, false
}

// counting visits the rows that may count, by their index, and says of each
// whether it counts whatever the record.
// Law: Untouched.untouched_where_empty
func (p *Plan) counting(q question, visit func(i int, sure bool)) {
	q.work.visited += len(p.rows)
	for i := range p.rows {
		r := &p.rows[i]
		if q.anonymous && r.then.Effect == allow && !r.anonymous {
			continue
		}
		b := q.bounds(r.when)
		if r.then.Effect == deny {
			if b.high != model.TriFalse {
				visit(i, b.low != model.TriFalse)
			}
		} else if b.high == model.TriTrue {
			visit(i, b.low == model.TriTrue)
		}
	}
}

type possibleRows struct{ allows, denies []match }

func (p *Plan) possible(q question) (out possibleRows) {
	p.counting(q, func(i int, sure bool) {
		m := match{row: &p.rows[i], always: sure}
		if m.row.then.Effect == deny {
			out.denies = append(out.denies, m)
		} else {
			out.allows = append(out.allows, m)
		}
	})
	return out
}

// Ask the names in both whole tables, including unchanged rows. The
// stranger must differ from every name, even a fact used as a name. An id
// beside a field of the record stays open for everybody. One beside another
// fact that is asked cannot be told by names.
// Law: Untouched.one_stranger_is_enough
func callers(plans ...*Plan) ([]string, bool) {
	names := map[string]bool{}
	told := true
	add := func(more []string) {
		for _, name := range more {
			names[name] = true
		}
	}
	for _, p := range plans {
		if p == nil || p.Closed != "" || len(p.rows) > gridRows {
			return nil, false
		}
		for i := range p.rows {
			if p.rows[i].when == nil {
				continue
			}
			p.rows[i].when.Atoms(func(n *condition.Node) {
				isID := n.Field == "$actor.id"
				if !isID && n.Field != "$request.kind" && n.Field != "$request.action" {
					return
				}
				for _, v := range n.Vals {
					switch {
					case v.Kind == condition.Ref && v.RefText() == "$actor.id":
						told = false
					case !isID:
					case v.Kind == condition.Ref && v.RefText() == "$request.action":
						add(actions(p.res))
					case v.Kind == condition.Ref && v.RefText() == "$request.kind":
						add(Kinds)
					case v.Kind == condition.Literal && v.Str && v.Text != "":
						names[v.Text] = true
					}
				}
			})
		}
	}
	if !told || len(names) > gridNames {
		return nil, false
	}
	other := "other"
	for names[other] {
		other += "s"
	}
	return append(slices.Sorted(maps.Keys(names)), other), true
}

type caller struct {
	Who   string `json:"who"`
	Actor string `json:"actor,omitempty"`
	Owner bool   `json:"owner"`
	Kind  string `json:"kind"`
}

// A request with no id has no kind either.
// Law: Untouched.untouched_for_everybody
func (p *Plan) grid(w *work, ids []string, visit func(caller, question)) {
	ops := actions(p.res)
	ask := func(c caller, id string) {
		for _, op := range ops {
			visit(c, Facts{actor: id, present: id != "", owner: &c.Owner, kind: c.Kind, anonymous: c.Who == "visitor", action: op,
				unasked: []string{"$request.handler", "$request.token"}}.question(w))
		}
	}
	for i, id := range ids {
		for _, owner := range []bool{false, true} {
			for _, kind := range Kinds {
				if i == len(ids)-1 {
					ask(caller{Who: "others", Owner: owner, Kind: kind}, id)
				} else {
					ask(caller{Who: "named", Actor: id, Owner: owner, Kind: kind}, id)
				}
			}
		}
	}
	ask(caller{Who: "visitor", Kind: kindUnknown}, "")
	ask(caller{Who: "no_actor", Kind: kindUnknown}, "")
}

// idle warns of the allow rows that can go, one at a time from the last, so
// the first of two equal rows is kept.
// Law: Untouched.idle_sound
func (p *Plan) idle(w *work) (warnings []Warning) {
	ids, ok := callers(p)
	if !ok {
		return nil
	}
	// Of each cell, a row that refuses whatever the record, and two that give
	// every field whatever the record: the first, and the last one kept. -1 is none.
	type cell struct{ refuses, first, kept int }
	// Where an allow row may count, and whether it covers the others there.
	type place struct {
		cell   int
		covers bool
	}
	var cells []cell
	places := make([][]place, len(p.rows))
	// Law: Untouched.idle_for_everybody
	p.grid(w, ids, func(_ caller, q question) {
		c := cell{-1, -1, -1}
		p.counting(q, func(i int, sure bool) {
			then := p.rows[i].then
			if then.Effect == deny {
				if sure && c.refuses < 0 {
					c.refuses = i
				}
				return
			}
			covers := sure && !then.HasFields
			if covers && c.first < 0 {
				c.first = i
			}
			places[i] = append(places[i], place{len(cells), covers})
		})
		cells = append(cells, c)
	})
	for i := len(p.rows) - 1; i >= 0; i-- {
		if p.rows[i].then.Effect == deny {
			continue
		}
		by := map[int]bool{}
		// Law: Untouched.idle_where_empty
		opens := slices.ContainsFunc(places[i], func(at place) bool {
			w.visited++
			switch c := cells[at.cell]; {
			case c.refuses >= 0:
				by[c.refuses] = true
			case c.kept >= 0:
				by[c.kept] = true
			case c.first >= 0 && c.first < i:
				by[c.first] = true
			default:
				return true
			}
			return false
		})
		if opens {
			w.visited += len(places[i])
			for _, at := range places[i] {
				if at.covers {
					cells[at.cell].kept = i
				}
			}
			continue
		}
		keys := []string{}
		for _, row := range slices.Sorted(maps.Keys(by)) {
			keys = append(keys, p.rows[row].key)
		}
		warnings = append(warnings, Warning{Code: "row_idle", Field: fmt.Sprintf("/rows/%d", i), Detail: "This allow row opens nothing. Check its conditions and the other rows.", By: keys})
	}
	slices.Reverse(warnings)
	return warnings[:min(len(warnings), idleTold)]
}

type touch struct {
	caller
	Actions []string `json:"actions"`
	Before  string   `json:"before"`
	After   string   `json:"after"`
	Fields  []string `json:"fields"`
}

// Reuse the bounded expansion of input references. Keys and positions
// explain a refusal but do not affect admission.
// Law: Untouched.untouched_sound
func (p *Plan) rowKeys() map[*planRow]string {
	keys := map[*planRow]string{}
	c := readCounter{computed: map[string]readCount{}, compareRows: true}
	if len(p.rows) > 0 {
		for _, in := range p.rows[0].inputs {
			c.computed[in.Name] = c.value(in.Value)
		}
	}
	for i := range p.rows {
		r := &p.rows[i]
		when := ""
		if r.when != nil {
			when = c.node(*r.when).key
		}
		fields := slices.Clone(r.then.Fields)
		slices.Sort(fields)
		keys[r] = fmt.Sprintf("%s|%t|%q|%s", r.then.Effect, r.anonymous, fields, when)
	}
	return keys
}

// touched leaves out what is refused before and after, and what is allowed
// before and after with every field alike. The fields of an entry are those
// that the answer after is true of, where it is another word and not true of
// all. Beside one word twice they are those whose own answer may differ.
func touched(before, after *Plan, fields []string) []touch {
	ids, ok := callers(before, after)
	if !ok {
		return nil
	}
	a, b := before.rowKeys(), after.rowKeys()
	changed := map[*planRow]bool{}
	mark := func(left, right map[*planRow]string) {
		kept := map[string]bool{}
		for _, key := range right {
			kept[key] = true
		}
		for row, key := range left {
			changed[row] = !kept[key]
		}
	}
	mark(a, b)
	mark(b, a)
	counts := func(m match) bool { return changed[m.row] }
	limits := func(m match) bool { return m.row.then.HasFields }
	out := []touch{}
	before.grid(newWork(), ids, func(c caller, q question) {
		x, y := before.possible(q), after.possible(q)
		if !slices.ContainsFunc(x.allows, counts) && !slices.ContainsFunc(x.denies, counts) && !slices.ContainsFunc(y.allows, counts) && !slices.ContainsFunc(y.denies, counts) {
			return
		}
		t := touch{caller: c, Before: x.access(nil), After: y.access(nil), Fields: []string{}, Actions: []string{q.action}}
		if slices.ContainsFunc(x.allows, limits) || slices.ContainsFunc(y.allows, limits) {
			for _, field := range fields {
				was, is := x.access([]string{field}), y.access([]string{field})
				differs := is == t.After
				if t.Before == t.After {
					// Beside "allowed" a field that is open on both sides may have changed too, by a row that gives it.
					differs = was != is || was == uncertain && t.Before == certainYes &&
						(slices.ContainsFunc(givers(x.allows, field), counts) || slices.ContainsFunc(givers(y.allows, field), counts))
				}
				if differs {
					t.Fields = append(t.Fields, field)
				}
			}
			if t.Before != t.After && len(t.Fields) == len(fields) {
				t.Fields = []string{}
			}
		}
		if t.Before == t.After && (t.Before == certainNo || t.Before == certainYes && len(t.Fields) == 0) {
			return
		}
		for i := len(out) - 1; i >= 0 && out[i].caller == c; i-- {
			if out[i].Before == t.Before && out[i].After == t.After && slices.Equal(out[i].Fields, t.Fields) {
				out[i].Actions = append(out[i].Actions, q.action)
				return
			}
		}
		out = append(out, t)
	})
	return out
}
