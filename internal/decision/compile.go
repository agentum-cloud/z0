// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"slices"
	"sort"
	"strings"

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

// planRow is a row as parsed once: its condition (none: every request) and the inputs of its table.
type planRow struct {
	key       string
	then      Then
	when      *condition.Node
	inputs    []condition.Input
	generated bool // the row the compiler added ([App.withPartition]), not one of the table's
}

// Compile turns the checked table t of res into its plan, once. A table core cannot parse gives a CLOSED plan, which the judge denies.
// It reads no head and no store; Compile of the same table and catalogue is the same plan.
func Compile(cat App, res model.Resource, t Table) *Plan {
	p := &Plan{res: res, cat: cat}
	t, err := cat.withPartition(res, t) // the generated row of a partitioned resource, after the table's own
	if err == nil {
		err = p.parse(t)
	}
	for i := range p.rows { // the generated rows are named by the judge; a table's own are not
		p.rows[i].generated = p.rows[i].key == PartitionRow || p.rows[i].key == StopRow
	}
	if err != nil {
		p.Closed = res.Name + ": " + err.Error()
	}
	return p
}

// Decide answers one request: the scope the request leaves open. What reads the request alone ($request, $actor, the writers) is judged
// here, once; what reads the record is the filter of the scope, joined by z0.Unless so that a NULL on a deny cell denies.
func (p *Plan) Decide(req model.Request, cr Credential) (Answer, Trace, error) {
	f, all, ok, tr, err := p.Scope(req, cr)
	switch {
	case err != nil || !ok:
		return Answer{}, tr, err
	case all:
		return Answer{Allowed: true, All: true}, tr, nil
	}
	return Answer{Allowed: true, Scope: f}, tr, nil
}

// An Answer is what a plan says of a request before any record is read: Allowed is false for a refusal; All says every record passes; else
// Scope is what a record must satisfy (the zero Cond for a refusal and for All). It is the engine's own answer type, which Plan.Decide
// and the tests of the plan share.
type Answer struct {
	Allowed, All bool
	Scope        model.Cond
}

// Mask is the field mask the judge gives req when its scope allows ([Plan.mask]).
func (p *Plan) Mask(req model.Request, cr Credential) (map[string]model.Cond, error) {
	as, ds, _, _, err := p.Gather(req, cr)
	if err != nil {
		return nil, err
	}
	return p.mask(req, cr, as, ds)
}

// Scope is what decide allows, as a filter: ok is false for a refusal (no row allows, or a deny row fires on the request alone), all for
// every record, else f is what a record must satisfy.
func (p *Plan) Scope(req model.Request, cr Credential) (f model.Cond, all, ok bool, tr Trace, err error) {
	as, ds, changed, tr, err := p.Gather(req, cr)
	if err != nil {
		return model.Cond{}, false, false, tr, err
	}
	f, all, ok, given := scopeOf(as, ds, changed)
	if !given {
		tr.Allow = nil // the rows that may match give the fields the write changes to none: no row allows, as Eval says
	}
	return f, all, ok, tr, nil
}

// scopeOf is the filter the rows that may hold leave a write that changes changed, as Scope gives it; given is false when the allow rows
// give no record those fields.
func scopeOf(as, ds []match, changed []string) (f model.Cond, all, ok, given bool) {
	allowed, always, given := permitted(as, changed)
	if !given || slices.ContainsFunc(ds, func(m match) bool { return m.always }) {
		return model.Cond{}, false, false, given // no row allows; or a deny row fires on the request alone
	}
	if len(ds) == 0 {
		return allowed, always, true, true
	}
	if always {
		allowed = model.CondAll()
	}
	denied, _ := union(ds)
	return model.CondUnless(allowed, denied), false, true, true
}

// Worst is what the scope of a request that asks action costs at most, counted by core ([model.Resource.ScopeCount]): the rows bound as
// Gather binds them with the action alone known and every other fact NULL (a row FALSE then is FALSE for every such request; a NULL keeps
// at least the nodes a TRUE or a FALSE leaves, as they fold away, and Env.Worst keeps a group of NULLs a group), every row not FALSE kept.
// An update or a patch is counted for the three shapes permitted gives a write: one that changes nothing (every allow row), one that changes
// every field the kept allow rows list (one copy of a row per distinct group), and one that changes a field no row lists too (the rows
// without a list); the most of each. A request is counted for a visitor too, whom only the allow rows that read $request.anonymous admit
// ([fromVisitor]). get counts the field mask as well ([Plan.mask]: what a get shows, whatever the action asks): for each field, the
// scope of the get's allow rows that give it. err is why core refuses a tree.
func (p *Plan) Worst(action string) (nodes, aggs int, err error) {
	as, ds, err := p.worstRows(action)
	if err != nil {
		return 0, 0, err
	}
	res := p.res
	if res.Peers == nil { // a resource read alone: its peers are the app's
		res.Peers = p.cat.Resources
	}
	count := func(f model.Cond, all, ok bool) error {
		if !ok || all {
			return nil
		}
		n, a, err := res.ScopeCount([]model.Cond{f})
		nodes, aggs = max(nodes, n), max(aggs, a)
		return err
	}
	sets := [][]match{as, slices.DeleteFunc(slices.Clone(as), func(m match) bool { return !readsVisitor(m.row.when) })}
	for _, as := range sets {
		writes := [][]string{nil}
		if action == string(model.OpUpdate) || action == string(model.OpPatch) {
			var changed []string
			for _, m := range as {
				changed = append(changed, m.row.then.Fields...)
			}
			slices.Sort(changed)
			changed = slices.Compact(changed)
			writes = append(writes, changed, append(slices.Clone(changed), "")) // "" is a field no row lists
		}
		for _, changed := range writes {
			f, all, ok, _ := scopeOf(as, ds, changed)
			if err := count(f, all, ok); err != nil {
				return nodes, aggs, err
			}
		}
	}
	if action != string(model.OpGet) {
		return nodes, aggs, nil
	}
	for _, name := range p.maskNames() { // a field shown on none is the constant FALSE: no tree
		f, all, ok, _ := scopeOf(givers(as, name), ds, nil)
		if err := count(f, all, ok); err != nil {
			return nodes, aggs, err
		}
	}
	return nodes, aggs, nil
}

// worstRows are the allow and the deny rows Worst binds for action: with the action alone known and every other fact NULL, every row not
// FALSE kept.
func (p *Plan) worstRows(action string) (as, ds []match, err error) {
	env := Facts{}.env(p.res)
	env.Worst = true
	env.Slots["request"] = condition.Slot{Fields: env.Slots["request"].Fields, Rec: map[string]any{"action": action}}
	env.Slots["actor"] = condition.Slot{Fields: env.Slots["actor"].Fields}
	// the generated row is bound for the request that reads the most of it: an agent for another account (the meet of a chain of two), bound
	// to a partition. Every other request leaves out some of what that one reads, never adds to it
	// A table that reads a partitioned resource refuses a chain of two before any row is read (StopRow): the most it can ask is a chain of one.
	const some = "00000000-0000-4000-8000-000000000001"
	chain := 2
	if slices.ContainsFunc(p.rows, func(r planRow) bool { return r.key == StopRow }) {
		chain = 1
	}
	most := Facts{action: action, kind: string(model.KindAgent), actor: some, present: true, chain: []string{some}, chainLen: chain, bound: some}.env(p.res)
	most.Worst = true
	for i := range p.rows {
		r := &p.rows[i]
		if r.key == StopRow {
			continue // a request it refuses reads nothing, the others are counted without it
		}
		m := match{row: r, always: r.when == nil}
		if r.when != nil {
			at := env
			if r.generated {
				at = most
			}
			if m.f, err = p.bind(at, r); err != nil {
				return nil, nil, err
			}
			v, constant := model.ConstOf(m.f)
			if constant && v == model.TriFalse {
				continue
			}
			m.always = constant && v == model.TriTrue
		}
		if r.then.Effect == deny {
			ds = append(ds, m)
		} else {
			as = append(as, m)
		}
	}
	return as, ds, nil
}

// bind is the condition of the row r bound in env, with the inputs of its table.
func (p *Plan) bind(env condition.Env, r *planRow) (model.Cond, error) {
	env = withRelated(env, p.cat, r.inputs)
	env.Inputs = r.inputs
	return r.when.Bind(env)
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
func (p *Plan) certain(f Facts, n *condition.Node, fires bool) bool {
	switch {
	case n == nil:
		return true // no condition
	case n.Op == model.All:
		return !slices.ContainsFunc(n.Subs, func(k condition.Node) bool { return !p.certain(f, &k, fires) })
	case n.Op == model.Any:
		return slices.ContainsFunc(n.Subs, func(k condition.Node) bool { return p.certain(f, &k, fires) })
	}
	v, known := p.known(f, *n)
	if !known {
		return !fires
	}
	return v == model.TriTrue || fires && v == model.TriUnknown // a NULL never lets an allow row hold; on a deny row it fires
}

// Gather is the allow rows and the deny rows that may hold for the request, each as the filter its record leaves, the fields the write
// changes, and the trace.
func (p *Plan) Gather(req model.Request, cr Credential) (as, ds []match, changed []string, tr Trace, err error) {
	if req.At.IsZero() { // the handler sets it on every request, and a caller outside one passes its own: no fallback to the wall clock
		return nil, nil, nil, tr, ErrNoInstant
	}
	fa, visitor := FactsOf(req, cr), fromVisitor(req)
	for i := range p.rows {
		r := &p.rows[i]
		if visitor && r.then.Effect == allow && !readsVisitor(r.when) {
			continue
		}
		m := match{row: r, always: true}
		if r.when != nil {
			if m.f, err = p.bind(fa.env(p.res), r); err != nil {
				return nil, nil, nil, tr, err
			}
			v, constantly := model.ConstOf(m.f)
			m.always = constantly && (v == model.TriTrue || v == model.TriUnknown && r.then.Effect == deny)
			// never TRUE for this request: a constant that is not always, or an allow row with a NULL or FALSE atom of the request alone
			// (the binder does not fold an all[] that holds a NULL)
			if constantly && !m.always || !constantly && r.then.Effect == allow && !p.certain(fa, r.when, false) {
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
		if inputs, err = ParseInputs(t.Inputs); err != nil {
			return err
		}
	}
	for _, r := range t.Rows {
		row := planRow{key: r.Key, then: r.Then, inputs: inputs}
		if r.When != nil {
			c, err := parseWhen(r.When)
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
func (p *Plan) known(f Facts, atom condition.Node) (v model.Tri, ok bool) {
	env := f.env(p.res)
	slot, name, _ := strings.Cut(strings.TrimPrefix(atom.Field, "$"), ".")
	if !strings.HasPrefix(atom.Field, "$") || slot != "actor" && (slot != "request" || !slices.Contains([]string{"action", "kind", "anonymous", "internal", "handler", "token", "z0_bound", "z0_bound_set"}, name)) {
		return model.TriUnknown, false
	}
	for _, x := range atom.Vals {
		slot, name, _ := strings.Cut(strings.TrimPrefix(x.RefText(), "$"), ".")
		switch {
		case x.Kind == condition.Ref && ((slot != "request" && slot != "actor") || env.Slots[slot].Rec[name] == nil):
			return model.TriUnknown, false // a reference the request leaves NULL, or to the record or an input
		case x.Kind != condition.Ref && x.Kind != condition.Literal && x.Kind != condition.Nil:
			return model.TriUnknown, false // computed: an arithmetic, an offset of now
		}
	}
	fl, err := atom.Bind(env)
	if err != nil {
		return model.TriUnknown, false
	}
	return model.ConstOf(fl)
}
