// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The two things a save says of a reference to a step that may not have run ([skipped]).
const (
	// FaultStepNeverRan refuses a reference to a step that surely did not run whenever the step that reads it runs.
	FaultStepNeverRan = "step_never_ran"
	// WarnStepMayBeSkipped is any other reference to a step whose condition the reader does not have too.
	WarnStepMayBeSkipped = "step_may_be_skipped"
)

// maxSkippedWarnings is the most of them one save gives: a list of them all could pass the bytes of a JSON field.
const maxSkippedWarnings = 100

// guard is what is TRUE when a step is decided to run.
type guard struct {
	// holds has its `when` and every member of an all in it, by the canonical JSON of each (sameKey); the value is false for one that reads `now`,
	// which another step judges at another instant.
	holds map[string]bool
	// parts are those of holds that are no all: when each is TRUE, so is the `when`.
	parts []string
}

// with is g and the condition n.
func (g guard) with(n *condition.Node) guard {
	g = guard{holds: maps.Clone(g.holds), parts: slices.Clone(g.parts)}
	if g.holds == nil {
		g.holds = map[string]bool{}
	}
	if n != nil {
		g.add(n)
	}
	return g
}

func (g *guard) add(n *condition.Node) {
	still := true
	n.EachValue(func(v *condition.Value) { still = still && v.Kind != condition.Now })
	k := sameKey(n)
	g.holds[k] = still
	if n.Op != model.All {
		g.parts = append(g.parts, k)
		return
	}
	for i := range n.Subs {
		g.add(&n.Subs[i])
	}
}

// denies says h holds the not of something g holds, neither of which reads `now`: where h is TRUE g is FALSE, for every step that the two read has
// ended before either of them is judged.
func (g guard) denies(h guard) bool {
	for k, still := range g.holds {
		if still && h.holds[`{"not":`+k+`}`] {
			return true
		}
	}
	return false
}

// has says that where g is TRUE h was: g holds every part of h, and none reads `now`.
func (g guard) has(h guard) bool {
	return !slices.ContainsFunc(h.parts, func(k string) bool { return !g.holds[k] })
}

// sameKey is the canonical JSON of a condition, its numbers by their value (1, 1.0 and 1e0 are one), so that two conditions have one key only when they
// are written the same. Two that mean the same and are written in two ways (ne for not eq) have two.
func sameKey(n *condition.Node) string {
	b, _ := json.Marshal(n) // a parsed condition marshals
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	var x any
	_ = dec.Decode(&x)
	b, _ = json.Marshal(numbersByValue(x))
	return string(b)
}

func numbersByValue(x any) any {
	switch t := x.(type) {
	case json.Number:
		if c, ok := versionlife.CanonNumber(t.String()); ok {
			return json.Number(c)
		}
	case []any:
		for i := range t {
			t[i] = numbersByValue(t[i])
		}
	case map[string]any:
		for k := range t {
			t[k] = numbersByValue(t[k])
		}
	}
	return x
}

// needed adds to out the pointers of the references of n, at the pointer at, without which n is never TRUE: those of an atom that is n or a member of an all
// in it, where the atom is undetermined when the step it reads was skipped. An `in` or a `has` may be decided by another value of its list or by an empty set,
// so there the tested field alone counts.
func needed(n *condition.Node, at string, out map[string]bool) {
	switch n.Op {
	case model.All:
		for i := range n.Subs {
			needed(&n.Subs[i], at+"/all/"+strconv.Itoa(i), out)
		}
		return
	case model.Any, model.Not:
		return
	}
	member := slices.Contains([]model.Cmp{model.In, model.NotIn, "has", "lacks"}, n.Op)
	n.Reads(at, func(r condition.ReadSite) {
		if !member || r.Tested {
			out[r.Pointer] = true
		}
	})
}

// skipped visits each reference of the definition def to another step, one before it, that may have been skipped: the pointer of the reference, the step it
// reads, and whether that step surely did not run whenever the step that reads it does. It is sure when the two conditions have a `c` and a `not c`, and the
// reference stands where the run needs its value: in what is sent, waited for, listed or undone, or in `when` where it is never TRUE without it (needed). A
// step of the body of an each runs under the condition of the each too. A step that cannot be read (a fault of its own) is passed over, and so is what is past
// the limits of a definition or in an each in an each, which the check refuses: def may be any JSON.
// Law: FlowSteps.uncomputable_value_is_incident
func skipped(def any, visit func(at, step string, never bool)) {
	top, _ := def.(map[string]any)
	before := map[string]guard{}
	var walk func(at string, steps any, outer guard, body bool)
	walk = func(at string, steps any, outer guard, body bool) {
		list, limit := anyList(steps), maxSteps
		if body {
			limit = maxEachSteps
		}
		var here []string
		for i, x := range list[:min(len(list), limit)] {
			o, _ := x.(map[string]any)
			alone := maps.Clone(o) // the step without its body, which is walked below
			delete(alone, "steps")
			s, err := stepOf(i, alone)
			if err != nil {
				continue
			}
			p := at + "/" + strconv.Itoa(i)
			g := outer.with(s.When)
			sure := map[string]bool{}
			if s.When != nil {
				needed(s.When, "/when", sure)
			}
			_ = s.reads(func(r condition.ReadSite) { // a malformed reference is a fault of the check
				id, _, isStep := strings.Cut(strings.TrimPrefix(r.Name, "$steps."), ".")
				src, known := before[id]
				if !isStep || !strings.HasPrefix(r.Name, "$steps.") || !known || g.has(src) {
					return
				}
				value := !strings.HasPrefix(r.Pointer, "/when") && !strings.HasPrefix(r.Pointer, "/end")
				visit(p+r.Pointer, id, (value || sure[r.Pointer]) && (src.denies(g) || g.denies(src)))
			})
			if s.Each != nil && !body {
				walk(p+"/steps", o["steps"], g, true)
			}
			before[s.ID], here = g, append(here, s.ID)
		}
		if body { // the steps of a body are read in the body alone
			for _, id := range here {
				delete(before, id)
			}
		}
	}
	walk(base+"/steps", top["steps"], guard{}, false)
}

// maySkip are the warnings of the references of def to a step that may be skipped, in the order of the steps.
func maySkip(def any) (out []any) {
	skipped(def, func(at, step string, _ bool) {
		if len(out) < maxSkippedWarnings {
			out = append(out, map[string]any{"code": WarnStepMayBeSkipped, "field": at, "detail": "this step may be skipped: where the `when` of " + step +
				" is false it has no output, and the run stops here as an incident, or its undoing does where what undoes the step reads it. Give this step the condition of " + step + " too, or read it where it ran"})
		}
	})
	return out
}
