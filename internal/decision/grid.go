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

// Bounds in FALSE < NULL < TRUE. A fact not asked spans all three.
// An empty id gives NULL on a comparison with a name, even under not.
type bounds struct{ low, high model.Tri }

var openBounds = bounds{model.TriFalse, model.TriTrue}

type atomKey struct {
	atom  *condition.Node
	value any
}

// fixed keeps only facts common to the requests being described. Cache
// comparisons with literals by their one argument, for this grid alone.
// Law: Controls.known_sound
func (p *Plan) fixed(f Facts, n *condition.Node, cache map[atomKey]bounds) bounds {
	if n == nil {
		return bounds{model.TriTrue, model.TriTrue}
	}
	switch n.Op {
	case model.Not:
		b := p.fixed(f, &n.Subs[0], cache)
		return bounds{model.TriTrue - b.high, model.TriTrue - b.low}
	case model.All, model.Any:
		b := p.fixed(f, &n.Subs[0], cache)
		for i := 1; i < len(n.Subs); i++ {
			if n.Op == model.All && b.high == model.TriFalse || n.Op == model.Any && b.low == model.TriTrue {
				break
			}
			x := p.fixed(f, &n.Subs[i], cache)
			if n.Op == model.All {
				b = bounds{min(b.low, x.low), min(b.high, x.high)}
			} else {
				b = bounds{max(b.low, x.low), max(b.high, x.high)}
			}
		}
		return b
	}
	value, ok := f.stable(n.Field)
	if !ok {
		return openBounds
	}
	for _, x := range n.Vals {
		switch x.Kind {
		case condition.Ref:
			if _, ok := f.stable(x.RefText()); !ok {
				return openBounds
			}
			cache = nil
		case condition.Literal, condition.Nil:
		default:
			return openBounds
		}
	}
	key := atomKey{n, value}
	if b, ok := cache[key]; ok {
		return b
	}
	v, ok := p.known(f, *n)
	if !ok {
		return openBounds
	}
	b := bounds{v, v}
	if cache != nil {
		cache[key] = b
	}
	return b
}

// Law: Untouched.defaulted_fact_breaks
func (f Facts) stable(name string) (any, bool) {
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
		return f.handler, f.handler != ""
	case "$request.token":
		return f.token, f.token != ""
	}
	return nil, false
}

type possibleRows struct{ allows, denies []match }

// Law: Untouched.untouched_where_empty
func (p *Plan) matchesFor(f Facts, cache map[atomKey]bounds) (out possibleRows) {
	for i := range p.rows {
		r := &p.rows[i]
		if f.anonymous && r.then.Effect == allow && !r.anonymous {
			continue
		}
		b := p.fixed(f, r.when, cache)
		if r.then.Effect == deny {
			if b.high != model.TriFalse {
				out.denies = append(out.denies, match{row: r, always: b.low != model.TriFalse})
			}
		} else if b.high == model.TriTrue {
			out.allows = append(out.allows, match{row: r, always: b.low == model.TriTrue})
		}
	}
	return out
}

// Ask the names in both whole tables, including unchanged rows. The
// stranger must differ from every name, even a fact used as a name.
// Law: Untouched.one_stranger_is_enough
func callers(plans ...*Plan) ([]string, bool) {
	names := map[string]bool{}
	valid := true
	for _, p := range plans {
		if p == nil || p.Closed != "" {
			return nil, false
		}
		check := func(x *condition.Value) {
			if x.Kind == condition.Ref && x.RefText() == "$actor.id" {
				valid = false
			}
		}
		if len(p.rows) > 0 {
			for _, in := range p.rows[0].inputs {
				in.Value.Each(check)
			}
		}
		for _, r := range p.rows {
			if r.when == nil {
				continue
			}
			r.when.EachValue(check)
			r.when.Atoms(func(n *condition.Node) {
				if n.Field != "$actor.id" {
					return
				}
				for _, v := range n.Vals {
					if v.Kind == condition.Literal && v.Str && v.Text != "" {
						names[v.Text] = true
					}
					if v.Kind == condition.Ref {
						switch v.RefText() {
						case "$request.action":
							for _, a := range actions(p.res) {
								names[a] = true
							}
						case "$request.kind":
							for _, k := range Kinds {
								names[k] = true
							}
						}
					}
				}
			})
		}
	}
	if !valid || len(names) > 10 {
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

// Law: Untouched.untouched_for_everybody
func (p *Plan) grid(ids []string, visit func(caller, Facts)) {
	ops := actions(p.res)
	for i, id := range append(slices.Clone(ids), "", "") {
		who := "named"
		switch i {
		case len(ids) - 1:
			who = "others"
		case len(ids):
			who = "visitor"
		case len(ids) + 1:
			who = "no_actor"
		}
		for _, owner := range []bool{false, true} {
			if id == "" && owner {
				continue
			}
			for _, kind := range Kinds {
				c := caller{Who: who, Kind: kind, Owner: owner}
				if who == "named" {
					c.Actor = id
				}
				for _, op := range ops {
					visit(c, Facts{actor: id, present: id != "", owner: &owner, kind: kind, anonymous: who == "visitor", action: op})
				}
			}
		}
	}
}

// Law: Untouched.idle_sound
func (p *Plan) idle() []Warning {
	if !slices.ContainsFunc(p.rows, func(r planRow) bool { return r.then.Effect == allow }) {
		return nil
	}
	ids, ok := callers(p)
	if !ok {
		return nil
	}
	// Law: Untouched.idle_for_everybody
	cache := map[atomKey]bounds{}
	cells := []possibleRows{}
	p.grid(ids, func(_ caller, f Facts) { cells = append(cells, p.matchesFor(f, cache)) })
	// Remove one at a time, keeping the first of two identical grants.
	removed := map[*planRow]bool{}
	var warnings []Warning
rows:
	for i := len(p.rows) - 1; i >= 0; i-- {
		r := &p.rows[i]
		if r.then.Effect != allow {
			continue
		}
		by := map[string]bool{}
		for _, cell := range cells {
			if !slices.ContainsFunc(cell.allows, func(m match) bool { return m.row == r }) {
				continue
			}
			// Law: Untouched.idle_where_empty
			blocked := false
			for _, m := range cell.denies {
				if m.always {
					by[m.row.key] = true
					blocked = true
				}
			}
			if !blocked {
				for _, m := range cell.allows {
					if m.row != r && !removed[m.row] && m.always && !m.row.then.HasFields {
						by[m.row.key] = true
						blocked = true
						break
					}
				}
			}
			if !blocked {
				continue rows
			}
		}
		removed[r] = true
		keys := slices.Sorted(maps.Keys(by))
		warnings = append(warnings, Warning{Code: "row_idle", Field: fmt.Sprintf("/rows/%d", i), Detail: "This allow row opens nothing. Check its conditions and the other rows.", By: append([]string{}, keys...)})
	}
	slices.Reverse(warnings)
	return warnings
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
	out := []touch{}
	cache := map[atomKey]bounds{}
	before.grid(ids, func(c caller, f Facts) {
		x, y := before.matchesFor(f, cache), after.matchesFor(f, cache)
		if !slices.ContainsFunc(x.allows, counts) && !slices.ContainsFunc(x.denies, counts) && !slices.ContainsFunc(y.allows, counts) && !slices.ContainsFunc(y.denies, counts) {
			return
		}
		t := touch{caller: c, Before: x.access(nil), After: y.access(nil), Fields: []string{}, Actions: []string{f.action}}
		for _, field := range fields {
			if x.access([]string{field}) != y.access([]string{field}) {
				t.Fields = append(t.Fields, field)
			}
		}
		for i := len(out) - 1; i >= 0 && out[i].caller == c; i-- {
			if out[i].Before == t.Before && out[i].After == t.After && slices.Equal(out[i].Fields, t.Fields) {
				out[i].Actions = append(out[i].Actions, f.action)
				return
			}
		}
		out = append(out, t)
	})
	return out
}
