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

// showsAll says the caller's list req is every record of the resource p rules, and a get of each hides no field.
func (p *Plan) showsAll(ctx context.Context, rd model.Reader, req model.Request) (bool, error) {
	cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
	if err != nil {
		return false, err
	}
	_, all, ok, _, err := p.Scope(req, cr)
	if err != nil || !ok || !all {
		return false, err
	}
	req.Op = model.OpGet
	m, err := p.Mask(req, cr)
	return len(m) == 0, err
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
	var mask map[string]model.Cond
	masked, shown, listed := false, map[string]bool{}, map[string]bool{}
	load := func() (err error) {
		if !masked {
			masked = true
			mask, err = p.Mask(req, cr)
		}
		return err
	}
	// hidden says no answer of get shows field to the caller: z0 cuts a Secret from every answer, whatever the mask says (model.Hide).
	hidden := func(field string) (bool, error) {
		if f, _ := p.res.Field(field); f.Secret {
			return true, nil
		}
		if err := load(); err != nil {
			return false, err
		}
		c, ok := mask[field]
		if !ok {
			return false, nil
		}
		if holds == nil {
			return true, nil
		}
		if _, ok := shown[field]; !ok {
			got, err := holds(c)
			shown[field] = got
			if err != nil {
				return false, err
			}
		}
		return !shown[field], nil
	}
	unfiltered := func(res string) (bool, error) {
		if v, ok := listed[res]; ok {
			return v, nil
		}
		listed[res] = false
		list := req
		list.Resource, list.Op, list.Action, list.Old, list.New, list.Writers, list.IncludeDeleted = res, model.OpList, "", nil, nil, nil, false
		if err := j.core(ctx, list); err != nil {
			if errors.Is(err, model.ErrForbidden) {
				return false, nil
			}
			return false, err
		}
		_, other, err := j.inForce(rd, res)
		if err != nil || other == nil || other.Closed != "" {
			return false, err
		}
		listed[res], err = other.showsAll(ctx, rd, list)
		return listed[res], err
	}
	told := func(c *condition.Node, inputs []condition.Input) (bool, error) {
		own, others, writers := readsOf(c, inputs, req.Op)
		if writers {
			return false, nil
		}
		for _, field := range own {
			if no, err := hidden(field); err != nil || no {
				return false, err
			}
		}
		for _, res := range others {
			if ok, err := unfiltered(res); err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	}
	// The fields a write changes, as the caller may know them: a changed field the mask shows, and every field it hides whether or not it
	// changed, for whether a hidden field changed says whether the stored value equals the value sent.
	if err := load(); err != nil {
		return err
	}
	var changed []string
	for _, c := range FactsOf(p.res, req, cr).changed {
		if no, err := hidden(c); err != nil {
			return err
		} else if !no {
			changed = append(changed, c)
		}
	}
	hides := slices.Collect(maps.Keys(mask))
	for _, f := range p.res.Fields {
		if f.Secret {
			hides = append(hides, f.Name)
		}
	}
	for _, f := range hides {
		if no, err := hidden(f); err != nil {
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
