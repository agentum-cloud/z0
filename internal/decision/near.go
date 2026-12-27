// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// nearest is the allow row of the request with the fewest told top-level conjuncts of its condition that are not true on the request and
// the record holds judges (nil: none, a conjunct that reads the record is not true), table order breaking a tie. It is a function of told
// facts only, so neither the row nor whether there is one says anything of a value the caller may not compute:
//   - a candidate is an allow row of the request that no atom of the request alone rules out ([Plan.certain], the facts the caller holds)
//     and whose fields, if it lists some, are every field the write changes; a conjunct on $old, $new or the writers never rules a row out;
//   - a told conjunct that is not true is counted and named; an untold one is neither, whatever its value, and is not judged.
//
// nil when no row is a candidate. Each Failed is the JSON Pointer into the table (the form [checkNulls] writes).
func (p *Plan) nearest(req model.Request, cr Credential, changed []string, holds func(model.Cond) (bool, error), told func(*condition.Node, []condition.Input) (bool, error)) (*model.Near, error) {
	fa := FactsOf(p.res, req, cr)
	env, visitor := fa.env(p.res), fromVisitor(req)
	var best *model.Near
	for i := range p.rows {
		r := &p.rows[i]
		if r.then.Effect != allow || r.when == nil || visitor && !r.anonymous || !p.certain(fa, r.when) ||
			r.then.HasFields && slices.ContainsFunc(changed, func(c string) bool { return !slices.Contains(r.then.Fields, c) }) {
			continue
		}
		ptr := fmt.Sprintf("/rows/%d/when", i)
		conj, at := []condition.Node{*r.when}, func(int) string { return ptr }
		if r.when.Op == model.All {
			conj, at = r.when.Subs, func(k int) string { return fmt.Sprintf("%s/%s/%d", ptr, model.All, k) }
		}
		var failed []model.Failed
		for k, c := range conj {
			ok, err := told(&c, r.inputs)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			f, err := p.bindNode(env, r.inputs, &c)
			if err != nil {
				return nil, err
			}
			v, constant := model.ConstOf(f)
			switch {
			case constant:
			case holds == nil:
				v = model.TriFalse
			default:
				if v, err = triOn(holds, f); err != nil {
					return nil, err
				}
			}
			if v != model.TriTrue {
				failed = append(failed, model.Failed{Pointer: at(k)})
			}
		}
		if best == nil || len(failed) < len(best.Failed) {
			best = &model.Near{Row: r.key, Failed: failed}
		}
	}
	return best, nil
}

// certain says an allow row may match the request, knowing only the atoms the request alone decides ([Plan.known]); any other atom counts as
// holding, so it names no value the caller may not see. [Plan.Gather] drops a row by it too: a row on a NULL of another fact the request
// leaves (amr, scopes, auth_age, $old, $new) is kept and cannot be judged, as every evaluator answers.
func (p *Plan) certain(f Facts, n *condition.Node) bool {
	switch {
	case n == nil:
		return true // no condition
	case n.Op == model.All:
		return !slices.ContainsFunc(n.Subs, func(k condition.Node) bool { return !p.certain(f, &k) })
	case n.Op == model.Any:
		return slices.ContainsFunc(n.Subs, func(k condition.Node) bool { return p.certain(f, &k) })
	case n.Op == model.Not:
		return true // a negation of what the request decides may still hold: never ruled out here
	}
	v, known := p.known(f, *n)
	return !known || v == model.TriTrue // a NULL never lets an allow row hold
}

// known is an atom the request alone decides, judged: on the action, the kind, the token's kind, anonymous, the handler or the
// actor and its chain, against literals or references that are not NULL. ok is false for another one, and for whether the actor is an owner when
// that cannot be said: the row then cannot be judged.
func (p *Plan) known(f Facts, atom condition.Node) (v model.Tri, ok bool) {
	env := f.env(p.res)
	slot, name, _ := strings.Cut(strings.TrimPrefix(atom.Field, "$"), ".")
	if atom.Field == ownerSource && env.Slots["actor"].Rec["owner"] == nil {
		return model.TriUnknown, false
	}
	if !strings.HasPrefix(atom.Field, "$") || slot != "actor" && (slot != "request" || !slices.Contains([]string{"action", "kind", "anonymous", "handler", "token", "approval_request"}, name)) {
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

// readsOf is what the condition n of a request of op reads, sorted: own, the fields of the target record (a field of an atom, $old.f,
// $record.f, and $new.f but on a create, where $new is the body), and others, the resources it reads (a count, a sum, a list of values, a
// path), through the inputs it names ($input.x) as far as they go. writers says it reads $request.writers, the stored writers of the record,
// which no read shows the caller. What else it reads of the request ($actor, $request) is the caller's own and is in none.
func readsOf(n *condition.Node, inputs []condition.Input, op model.Op) (own, others []string, writers bool) {
	seen := map[string]bool{}
	var value func(*condition.Value)
	ref := func(slot, name string) {
		switch {
		case slot == "request" && name == "writers":
			writers = true
		case slot == "old" || slot == condition.RecordSlot || slot == "new" && op != model.OpCreate:
			own = append(own, name)
		case slot == condition.InputSlot:
			if seen[name] {
				return
			}
			seen[name] = true
			for _, in := range inputs {
				if in.Name == name {
					in.Value.Each(value)
				}
			}
		}
	}
	value = func(v *condition.Value) {
		switch v.Kind {
		case condition.Ref:
			ref(v.Slot, v.Field)
		case condition.Aggregate, condition.Values, condition.Path:
			others = append(others, v.Resource)
			if v.Where != nil {
				v.Where.Atoms(func(a *condition.Node) { // the side of a comparison that is not a value, `$record.f` or `$input.x` (a bare name is a field of the records read)
					if f, ok := strings.CutPrefix(a.Field, "$"); ok {
						slot, name, _ := strings.Cut(f, ".")
						ref(slot, name)
					}
				})
			}
		}
	}
	n.Atoms(func(a *condition.Node) {
		if f, ok := strings.CutPrefix(a.Field, "$"); ok {
			slot, name, _ := strings.Cut(f, ".")
			ref(slot, name)
		} else {
			own = append(own, a.Field)
		}
	})
	n.EachValue(value)
	slices.Sort(own)
	slices.Sort(others)
	return slices.Compact(own), slices.Compact(others), writers
}

// showsAll says the caller's list req is every record of the resource p rules, and a get of each hides no field. With once, rows that read no
// field of the records listed (a count of the caller's own memberships) are judged once, as a fact of the caller, and may show the whole list.
func (p *Plan) showsAll(ctx context.Context, rd model.Reader, req model.Request, once bool) (bool, error) {
	cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
	if err != nil {
		return false, err
	}
	_, all, ok, _, err := p.Scope(req, cr)
	if err == nil && ok && !all && once {
		all, err = p.scopedByCaller(rd, req, cr)
	}
	if err != nil || !ok || !all {
		return false, err
	}
	req.Op = model.OpGet
	m, err := p.Mask(req, cr)
	return len(m) == 0, err
}

// An onceReader judges a condition that reads no field of a record: the engine's Reader. A Reader with none shows no list whole by it.
type onceReader interface {
	Holds(resource string, c model.Cond) (bool, error)
}

// scopedByCaller says the rows of the list req that read no field of the records listed show every record: one of them allows, and no deny
// row may fire (one that reads a record may, for some record).
func (p *Plan) scopedByCaller(rd model.Reader, req model.Request, cr Credential) (bool, error) {
	once, ok := rd.(onceReader)
	if !ok {
		return false, nil
	}
	as, ds, _, _, err := p.Gather(req, cr)
	if err != nil {
		return false, err
	}
	judged := judging(func(c model.Cond) (bool, error) { return once.Holds(p.res.Name, c) })
	blind := func(m match) bool {
		if m.row.when == nil {
			return true
		}
		own, _, writers := readsOf(m.row.when, m.row.inputs, req.Op)
		return len(own) == 0 && !writers
	}
	for _, m := range ds {
		if !blind(m) {
			return false, nil
		}
		if v, err := judged(m); err != nil || v != model.TriFalse {
			return false, err
		}
	}
	for _, m := range as {
		if !blind(m) {
			continue
		}
		if v, err := judged(m); err != nil || v == model.TriTrue {
			return err == nil, err
		}
	}
	return false, nil
}

// sight is what the caller of req may see now: the facts told to them. The naming of a refusal's nearest row ([Judge.name]) and the word that a
// second person is waited for ([Judge.Waits]) both read it, and nothing else of the record. holds judges the record of the request (nil: none).
type sight struct {
	j     *Judge
	ctx   context.Context
	rd    model.Reader
	p     *Plan
	req   model.Request
	cr    Credential
	holds func(model.Cond) (bool, error)
	once  bool // of [Plan.showsAll]
	// probed is the record that the document of a record is made of, as the caller sees it, when the question is that document's and not a request's: what is told
	// is then what it shows, and the mask is never asked of the one that a step leaves. A condition of the mask that reads a field it hides would say "shown" of an
	// empty value that is not empty ([sight.showsEmpty]).
	probed model.Record
	masked bool
	mask   map[string]model.Cond
	shown  map[string]bool // by field
	listed map[string]bool // by resource
}

// load asks the get mask of the caller, once.
func (s *sight) load() (err error) {
	if !s.masked {
		s.masked, s.shown, s.listed = true, map[string]bool{}, map[string]bool{}
		s.mask, err = s.p.Mask(s.req, s.cr)
	}
	return err
}

// hidden says no answer of get shows field to the caller: z0 cuts a Secret from every answer, whatever the mask says (model.Hide).
func (s *sight) hidden(field string) (bool, error) {
	if f, _ := s.p.res.Field(field); f.Secret {
		return true, nil
	}
	if err := s.load(); err != nil {
		return false, err
	}
	c, ok := s.mask[field]
	if !ok {
		return false, nil
	}
	if s.probed != nil {
		if s.probed[field] != nil {
			return false, nil
		}
		shown, err := s.showsEmpty(c)
		return !shown, err
	}
	if s.holds == nil {
		return true, nil
	}
	if _, ok := s.shown[field]; !ok {
		got, err := s.holds(c)
		s.shown[field] = got
		if err != nil {
			return false, err
		}
	}
	return !s.shown[field], nil
}

// showsEmpty says that an empty field of the probed record is empty, and not hidden: the condition of the mask that shows it is TRUE on what the document shows, and
// each field that condition reads has a value there, so it is TRUE on the stored record as well. One that reads more than fields and values says nothing.
func (s *sight) showsEmpty(c model.Cond) (bool, error) {
	fs, err := s.p.res.Scope([]model.Cond{c})
	if err != nil || !readsShown(fs, s.probed) {
		return false, err
	}
	return model.HoldsOn(s.p.res, nil, s.probed)(c) // (no read of data is left in it)
}

// readsShown says that fs read fields of the record alone, compared with values, and that rec has a value of each.
func readsShown(fs []model.Where, rec model.Record) bool {
	isExpr := func(v any) bool { _, is := v.(*model.Expr); return is }
	return !slices.ContainsFunc(fs, func(f model.Where) bool {
		many, _ := f.Value.([]any)
		return f.Left != nil || f.Resource != "" || isExpr(f.Value) || slices.ContainsFunc(many, isExpr) || f.Field != "" && rec[f.Field] == nil || !readsShown(f.Sub, rec)
	})
}

// whole says the caller's list of res is all of it, and no field of it is hidden from them.
func (s *sight) whole(res string) (bool, error) {
	if err := s.load(); err != nil {
		return false, err
	}
	if v, ok := s.listed[res]; ok {
		return v, nil
	}
	s.listed[res] = false
	list := s.req
	list.Resource, list.Op, list.Action, list.Old, list.New, list.Writers, list.IncludeDeleted = res, model.OpList, "", nil, nil, nil, false
	if err := s.j.core(s.ctx, list); err != nil {
		if errors.Is(err, model.ErrForbidden) {
			return false, nil
		}
		return false, err
	}
	_, other, err := s.j.inForce(s.rd, res)
	if err != nil || other == nil || other.Closed != "" {
		return false, err
	}
	s.listed[res], err = other.showsAll(s.ctx, s.rd, list, s.once)
	return s.listed[res], err
}

// name is the [nameFn] of the judge: it sets Near of the refusal w of req by the table in force p (the version in) when the caller could have
// read that table, and chooses the row and names its conjuncts by told facts only, what the caller could compute by reads it may already
// make (docs/policy-reference.md). The rule: near is a function only of what the 403 says without it (the code, decision, row and step-up) and of the
// told facts, so every input to the naming, the decision whether to name included, must be one of those and never a value the caller
// cannot see (TestNearIsNoOracle):
//  1. the table: the caller may get its version, else nothing is named and nothing is read;
//  2. each conjunct by what it reads, before any row is chosen ([Plan.nearest]): a field of the record, when the get mask of the caller shows
//     it; another resource, when the caller's list of it is all of it (no scope) and the get mask of it hides nothing; never the stored
//     writers. A conjunct told in neither way is not judged, counted or named.
//
// The inner questions run the rules on the reader of this refusal: one that allows may set its mask and writes, harmless only because every
// path that names ends in this refusal.
func (j *Judge) name(ctx context.Context, rd model.Reader, p *Plan, in source, req model.Request, w *model.Why, holds func(model.Cond) (bool, error)) error {
	v, found, err := rd.Get(model.ResDecisionVersion, in.version)
	if err != nil || !found {
		return err
	}
	if err := j.core(ctx, model.Request{Resource: model.ResDecisionVersion, Op: model.OpGet, Old: v}); err != nil {
		if errors.Is(err, model.ErrForbidden) {
			return nil
		}
		return err
	}
	cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
	if err != nil {
		return err
	}
	s := &sight{j: j, ctx: ctx, rd: rd, p: p, req: req, cr: cr, holds: holds}
	told := func(c *condition.Node, inputs []condition.Input) (bool, error) {
		own, others, writers := readsOf(c, inputs, req.Op)
		if writers {
			return false, nil
		}
		for _, field := range own {
			if no, err := s.hidden(field); err != nil || no {
				return false, err
			}
		}
		for _, res := range others {
			if ok, err := s.whole(res); err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	}
	// The fields a write changes, as the caller may know them: a changed field the mask shows, and every field it hides whether or not it
	// changed, for whether a hidden field changed says whether the stored value equals the value sent.
	if err := s.load(); err != nil {
		return err
	}
	var changed []string
	for _, c := range FactsOf(p.res, req, cr).changed {
		if no, err := s.hidden(c); err != nil {
			return err
		} else if !no {
			changed = append(changed, c)
		}
	}
	hides := slices.Collect(maps.Keys(s.mask))
	for _, f := range p.res.Fields {
		if f.Secret {
			hides = append(hides, f.Name)
		}
	}
	for _, f := range hides {
		if no, err := s.hidden(f); err != nil {
			return err
		} else if no {
			changed = append(changed, f)
		}
	}
	near, err := p.nearest(req, cr, changed, holds, told)
	if err != nil || near == nil {
		return err
	}
	near.Version = in.version
	w.Near = near
	return nil
}
