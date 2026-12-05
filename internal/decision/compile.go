// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// A Trace says which rows an answer rests on: the allow and the deny rows the request alone does not rule out.
type Trace struct{ Allow, Deny []string }

type Plan struct {
	res    model.Resource
	cat    App
	rows   []planRow
	Closed string // why the resource answers Deny to every request
}

// planRow is a row as parsed once: its condition (none: every request), the same decoded, and the inputs of its table.
type planRow struct {
	key    string
	then   Then
	when   *condition.Node
	tree   any
	inputs []condition.Input
	raw    json.RawMessage // the inputs
}

// Compile turns the checked table t of res into its plan, once. A table core cannot parse gives a CLOSED plan, which the judge denies.
// It reads no head and no store; Compile of the same table and catalogue is the same plan.
func Compile(cat App, res model.Resource, t Table) *Plan {
	p := &Plan{res: res, cat: cat}
	if err := p.parse(t); err != nil {
		p.Closed = res.Name + ": " + err.Error()
	}
	return p
}

// Decide answers one request: the scope the request leaves open. What reads the request alone ($request, $actor, the writers) is judged
// here, once; what reads the record is the filter of the scope, joined by z0.Unless so that a NULL on a deny cell denies.
func (p *Plan) Decide(req model.Request, cr Credential) (model.Decision, Trace, error) {
	f, all, ok, tr, err := p.Scope(req, cr)
	switch {
	case err != nil || !ok:
		return model.Deny(), tr, err
	case all:
		return model.Allow(), tr, nil
	}
	return model.Allow(f), tr, nil
}

// Scope is what decide allows, as a filter: ok is false for a refusal (no row allows, or a deny row fires on the request alone), all for
// every record, else f is what a record must satisfy.
func (p *Plan) Scope(req model.Request, cr Credential) (f model.Cond, all, ok bool, tr Trace, err error) {
	as, ds, changed, tr, err := p.Gather(req, cr)
	if err != nil {
		return model.Cond{}, false, false, tr, err
	}
	allowed, always, ok := permitted(as, changed)
	if !ok {
		tr.Allow = nil // the rows that may match give the fields the write changes to none: no row allows, as Eval says
	}
	if !ok || slices.ContainsFunc(ds, func(m match) bool { return m.always }) {
		return model.Cond{}, false, false, tr, nil // no row allows; or a deny row fires on the request alone
	}
	if len(ds) == 0 {
		return allowed, always, true, tr, nil
	}
	if always {
		allowed = model.CondAll()
	}
	denied, _ := union(ds)
	return model.CondUnless(allowed, denied), false, true, tr, nil
}

// permitted is what the allow rows that may match give a write that changes the fields changed: a record is allowed when a row without
// a list of fields matches it, or when each changed field is in the list of some row that matches it. ok is false when no record can be.
// ponytail: rows of different lists on different record conditions repeat in the tree; past the bounds of a scope core refuses (closed).
func permitted(as []match, changed []string) (f model.Cond, always, ok bool) {
	if len(as) == 0 {
		return model.Cond{}, false, false
	}
	if len(changed) == 0 {
		f, always = union(as)
		return f, always, true
	}
	var alts, perField []model.Cond
	var free []match
	for _, m := range as {
		if !m.row.then.HasFields {
			free = append(free, m)
		}
	}
	covered, seen := true, map[string]bool{}
	for _, name := range changed {
		var by []match
		for _, m := range as {
			if slices.Contains(m.row.then.Fields, name) {
				by = append(by, m)
			}
		}
		if len(by) == 0 {
			covered = false
			break
		}
		if slices.ContainsFunc(by, func(m match) bool { return m.always }) {
			continue
		}
		keys := ""
		for _, m := range by {
			keys += fmt.Sprintf("%p ", m.row)
		}
		if !seen[keys] {
			seen[keys] = true
			one, _ := union(by)
			perField = append(perField, one)
		}
	}
	if len(free) > 0 {
		one, every := union(free)
		if every {
			return model.Cond{}, true, true
		}
		alts = append(alts, one)
	}
	if covered {
		switch len(perField) {
		case 0:
			return model.Cond{}, true, true
		case 1:
			alts = append(alts, perField[0])
		default:
			alts = append(alts, model.CondAll(perField...))
		}
	}
	switch len(alts) {
	case 0:
		return model.Cond{}, false, false
	case 1:
		return alts[0], false, true
	}
	return model.CondAny(alts...), false, true
}

// certain walks the condition of a row knowing the request only. An atom the request does not decide counts as holding unless fires is
// asked: a deny row fires for sure only through atoms that are known and not false, an allow row may match unless one is known false or NULL.
func (p *Plan) certain(f Facts, r planRow, tree any, fires bool) bool {
	if tree == nil {
		return true // no condition
	}
	n, _ := tree.(map[string]any)
	if kids, ok := n["all"].([]any); ok {
		return !slices.ContainsFunc(kids, func(k any) bool { return !p.certain(f, r, k, fires) })
	}
	if kids, ok := n["any"].([]any); ok {
		return slices.ContainsFunc(kids, func(k any) bool { return p.certain(f, r, k, fires) })
	}
	v, known := p.known(f, n)
	if !known {
		return !fires
	}
	return v == model.TriTrue || fires && v == model.TriUnknown // a NULL never lets an allow row hold; on a deny row it fires
}

// Gather is the allow rows and the deny rows that may hold for the request, each as the filter its record leaves, the fields the write
// changes, and the trace.
func (p *Plan) Gather(req model.Request, cr Credential) (as, ds []match, changed []string, tr Trace, err error) {
	if req.At.IsZero() { // the handler sets it on every request; the binder needs an instant of its own
		req.At = time.Now()
	}
	fa := FactsOf(req, cr)
	for i := range p.rows {
		r := &p.rows[i]
		m := match{row: r, always: true}
		if r.when != nil {
			env := withRelated(fa.env(p.res), p.cat, r.raw)
			env.Inputs = r.inputs
			if m.f, err = r.when.Bind(env); err != nil {
				return nil, nil, nil, tr, err
			}
			v, constantly := model.ConstOf(m.f)
			m.always = constantly && (v == model.TriTrue || v == model.TriUnknown && r.then.Effect == deny)
			// never TRUE for this request: a constant that is not always, or an allow row with a NULL or FALSE atom of the request alone
			// (the binder does not fold an all[] that holds a NULL)
			if constantly && !m.always || !constantly && r.then.Effect == allow && !p.certain(fa, *r, r.tree, false) {
				continue
			}
		}
		if r.then.Effect == deny {
			tr.Deny = append(tr.Deny, r.key)
			ds = append(ds, m)
		} else {
			tr.Allow = append(tr.Allow, r.key)
			as = append(as, m)
		}
	}
	sort.Strings(tr.Allow)
	sort.Strings(tr.Deny)
	return as, ds, fa.changed, tr, nil
}

// match is a row that may hold: for every record (always), or for those that satisfy f.
type match struct {
	row    *planRow
	f      model.Cond
	always bool
}

// Filter is what the row holds on: f, or every record when always.
func (m match) Filter() (f model.Cond, always bool) { return m.f, m.always }

// union is the OR of the rows; always is true when one holds for every record.
func union(rows []match) (model.Cond, bool) {
	var fs []model.Cond
	for _, m := range rows {
		if m.always {
			return model.Cond{}, true
		}
		fs = append(fs, m.f)
	}
	if len(fs) == 1 {
		return fs[0], false
	}
	return model.CondAny(fs...), false
}

// parse reads the inputs and the conditions of the table, once.
func (p *Plan) parse(t Table) error {
	var inputs []condition.Input
	if t.Inputs != nil {
		var err error
		if inputs, err = condition.ParseInputs(BoundRefs(t.Inputs)); err != nil {
			return err
		}
	}
	for _, r := range t.Rows {
		row := planRow{key: r.Key, then: r.Then, inputs: inputs, raw: t.Inputs, tree: decoded(r.When)}
		if r.When != nil {
			c, err := condition.ParseNode(BoundRefs(r.When))
			if err != nil {
				return err
			}
			row.when = &c
		}
		p.rows = append(p.rows, row)
	}
	return nil
}

// known is an atom the request alone decides, judged: on the action, the kind, the token's kind, anonymous, internal, the handler or the
// actor and its chain, against literals or references that are not NULL. ok is false for another one.
func (p *Plan) known(f Facts, atom map[string]any) (v model.Tri, ok bool) {
	env := f.env(p.res)
	have := func(ref string) bool {
		slot, name, _ := strings.Cut(strings.TrimPrefix(ref, "$"), ".")
		return (slot == "request" || slot == "actor") && env.Slots[slot].Rec[name] != nil
	}
	field, _ := atom["field"].(string)
	slot, name, _ := strings.Cut(strings.TrimPrefix(field, "$"), ".")
	if !strings.HasPrefix(field, "$") || slot != "actor" && (slot != "request" || !slices.Contains([]string{"action", "kind", "anonymous", "internal", "handler", "token"}, name)) {
		return model.TriUnknown, false
	}
	b, err := json.Marshal(atom)
	if err != nil {
		return model.TriUnknown, false
	}
	b = BoundRefs(b)
	bound, _ := decoded(b).(map[string]any)
	_, val := operator(bound)
	refs, computed := refsOf(val)
	if computed || slices.ContainsFunc(refs, func(r string) bool { return !have(r) }) {
		return model.TriUnknown, false
	}
	cond, err := condition.ParseNode(b)
	if err != nil {
		return model.TriUnknown, false
	}
	fl, err := cond.Bind(env)
	if err != nil {
		return model.TriUnknown, false
	}
	return model.ConstOf(fl)
}
