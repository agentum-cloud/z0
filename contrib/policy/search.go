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
func newBase(sets []*ruleSet, charge func(int)) *baseGrid {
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
			if id == "$request|anonymous" {
				cc.kind = "bool"
			}
			byID[id] = &gkey{id: id, cc: cc}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		k := byID[id]
		var alts []any
		if (k.cc.Source != srcRecord || !sets[0].res.Fields[k.cc.Field].Required) && id != "$request|action" {
			alts = append(alts, nil)
		}
		alts = append(alts, pool[id]...)
		alts = append(alts, domainValues(k.cc)...)
		alts = append(alts, fresh(k.cc))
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
	if len(cc.domain) == 0 || len(cc.domain) > 12 {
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

// fresh is a value no cell names, for a column that has no closed domain.
func fresh(cc col) any {
	switch {
	case len(cc.domain) > 0:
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
	guide [][]any
	tied  []string
	dims  []int
}

func (b *baseGrid) forGuides(guides []*crow) *grid {
	g := &grid{b: b, guide: make([][]any, len(b.keys))}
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
		n := len(g.guide[i]) + len(b.keys[i].base)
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
	return g.b.keys[i].base[j-len(g.guide[i])]
}

func (g *grid) build(idx []int) *wit {
	w := &wit{rec: map[string]any{}, at: fixedAt, exs: map[string]bool{}}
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
		case "$request|at":
			if t := instant(v); !t.IsZero() {
				w.at = t
			}
		case "$actor|id":
			w.actor = s
		case "$actor|direct": // false: the actor acts through an agent (true, and no actor, leave the chain empty)
			if b, ok := v.(bool); ok && !b {
				w.via = "agent"
			}
		default:
			if k.cc.Source == srcRecord {
				w.rec[k.cc.Field] = v
			}
		}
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
