// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// A Verdict is the answer of [Eval]: Allow, and the keys of the rows that decided (the allow rows that matched, or the deny rows that
// fired).
type Verdict struct {
	Allow bool
	Rows  []string
}

// Eval is the reference of the engine, the meaning the compiled plan must have: some allow row of the checked table t matches the
// request and the record, no deny row fires, and a patch changes only fields the matching allow rows give (all of them when one gives
// no list). A condition on NULL is unknown: it fails an allow row and fires a deny row. rec is in the Record form, as a store gives it.
// A row that reads an aggregate is judged on the stored record, which rd lists (rd may be nil when no row does). cr is the token of the
// request (the zero Credential: none). It judges each row by value, in memory, and shares no loop with the plan the judge compiles.
func Eval(t decision.Table, cat decision.App, rd model.Reader, req model.Request, cr decision.Credential, rec map[string]any) (Verdict, error) {
	judge, changed, err := decision.RowJudge(cat, t, rd, req, cr, rec)
	if err != nil {
		return Verdict{}, err
	}
	s, err := sortRows(forRequest(t.Rows, req), judge)
	if err != nil {
		return Verdict{}, err
	}
	var a Verdict
	denies := slices.Sorted(slices.Values(append(s.denyTrue, s.denyUnknown...))) // a deny row that cannot be judged denies
	switch {
	case len(denies) > 0:
		a.Rows = denies
	case len(s.allowTrue) > 0 && s.covers(changed):
		a.Allow, a.Rows = true, slices.Sorted(slices.Values(s.allowTrue))
	}
	return a, nil
}

// readsVisitor says the condition n reads $request.anonymous, as the field of an atom or a reference of a value.
func readsVisitor(n condition.Node) bool {
	const ref = "$request.anonymous"
	found := false
	n.Atoms(func(a *condition.Node) { found = found || a.Field == ref })
	n.EachValue(func(v *condition.Value) { found = found || v.Kind == condition.Ref && v.RefText() == ref })
	return found
}

// forRequest are the rows of a table that may judge req: on a visitor's request, no allow row that does not read $request.anonymous.
func forRequest(rows []decision.Row, req model.Request) []decision.Row {
	if !req.Anonymous {
		return rows
	}
	return slices.DeleteFunc(slices.Clone(rows), func(r decision.Row) bool {
		if r.Then.Effect != "allow" || r.When == nil {
			return r.Then.Effect == "allow"
		}
		n, err := condition.ParseNode(r.When)
		return err != nil || !readsVisitor(n)
	})
}

// sorted are the keys of the rows of a permission table by what each answers on one record, in the order of the table: the deny rows that
// are true and those that cannot be judged, the allow rows that are true and those that cannot be judged; and the fields the true allow
// rows give (free: one of them gives no list).
type sorted struct {
	denyTrue, denyUnknown, allowTrue, allowUnknown []string
	given                                          map[string]bool
	free                                           bool
}

// sortRows is the one loop over the rows of a permission table, each judged by judge.
func sortRows(rows []decision.Row, judge func(decision.Row) (model.Tri, error)) (sorted, error) {
	s := sorted{given: map[string]bool{}}
	for _, r := range rows {
		v, err := judge(r)
		if err != nil {
			return sorted{}, err
		}
		switch {
		case r.Then.Effect == "deny" && v == model.TriTrue:
			s.denyTrue = append(s.denyTrue, r.Key)
		case r.Then.Effect == "deny" && v == model.TriUnknown:
			s.denyUnknown = append(s.denyUnknown, r.Key)
		case r.Then.Effect == "allow" && v == model.TriTrue:
			s.allowTrue = append(s.allowTrue, r.Key)
			s.free = s.free || !r.Then.HasFields
			for _, name := range r.Then.Fields {
				s.given[name] = true
			}
		case r.Then.Effect == "allow" && v == model.TriUnknown:
			s.allowUnknown = append(s.allowUnknown, r.Key)
		}
	}
	return s, nil
}

// covers says the true allow rows give every field of changed.
func (s sorted) covers(changed []string) bool {
	return s.free || !slices.ContainsFunc(changed, func(c string) bool { return !s.given[c] })
}
