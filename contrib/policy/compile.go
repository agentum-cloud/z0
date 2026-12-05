// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// A Trace says which rows an answer rests on: the allow and the deny rows the request alone does not rule out.
type Trace struct{ Allow, Deny []string }

// Compiled is a version of the policy turned into one [z0.Rule] per resource it names. It is a value of the version: the version is
// immutable, so is this, and it is kept by the id of the version ([Cache]).
type Compiled struct {
	Rules  map[string]z0.Rule
	Health []string // a line for each closed resource
	plans  map[string]*plan
}

type plan struct {
	res    Resource
	cat    Catalogue
	rows   []planRow
	closed string // why the resource answers Deny to every request
}

// planRow is a row as parsed once: its condition (none: every request), the same decoded, and the inputs of its table.
type planRow struct {
	key    string
	then   Then
	when   *z0.Condition
	tree   any
	inputs []z0.Input
	raw    json.RawMessage // the inputs
}

// Compile turns the tables of doc into the Rule of each resource they name. A resource a row of which names what the running catalogue
// lacks (a resource, an action, a field removed or retyped), or that compiles past the bounds of a scope, is CLOSED: its Rule denies, and the
// Health says why. It reads no head and no store; Compile of the same document and catalogue is the same Rules.
func Compile(doc Document, cat Catalogue) *Compiled {
	c := &Compiled{Rules: map[string]z0.Rule{}, plans: map[string]*plan{}}
	names := map[string][]Table{}
	for _, t := range doc.Tables {
		names[t.Resource] = append(names[t.Resource], t)
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		p := &plan{res: cat[name], cat: cat}
		if err := (Document{Schema: 1, Tables: names[name]}).Validate(cat); err != nil || p.res.Name == "" { // the bounds of a scope are in it
			p.closed = closedReason(err, name)
		} else if err := p.parse(names[name]); err != nil {
			p.closed = name + ": " + err.Error()
		}
		if p.closed != "" {
			c.Health = append(c.Health, "closed: "+p.closed)
		}
		c.plans[name] = p
		c.Rules[name] = c.rule(name)
	}
	return c
}

// Decide answers one request: Deny for a closed resource, else the scope the request leaves open. What reads the request alone ($request, $actor, the
// writers) is judged here, once; what reads the record is the filter of the scope, joined by z0.Unless so that a NULL on a deny cell denies.
func (c *Compiled) Decide(req z0.Request) (z0.Decision, Trace, error) {
	return c.DecideWith(req, Credential{})
}

// DecideWith is [Compiled.Decide] for a request whose token is cr (Decide is the request with no token). The sources of the token and the
// chain are judged here, once, and never reach the store.
func (c *Compiled) DecideWith(req z0.Request, cr Credential) (z0.Decision, Trace, error) {
	p := c.plans[req.Resource]
	if p == nil || p.closed != "" {
		return z0.Deny(), Trace{}, nil
	}
	return p.decide(req, cr)
}

// Governs says whether the version has a table for the resource: a resource it names is ruled by it, one it does not is not.
func (c *Compiled) Governs(resource string) bool { return c.plans[resource] != nil }

func (c *Compiled) rule(name string) z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		req.Resource = name
		d, _, err := c.DecideWith(req, CredentialFrom(ctx))
		return d, err
	}
}

func (p *plan) decide(req z0.Request, cr Credential) (z0.Decision, Trace, error) {
	f, all, ok, tr, err := p.scope(req, cr)
	switch {
	case err != nil || !ok:
		return z0.Deny(), tr, err
	case all:
		return z0.Allow(), tr, nil
	}
	return z0.Allow(f), tr, nil
}

// scope is what decide allows, as a filter: ok is false for a refusal (no row allows, or a deny row fires on the request alone), all for
// every record, else f is what a record must satisfy.
func (p *plan) scope(req z0.Request, cr Credential) (f z0.Filter, all, ok bool, tr Trace, err error) {
	as, ds, changed, tr, err := p.gather(req, cr)
	if err != nil {
		return z0.Filter{}, false, false, tr, err
	}
	allowed, always, ok := permitted(as, changed)
	if !ok {
		tr.Allow = nil // the rows that may match give the fields the write changes to none: no row allows, as Eval says
	}
	if !ok || slices.ContainsFunc(ds, func(m match) bool { return m.always }) {
		return z0.Filter{}, false, false, tr, nil // no row allows; or a deny row fires on the request alone
	}
	if len(ds) == 0 {
		return allowed, always, true, tr, nil
	}
	if always {
		allowed = z0.All()
	}
	denied, _ := union(ds)
	return z0.Unless(allowed, denied), false, true, tr, nil
}

// permitted is what the allow rows that may match give a write that changes the fields changed: a record is allowed when a row without
// a list of fields matches it, or when each changed field is in the list of some row that matches it. ok is false when no record can be.
// ponytail: rows of different lists on different record conditions repeat in the tree; past the bounds of a scope core refuses (closed).
func permitted(as []match, changed []string) (f z0.Filter, always, ok bool) {
	if len(as) == 0 {
		return z0.Filter{}, false, false
	}
	if len(changed) == 0 {
		f, always = union(as)
		return f, always, true
	}
	var alts, perField []z0.Filter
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
			return z0.Filter{}, true, true
		}
		alts = append(alts, one)
	}
	if covered {
		switch len(perField) {
		case 0:
			return z0.Filter{}, true, true
		case 1:
			alts = append(alts, perField[0])
		default:
			alts = append(alts, z0.All(perField...))
		}
	}
	switch len(alts) {
	case 0:
		return z0.Filter{}, false, false
	case 1:
		return alts[0], false, true
	}
	return z0.Any(alts...), false, true
}

// certain walks the condition of a row knowing the request only. An atom the request does not decide counts as holding unless fires is
// asked: a deny row fires for sure only through atoms that are known and not false, an allow row may match unless one is known false or NULL.
func (p *plan) certain(f facts, r planRow, tree any, fires bool) bool {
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
	return v == triTrue || fires && v == triUnknown // a NULL never lets an allow row hold; on a deny row it fires
}

// gather is the allow rows and the deny rows that may hold for the request, each as the filter its record leaves, the fields the write
// changes, and the trace.
func (p *plan) gather(req z0.Request, cr Credential) (as, ds []match, changed []string, tr Trace, err error) {
	if req.At.IsZero() { // the handler sets it on every request; the binder needs an instant of its own
		req.At = time.Now()
	}
	fa := factsOf(req, p.res, cr)
	for i := range p.rows {
		r := &p.rows[i]
		m := match{row: r, always: true}
		if r.when != nil {
			env := withRelated(fa.env(p.res), p.cat, r.raw)
			env.Inputs = r.inputs
			if m.f, err = r.when.Bind(env); err != nil {
				return nil, nil, nil, tr, err
			}
			v, constantly := constant(m.f)
			m.always = constantly && (v == triTrue || v == triUnknown && r.then.Effect == deny)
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
	f      z0.Filter
	always bool
}

// union is the OR of the rows; always is true when one holds for every record.
func union(rows []match) (z0.Filter, bool) {
	var fs []z0.Filter
	for _, m := range rows {
		if m.always {
			return z0.Filter{}, true
		}
		fs = append(fs, m.f)
	}
	if len(fs) == 1 {
		return fs[0], false
	}
	return z0.Any(fs...), false
}

// parse reads the inputs and the conditions of the tables, once.
func (p *plan) parse(tables []Table) error {
	for _, t := range tables {
		var inputs []z0.Input
		if t.Inputs != nil {
			var err error
			if inputs, err = z0.ParseInputs(boundRefs(t.Inputs)); err != nil {
				return err
			}
		}
		for _, r := range t.Rows {
			row := planRow{key: r.Key, then: r.Then, inputs: inputs, raw: t.Inputs, tree: decoded(r.When)}
			if r.When != nil {
				c, err := z0.ParseCondition(boundRefs(r.When))
				if err != nil {
					return err
				}
				row.when = &c
			}
			p.rows = append(p.rows, row)
		}
	}
	return nil
}

// known is an atom the request alone decides, judged: on the action, the kind, the token's kind, anonymous, internal, the handler or the
// actor and its chain, against literals or references that are not NULL. ok is false for another one.
func (p *plan) known(f facts, atom map[string]any) (v tri, ok bool) {
	env := f.env(p.res)
	have := func(ref string) bool {
		slot, name, _ := strings.Cut(strings.TrimPrefix(ref, "$"), ".")
		return (slot == "request" || slot == "actor") && env.Slots[slot].Rec[name] != nil
	}
	field, _ := atom["field"].(string)
	slot, name, _ := strings.Cut(strings.TrimPrefix(field, "$"), ".")
	if !strings.HasPrefix(field, "$") || slot != "actor" && (slot != "request" || !slices.Contains([]string{"action", "kind", "anonymous", "internal", "handler", "token"}, name)) {
		return triUnknown, false
	}
	b, err := json.Marshal(atom)
	if err != nil {
		return triUnknown, false
	}
	b = boundRefs(b)
	bound, _ := decoded(b).(map[string]any)
	_, val := operator(bound)
	refs, computed := refsOf(val)
	if computed || slices.ContainsFunc(refs, func(r string) bool { return !have(r) }) {
		return triUnknown, false
	}
	cond, err := z0.ParseCondition(b)
	if err != nil {
		return triUnknown, false
	}
	fl, err := cond.Bind(env)
	if err != nil {
		return triUnknown, false
	}
	return constant(fl)
}
