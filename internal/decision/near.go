// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// nearest is the allow row of as with the fewest top-level conjuncts of its condition that are not true on the request and the record holds
// judges (nil: none, a conjunct that reads the record is not true), table order breaking a tie; a row that lists fields none of which
// is every field the write changes cannot allow it and is left out. nil when no row is a candidate. Each Failed is the JSON Pointer
// into the table (the form [checkNulls] writes) with what its conjunct reads, unfiltered: [Judge.name] keeps what the caller may be told.
func (p *Plan) nearest(req model.Request, cr Credential, as []match, changed []string, holds func(model.Cond) (bool, error)) (*model.Near, error) {
	env := FactsOf(p.res, req, cr).env(p.res)
	var best *model.Near
	for _, m := range as {
		r := m.row
		if r.when == nil || r.then.HasFields && slices.ContainsFunc(changed, func(c string) bool { return !slices.Contains(r.then.Fields, c) }) {
			continue
		}
		ptr := fmt.Sprintf("/rows/%d/when", p.indexOf(r))
		conj, at := []condition.Node{*r.when}, func(int) string { return ptr }
		if r.when.Op == model.All {
			conj, at = r.when.Subs, func(k int) string { return fmt.Sprintf("%s/%s/%d", ptr, model.All, k) }
		}
		var failed []model.Failed
		for k, c := range conj {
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
				own, others := readsOf(&c, r.inputs)
				failed = append(failed, model.Failed{Pointer: at(k), Own: own, Others: others})
			}
		}
		if best == nil || len(failed) < len(best.Failed) {
			best = &model.Near{Row: r.key, Failed: failed}
		}
	}
	return best, nil
}

// indexOf is the index of the row r in the table.
func (p *Plan) indexOf(r *planRow) int {
	for i := range p.rows {
		if &p.rows[i] == r {
			return i
		}
	}
	return -1
}

// readsOf is what the condition n reads, sorted: own, the fields of the target record (a field of an atom, $old.f, $record.f), and others,
// the resources it reads (a count, a sum, a list of values, a path), through the inputs it names ($input.x) as far as they go. What it reads of
// the request ($new, $actor, $request) is known to the caller and is in neither.
func readsOf(n *condition.Node, inputs []condition.Input) (own, others []string) {
	seen := map[string]bool{}
	var value func(*condition.Value)
	ref := func(slot, name string) {
		switch slot {
		case "old", condition.RecordSlot:
			own = append(own, name)
		case condition.InputSlot:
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
	return slices.Compact(own), slices.Compact(others)
}

// name is the [nameFn] of the judge: it sets Near of the refusal w of req by the table in force p (the version in) when the caller could have
// read that table, and tells of a conjunct only what the caller could compute by reads it may already make (docs/policy.md):
//  1. the table: the caller may get its version, else nothing is named and nothing is read;
//  2. each conjunct by what it reads: a field of the record, when the get mask of the caller shows it; another resource, when the caller's
//     list of it is all of it (no scope) and the get mask of it hides nothing. A conjunct with a field or resource told in neither way is left out.
func (j *Judge) name(ctx context.Context, rd model.Reader, p *Plan, in source, req model.Request, w *model.Why, holds func(model.Cond) (bool, error)) error {
	v, found, err := rd.Get(ResVersion, in.version)
	if err != nil || !found {
		return err
	}
	if err := j.core(ctx, model.Request{Resource: ResVersion, Op: model.OpGet, Old: v}); err != nil {
		if errors.Is(err, model.ErrForbidden) {
			return nil
		}
		return err
	}
	cr := credentialFrom(ctx)
	as, _, changed, _, err := p.Gather(req, cr)
	if err != nil {
		return err
	}
	near, err := p.nearest(req, cr, as, changed, holds)
	if err != nil || near == nil {
		return err
	}
	near.Version = in.version
	var mask map[string]model.Cond
	masked, shown, listed := false, map[string]bool{}, map[string]bool{}
	hidden := func(field string) (bool, error) {
		if !masked {
			masked = true
			if mask, err = p.Mask(req, cr); err != nil {
				return false, err
			}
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
		_, all, ok, _, err := other.Scope(list, cr)
		if err != nil || !ok || !all {
			return false, err
		}
		get := list
		get.Op = model.OpGet
		m, err := other.Mask(get, cr)
		listed[res] = len(m) == 0
		return listed[res], err
	}
	kept := near.Failed[:0]
	for _, f := range near.Failed {
		told := true
		for _, field := range f.Own {
			no, err := hidden(field)
			if err != nil {
				return err
			}
			told = told && !no
		}
		for _, res := range f.Others {
			ok, err := unfiltered(res)
			if err != nil {
				return err
			}
			told = told && ok
		}
		if told {
			kept = append(kept, f)
		}
	}
	near.Failed = kept
	w.Near = near
	return nil
}
