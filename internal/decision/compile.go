// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"slices"
	"sort"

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
	owner  bool   // a row reads $actor.owner: the judge asks it anew for each request ([credentialFor]); its answer is never part of a plan
	cited  citedBy

	rec   map[string]any // the record in hand, which every row is bound on (evaluate, see [Plan.on]); nil: none (a body with no record)
	bound bool           // [Plan.on] was called: evaluate's plan, with or without a record
}

// on is p judging the one record rec in hand, as evaluate asks it (not [model.HoldsOn] of the unbound filter: that would judge the aggregate
// part of a move on the fields of the left record, uncorrelated): each row is bound with rec as its subject, so a condition folds to a
// constant but for what reads data. inputs (nil: those of the table) replace the table's: the values the body gave.
func (p *Plan) on(rec map[string]any, inputs []condition.Input) *Plan {
	q := *p
	q.rec, q.bound = rec, true
	q.rows = slices.Clone(p.rows)
	if inputs != nil {
		for i := range q.rows {
			q.rows[i].inputs = inputs
		}
	}
	return &q
}

// planRow is a row as parsed once: its condition (none: every request) and the inputs of its table.
type planRow struct {
	key string
	// title is for a person alone: nothing that judges or compares rows reads it.
	title string
	then  Then
	// anonymous says the allow row is marked to admit a visitor.
	// Law: Audience.visitor_needs_anonymous_row
	anonymous bool
	when      *condition.Node
	inputs    []condition.Input
}

// name is how a refusal names the row.
func (r *planRow) name() model.RowName { return model.RowName{Key: r.key, Title: r.title} }

// Compile turns the checked table t of res into its plan, once. A table core cannot parse gives a CLOSED plan, which the judge denies.
// It reads no head and no store; Compile of the same table and catalogue is the same plan.
// Law: Compile.compile_faithful
func Compile(cat App, res model.Resource, t Table) *Plan {
	p := &Plan{res: res, cat: cat}
	if err := p.parse(t); err != nil {
		p.Closed = res.Name + ": " + err.Error()
	}
	return p
}

// Decide answers one request: the scope the request leaves open. What reads the request alone ($request, $actor, the writers) is judged
// here, once; what reads the record is the filter of the scope, joined by z0.Unless so that a NULL on a deny cell denies.
// Law: Cond3.deny_wins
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
// Law: Cond3.list_is_get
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
// without a list); the most of each. A request is counted for a visitor too, whom only the allow rows marked "anonymous" admit
// ([fromVisitor]). get counts the field mask as well ([Plan.mask]: what a get shows, whatever the action asks): for each field, the
// scope of the get's allow rows that give it. err is why core refuses a tree.
func (p *Plan) Worst(action string) (nodes, aggs int, err error) {
	as, ds, err := p.worstRows(action)
	if err != nil {
		return 0, 0, err
	}
	res := p.res
	count := func(f model.Cond, all, ok bool) error {
		if !ok || all {
			return nil
		}
		n, a, err := res.ScopeCount([]model.Cond{f})
		nodes, aggs = max(nodes, n), max(aggs, a)
		return err
	}
	sets := [][]match{as, slices.DeleteFunc(slices.Clone(as), func(m match) bool { return !m.row.anonymous })}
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
	return p.boundRows(env)
}

// boundRows are the allow and the deny rows bound in env, every row not FALSE kept: what worstRows and [Judge.Patchable] read.
func (p *Plan) boundRows(env condition.Env) (as, ds []match, err error) {
	for i := range p.rows {
		r := &p.rows[i]
		m := match{row: r, always: r.when == nil}
		if r.when != nil {
			if m.f, err = p.bindNode(env, r.inputs, r.when); err != nil {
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

// bindNode is the condition n (a row's, or one conjunct of it) bound in env, with the inputs of its table.
func (p *Plan) bindNode(env condition.Env, inputs []condition.Input, n *condition.Node) (model.Cond, error) {
	if p.bound {
		inHand(env, p.res, p.rec)
	}
	env = withRelated(env, p.cat, inputs)
	env.Inputs = inputs
	return n.Bind(env)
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

// Gather is the allow rows and the deny rows that may hold for the request, each as the filter its record leaves, the fields the write
// changes, and the trace.
func (p *Plan) Gather(req model.Request, cr Credential) (as, ds []match, changed []string, tr Trace, err error) {
	if req.At.IsZero() { // the handler sets it on every request, and a caller outside one passes its own: no fallback to the wall clock
		return nil, nil, nil, tr, ErrNoInstant
	}
	fa, visitor := FactsOf(p.res, req, cr), fromVisitor(req)
	for i := range p.rows {
		r := &p.rows[i]
		if visitor && r.then.Effect == allow && !r.anonymous {
			continue
		}
		m := match{row: r, always: true}
		if r.when != nil {
			if m.f, err = p.bindNode(fa.env(p.res), r.inputs, r.when); err != nil {
				return nil, nil, nil, tr, err
			}
			v, constantly := model.ConstOf(m.f)
			m.always = constantly && (v == model.TriTrue || v == model.TriUnknown && r.then.Effect == deny)
			// never TRUE for this request: a constant that is not always, or an allow row with a NULL or FALSE atom of the request alone
			// (the binder does not fold an all[] that holds a NULL). A NULL of another fact the request leaves stays: the row cannot be judged
			// (undetermined). So does a NULL of the record in hand, as evaluate has always judged it: a plan on a record keeps every row that
			// is not FALSE and says "cannot be judged" of it, where the judge's plan of a scope drops a constant NULL.
			unjudged := p.bound && (!constantly || v == model.TriUnknown)
			if !m.always && !unjudged && (constantly || r.then.Effect == allow && !p.certain(fa, r.when)) {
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

// parse reads the inputs and the conditions of the table, once. A row the save would refuse for reading a Generated field on a write
// (readsGenerated: a deploy made the field Generated under a table in force) closes the plan, as a field the catalogue lost does.
// Law: Seams.judge_sees_stored
func (p *Plan) parse(t Table) error {
	var inputs []condition.Input
	if t.Inputs != nil {
		var err error
		if inputs, err = ParseInputs(t.Inputs); err != nil {
			return err
		}
	}
	for _, r := range t.Rows {
		row := planRow{key: r.Key, title: r.Title, then: r.Then, anonymous: r.Anonymous, inputs: inputs}
		if r.When != nil {
			c, err := parseWhen(r.When)
			if err != nil {
				return err
			}
			if field, action := readsGenerated(p.res, inputs, &c); field != "" {
				return fmt.Errorf("the row %s: %s", r.Key, generatedFault(field, action))
			}
			row.when = &c
		}
		p.rows = append(p.rows, row)
	}
	p.owner, p.cited = readsOwner(t), citations(p.rows)
	return nil
}
