// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// The search for a witness is a walk over candidate requests built from the values the cells name (never from a record). Every step of the
// work is charged to one budget of the check of the resource: building the columns, each candidate, each row judged on it.

// maxAlts bounds the values tried for one column.
const maxAlts = 128

// maxDomain is the largest closed domain whose every value is tried on a column.
const maxDomain = 12

type gkey struct {
	id   string
	cc   col
	base []any // NULL (unless the column cannot be NULL), every value any cell names, a value none names
}

// baseGrid is what every search of a resource shares, built once: the columns and the values to try on each.
type baseGrid struct {
	keys      []*gkey
	index     map[string]int
	wsN       int
	chg       [][]string
	exf       []string
	truncated bool
}

// signedIn puts the request that is not anonymous before the visitor on the column of the anonymous: the search for a widening reaches the
// requests of the callers sooner, the lint reports a visitor first.
func (b *baseGrid) signedIn() {
	if i, ok := b.index["$request|anonymous"]; ok {
		slices.SortStableFunc(b.keys[i].base, func(x, y any) int { return cmpBool(y == true, x == true) })
	}
}

func altKey(x any) string { return fmt.Sprintf("%T|%v", x, x) }

func dedupe(xs []any) []any {
	seen := make(map[string]bool, len(xs))
	out := xs[:0:0]
	for _, x := range xs {
		if k := altKey(x); !seen[k] {
			seen[k] = true
			out = append(out, x)
		}
	}
	return out
}

// newBase builds the columns of the rule sets, in a fixed order (by id, the actor last: it moves fastest). charge is told what it cost.
func newBase(sets []*ruleSet, scopes []string, charge func(int)) *baseGrid {
	b := &baseGrid{wsN: 1, index: map[string]int{}}
	byID := map[string]*gkey{}
	pool := map[string][]any{}
	var fields []string
	for _, s := range sets {
		for _, x := range s.all {
			if x.r.HasFields {
				fields = append(fields, x.r.Fields...)
			}
			for _, c := range x.cells {
				switch {
				case c.cc.Source == srcExists:
					if !slices.Contains(b.exf, c.cc.Field) {
						b.exf = append(b.exf, c.cc.Field)
					}
					continue
				case c.cc.kind == "writers":
					b.wsN = 3
					continue
				}
				if byID[c.id] == nil {
					byID[c.id] = &gkey{id: c.id, cc: c.cc}
				}
				pool[c.id] = append(pool[c.id], c.samples()...)
			}
		}
	}
	for _, id := range []string{"$request|action", "$request|kind", "$request|anonymous", "$actor|id"} {
		if byID[id] == nil {
			cc := col{Column: Column{Source: strings.Split(id, "|")[0], Field: strings.Split(id, "|")[1]}, kind: "string"}
			if id == "$request|anonymous" || id == "$request|kind" { // no cell reads it: a request still carries one of the kinds, and is or is not anonymous
				cc, _ = resolve(sets[0].res, cc.Column)
			}
			byID[id] = &gkey{id: id, cc: cc}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		k := byID[id]
		if k.cc.kind == kindSet {
			pool[id] = append(pool[id], setAlts(pool[id], id == "$request|scopes", scopes)...)
		}
		var alts []any
		nullable := (k.cc.Source != srcRecord || !sets[0].res.Fields[k.cc.Field].Required) && id != "$request|action" && id != "$request|anonymous"
		if nullable {
			alts = append(alts, nil)
		}
		alts = append(alts, pool[id]...)
		alts = append(alts, domainValues(k.cc)...)
		if f := unnamed(k.cc, pool[id]); f != nil || nullable {
			alts = append(alts, f)
		}
		k.base = dedupe(alts)
		if len(k.base) > maxAlts {
			k.base, b.truncated = k.base[:maxAlts], true
		}
		charge(len(alts))
		b.keys = append(b.keys, k)
	}
	slices.SortStableFunc(b.keys, func(x, y *gkey) int { return cmpBool(y.id == "$actor|id", x.id == "$actor|id") })
	for i, k := range b.keys {
		b.index[k.id] = i
	}
	b.chg = [][]string{nil}
	slices.Sort(fields)
	for _, f := range slices.Compact(fields) {
		b.chg = append(b.chg, []string{f})
	}
	slices.Sort(b.exf)
	return b
}

// samples are the values a cell names; the offsets of the instant of the request name the instants round the request's.
func (c ccell) samples() []any {
	if c.cc.kind == kindSet {
		var out []any
		for _, v := range c.c.Vals {
			if s, ok := v.Lit.(string); ok {
				out = append(out, []string{s})
			}
		}
		return out
	}
	if c.plain {
		return c.set.samples(c.cc)
	}
	var out []any
	for _, v := range c.c.Vals {
		if v.Now != "" {
			if d, err := time.ParseDuration(v.Now); err == nil {
				for _, e := range []time.Duration{-time.Second, 0, time.Second} {
					out = append(out, fixedAt.Add(d+e).Format(time.RFC3339Nano))
				}
			}
		}
	}
	return out
}

func domainValues(cc col) []any {
	if len(cc.domain) == 0 || len(cc.domain) > maxDomain {
		return nil
	}
	var out []any
	for _, d := range cc.domain {
		if !isAction(cc) || d != "read" {
			out = append(out, typed(cc.kind, d))
		}
	}
	return out
}

// maxSubsetNamed is the most scopes named on a column whose every subset is tried (2^4 sets); beyond it the scopes named are tried one at a
// time and all together.
const maxSubsetNamed = 4

// setAlts are the sets tried on a set column besides NULL: the empty set, the sets of one value the cells name (the singletons are in
// named), the sets of several of them (every subset when few are named, else all together) and, for the scopes, every scope the catalogue
// knows. The chain of an actor holds one agent, so a column of the chain takes the singletons only.
func setAlts(named []any, scopes bool, all []string) []any {
	out := []any{[]string{}}
	if !scopes {
		return out
	}
	var vals []string
	for _, v := range named {
		vals = append(vals, v.([]string)...)
	}
	slices.Sort(vals)
	vals = slices.Compact(vals)
	if len(vals) <= maxSubsetNamed {
		for mask := 1; mask < 1<<len(vals); mask++ {
			var sub []string
			for i, v := range vals {
				if mask>>i&1 == 1 {
					sub = append(sub, v)
				}
			}
			if len(sub) > 1 {
				out = append(out, sub)
			}
		}
	} else {
		out = append(out, vals)
	}
	if len(all) > 1 {
		out = append(out, slices.Clone(all))
	}
	return out
}

// unnamed is fresh, made different from every value the cells name (a column of strings is judged by equal values only).
func unnamed(cc col, named []any) any {
	f := fresh(cc)
	if s, ok := f.(string); ok && cc.kind == "string" {
		for slices.ContainsFunc(named, func(v any) bool { return v == f }) {
			s += "_"
			f = s
		}
	}
	return f
}

// fresh is a value no cell names, for a column that has no closed domain.
func fresh(cc col) any {
	switch {
	case len(cc.domain) > 0, cc.kind == kindSet:
		return nil
	case cc.kind == "int" || cc.kind == "decimal":
		return "7777"
	case cc.kind == "time":
		return fixedAt.Format(time.RFC3339Nano)
	case cc.kind == "bool":
		return true
	}
	return "x-other"
}

// A grid is the candidates of one search: the shared columns, with the values the guide rows name tried first. The record fields a guide
// compares with $actor.id are not columns of their own: the witness copies the actor into them.
type grid struct {
	b     *baseGrid
	guide [][]any // the values the guide rows name, tried first
	rest  [][]any // the values of the columns the guide rows do not name
	tied  []string
	dims  []int
}

func (b *baseGrid) forGuides(guides []*crow) *grid {
	g := &grid{b: b, guide: make([][]any, len(b.keys)), rest: make([][]any, len(b.keys))}
	for _, x := range guides {
		for _, c := range x.cells {
			if i, ok := b.index[c.id]; ok {
				g.guide[i] = append(g.guide[i], c.samples()...)
			}
			for _, v := range c.c.Vals {
				if c.cc.Source == srcRecord && v.Ref == "$actor.id" && !slices.Contains(g.tied, c.cc.Field) {
					g.tied = append(g.tied, c.cc.Field)
				}
			}
		}
	}
	for i := range g.guide {
		g.guide[i] = dedupe(g.guide[i])
		seen := map[string]bool{}
		for _, v := range g.guide[i] {
			seen[altKey(v)] = true
		}
		for _, v := range b.keys[i].base {
			if !seen[altKey(v)] {
				g.rest[i] = append(g.rest[i], v)
			}
		}
		n := len(g.guide[i]) + len(g.rest[i])
		if slices.Contains(g.tied, b.keys[i].cc.Field) && b.keys[i].cc.Source == srcRecord {
			n = 1
		}
		g.dims = append(g.dims, n)
	}
	g.dims = append(g.dims, b.wsN, len(b.chg), 1<<len(b.exf))
	return g
}

type result int

const (
	hit result = iota
	done
	out
)

// walk tries the candidates in a fixed order (the last dimension moves fastest: the writers, the fields changed, the exists answers, inside
// the values of the columns) until test says yes, the grid is exhausted, or the budget is. A candidate that is no request a caller can
// send costs one step and is not tested; one that is costs one for each row judged on it. Nothing here allocates past the candidate.
func (g *grid) walk(l *lint, rows int, test func(*wit) bool) (*wit, result) {
	if !l.spend(len(g.dims)) {
		return nil, out
	}
	idx := make([]int, len(g.dims))
	for {
		w := g.build(idx)
		cost := 1
		if w.possible() {
			cost += rows
		}
		if !l.spend(cost) {
			return nil, out
		}
		if cost > 1 && test(w) {
			return w, hit
		}
		i := len(idx) - 1
		for ; i >= 0; i-- {
			if idx[i]++; idx[i] < g.dims[i] {
				break
			}
			idx[i] = 0
		}
		if i < 0 {
			return nil, done
		}
	}
}

func (g *grid) alt(i, j int) any {
	if n := len(g.guide[i]); j < n {
		return g.guide[i][j]
	}
	return g.rest[i][j-len(g.guide[i])]
}

func (g *grid) build(idx []int) *wit {
	w := &wit{rec: map[string]any{}, at: fixedAt, exs: map[string]bool{}}
	held := false // a column of the token gives a value: the request holds a token
	for i, k := range g.b.keys {
		v := g.alt(i, idx[i])
		s, _ := v.(string)
		switch k.id {
		case "$request|action":
			w.action = s
		case "$request|kind":
			w.kind = s
		case "$request|anonymous":
			w.anonymous, _ = v.(bool)
		case "$request|internal":
			w.internal, _ = v.(bool)
		case "$request|handler": // only a request through a handler's api names one: the candidate is an internal request
			w.handler = s
		case "$request|at":
			if t := instant(v); !t.IsZero() {
				w.at = t
			}
		case "$actor|id":
			w.actor = s
		case "$actor|direct": // false: the actor acts through an agent (true, and no actor, leave the chain empty)
			if b, ok := v.(bool); ok && !b && w.via == "" {
				w.via = "agent"
			}
		case "$request|token":
			w.token = s
			held = held || s != ""
		case "$request|scopes":
			w.scopes, _ = v.([]string)
			held = held || v != nil
			w.noToken = v == nil // NULL scopes with an actor: it holds no token (the empty set is the alternative that holds one with none)
		case "$actor|via": // a chain holds one agent: the empty set and NULL are the direct actor
			if set, _ := v.([]string); len(set) == 1 {
				w.via = set[0]
			}
		default:
			if k.cc.Source == srcRecord {
				w.rec[k.cc.Field] = v
			}
		}
	}
	w.internal = w.internal || w.handler != "" // a handler is named only by a request through its api
	if w.actor == "" {
		// NULL scopes, or no column of the token: a visitor, or a request with no sign-in, holds no token and has no agent behind. A token
		// value: WithPrincipal given an empty Actor, a token held by no actor, of kind service or unknown, which keeps its token kind,
		// scopes and agent.
		w.tokenOnly = w.kind == "service" || held && w.kind == "" // a service with no actor can only be a Principal's
		if !w.tokenOnly {
			w.token, w.scopes, w.via = "", nil, ""
		}
		w.noToken = false
	}
	if w.noToken {
		w.token = ""
	}
	for _, f := range g.tied {
		if w.actor != "" {
			w.rec[f] = w.actor
		} else {
			w.rec[f] = nil
		}
	}
	n := len(g.b.keys)
	w.writers = 1 // no cell reads the writers: none are recorded
	if g.b.wsN == 3 {
		w.writers = idx[n]
	}
	w.changed = g.b.chg[idx[n+1]]
	for j, f := range g.b.exf {
		w.exs[f] = idx[n+2]>>j&1 == 1
	}
	return w
}
