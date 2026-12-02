// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"math/big"
	"slices"
	"time"
)

// A vset is the set of values a plain cell takes on its column: a finite set of texts (an enum, an action, a kind, a boolean, any text), or,
// on an ordered kind (int, decimal, time), closed intervals of the lattice of the kind (a strict bound is moved one step, so that the
// intervals are exact: x > 1 and x < 2 on an int is the empty set). A cell with a reference (the actor, an offset of the instant), the
// writers cell and an exists cell take no set: only the same cell implies itself.
type vset struct {
	fin  []string // sorted, no repeat
	iv   []ivl    // sorted, disjoint, not adjacent
	step *big.Rat // nil: a finite set of texts
}

// An ivl is a closed interval; a nil end is unbounded.
type ivl struct{ lo, hi *big.Rat }

// stepOf is the gap between two values of an ordered kind: 1 for an int and for the nanosecond of a time, 10^-scale for a decimal.
func stepOf(cc col) *big.Rat {
	switch cc.kind {
	case "int", "time":
		return big.NewRat(1, 1)
	case "decimal":
		return new(big.Rat).SetFrac(big.NewInt(1), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(cc.scale)), nil))
	}
	return nil
}

// latticeVal reads a literal of an ordered column as a number: a time is its nanoseconds.
func latticeVal(cc col, x any) *big.Rat {
	if cc.kind == "time" {
		t := instant(x)
		if t.IsZero() {
			return nil
		}
		return new(big.Rat).SetInt64(t.UnixNano())
	}
	return rat(x)
}

// valueOf is the value of the lattice a record holds, in the Record form (a decimal as its text, an instant in RFC 3339).
func valueOf(cc col, r *big.Rat) any {
	switch cc.kind {
	case "time":
		return time.Unix(0, new(big.Int).Quo(r.Num(), r.Denom()).Int64()).UTC().Format(time.RFC3339Nano)
	case "decimal":
		return r.FloatString(cc.scale)
	}
	return r.FloatString(0)
}

// setOf is the set a cell takes on its column; ok is false for a cell that takes none (see vset).
func setOf(cc col, c Cell) (vset, bool) {
	if c.Op == OpIncludesActor || c.Op == OpExists || cc.kind == "writers" || cc.Source == srcExists {
		return vset{}, false
	}
	for _, v := range c.Vals {
		if v.Ref != "" || v.Now != "" || v.Lit == nil {
			return vset{}, false
		}
	}
	step := stepOf(cc)
	switch c.Op {
	case OpEq, OpIn:
		if step == nil {
			return finSet(literalSet(cc, c.Vals)), true
		}
		var iv []ivl
		for _, v := range c.Vals {
			r := latticeVal(cc, v.Lit)
			if r == nil {
				return vset{}, false
			}
			iv = append(iv, ivl{r, r})
		}
		return ordSet(iv, step), true
	case OpNe, OpNotIn:
		if step != nil || cc.domain == nil {
			return vset{}, false
		}
		return finSet(complement(cc, c.Vals)), true
	}
	if step == nil || len(c.Vals) == 0 {
		return vset{}, false
	}
	a := latticeVal(cc, c.Vals[0].Lit)
	if a == nil {
		return vset{}, false
	}
	switch c.Op {
	case OpLt:
		return ordSet([]ivl{{nil, new(big.Rat).Sub(a, step)}}, step), true
	case OpLte:
		return ordSet([]ivl{{nil, a}}, step), true
	case OpGt:
		return ordSet([]ivl{{new(big.Rat).Add(a, step), nil}}, step), true
	case OpGte:
		return ordSet([]ivl{{a, nil}}, step), true
	case OpBetween:
		if len(c.Vals) != 2 {
			return vset{}, false
		}
		b := latticeVal(cc, c.Vals[1].Lit)
		if b == nil {
			return vset{}, false
		}
		return ordSet([]ivl{{a, b}}, step), true
	}
	return vset{}, false
}

func finSet(vals []string) vset {
	s := slices.Clone(vals)
	slices.Sort(s)
	return vset{fin: slices.Compact(s)}
}

// before says a is less than b, a nil being unbounded below when low is true, above otherwise.
func cmpEnd(a, b *big.Rat, aLow, bLow bool) int {
	switch {
	case a == nil && b == nil:
		return cmpBool(aLow, bLow)
	case a == nil:
		if aLow {
			return -1
		}
		return 1
	case b == nil:
		if bLow {
			return 1
		}
		return -1
	}
	return a.Cmp(b)
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// ordSet sorts and merges the intervals (the empty ones go).
func ordSet(iv []ivl, step *big.Rat) vset {
	var in []ivl
	for _, x := range iv {
		if x.lo == nil || x.hi == nil || x.lo.Cmp(x.hi) <= 0 {
			in = append(in, x)
		}
	}
	slices.SortStableFunc(in, func(a, b ivl) int { return cmpEnd(a.lo, b.lo, true, true) })
	var out []ivl
	for _, x := range in {
		if n := len(out); n > 0 {
			last := &out[n-1]
			if last.hi == nil || x.lo == nil || new(big.Rat).Add(last.hi, step).Cmp(x.lo) >= 0 {
				if cmpEnd(x.hi, last.hi, false, false) > 0 {
					last.hi = x.hi
				}
				continue
			}
		}
		out = append(out, x)
	}
	return vset{iv: out, step: step}
}

// incl says every value of a is a value of b.
func incl(a, b vset) bool {
	if (a.step == nil) != (b.step == nil) {
		return false
	}
	if a.step == nil {
		for _, v := range a.fin {
			if _, ok := slices.BinarySearch(b.fin, v); !ok {
				return false
			}
		}
		return true
	}
	for _, x := range a.iv {
		if !slices.ContainsFunc(b.iv, func(y ivl) bool {
			return cmpEnd(y.lo, x.lo, true, true) <= 0 && cmpEnd(x.hi, y.hi, false, false) <= 0
		}) {
			return false
		}
	}
	return true
}

// overlap says a and b have a value in common.
func overlap(a, b vset) bool {
	if (a.step == nil) != (b.step == nil) {
		return false
	}
	if a.step == nil {
		return slices.ContainsFunc(a.fin, func(v string) bool { _, ok := slices.BinarySearch(b.fin, v); return ok })
	}
	for _, x := range a.iv {
		for _, y := range b.iv {
			if (x.hi == nil || y.lo == nil || x.hi.Cmp(y.lo) >= 0) && (y.hi == nil || x.lo == nil || y.hi.Cmp(x.lo) >= 0) {
				return true
			}
		}
	}
	return false
}

// samples are values of the set a witness may use: every value of a finite set, the ends of each interval and the value just outside
// each (the values a test of the boundary needs). A decimal or an int is a string, never a JSON number: a report holds none.
func (s vset) samples(cc col) []any {
	var out []any
	for _, v := range s.fin {
		out = append(out, typed(cc.kind, v))
	}
	for _, x := range s.iv {
		for _, r := range []*big.Rat{x.lo, x.hi} {
			if r != nil {
				out = append(out, valueOf(cc, r), valueOf(cc, new(big.Rat).Sub(r, s.step)), valueOf(cc, new(big.Rat).Add(r, s.step)))
			}
		}
		if x.lo == nil && x.hi == nil {
			out = append(out, valueOf(cc, new(big.Rat)))
		}
	}
	return out
}

// text is a value of a witness as the report writes it: a string or a boolean, never a JSON number.
func text(x any) any {
	if n, ok := x.(json.Number); ok {
		return n.String()
	}
	return x
}
