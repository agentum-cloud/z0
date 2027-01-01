// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Scope is the second check of a list, after the walker of a condition: a list is read on the right of in and not_in and as the from
// of a path, and a path walks edges that point where it starts.
func TestScopeOfAList(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Fields: []model.Field{
		{Name: "parent", Type: model.Ref, Target: "folder"},
		{Name: "team", Type: model.Ref, Target: "team"},
		{Name: "name", Type: model.String},
	}}
	folder.Peers = map[string]model.Resource{"folder": folder}
	from := &model.Expr{Op: model.ExprLit, Type: model.Ref, Value: "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c"}
	path := func(key, edge string, from ...*model.Expr) *model.Expr {
		return &model.Expr{Op: model.ExprPath, Resource: "folder", Key: key, Field: edge, Args: from}
	}
	up := path("", "parent", from)
	in := func(x any) model.Cond { return model.CondExpr("id", nil, model.In, x) }
	if _, err := folder.Scope([]model.Cond{in(up), in(path("", "parent", up))}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]model.Cond{
		"compared":          model.CondExpr("id", nil, model.Eq, up),
		"tested":            model.CondExpr("", up, model.IsNull),
		"among values":      model.CondExpr("id", nil, model.In, up, from),
		"added":             model.CondExpr("", &model.Expr{Op: model.ExprAdd, Args: []*model.Expr{up, up}}, model.IsNull),
		"no resource":       in(&model.Expr{Op: model.ExprValues, Resource: "none", Field: "id"}),
		"values of none":    in(&model.Expr{Op: model.ExprValues, Resource: "folder", Field: "none"}),
		"values of a kind":  in(&model.Expr{Op: model.ExprValues, Resource: "folder", Field: "name"}),
		"no edge":           in(path("", "name", from)),
		"an edge elsewhere": in(path("", "team", from)),
		"two targets":       in(path("parent", "team", from)),
		"no from":           in(path("", "parent")),
		"a nil from":        in(path("", "parent", nil)),
		"from a string":     in(path("", "parent", &model.Expr{Op: model.ExprLit, Type: model.String, Value: "x"})),
	} {
		if _, err := folder.Scope([]model.Cond{c}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// CondByID compares who wrote a record with ids, by in, not_in, eq and ne, and nothing else: another pair of kinds, or another comparison, is a mistake of the rule.
func TestScopeOfWhoWroteBesideIDs(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder"}, {Name: "size", Type: model.Int}}}
	folder.Peers = map[string]model.Resource{"folder": folder}
	list := func(field string) *model.Expr {
		return &model.Expr{Op: model.ExprValues, Resource: "folder", Field: field}
	}
	name, id := &model.Expr{Op: model.ExprLit, Type: model.String, Value: "auth0|x"}, &model.Expr{Op: model.ExprLit, Type: model.Ref, Value: "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c"}
	null := &model.Expr{Op: model.ExprLit, Type: model.String}
	for what, c := range map[string]struct {
		cond model.Cond
		left model.Type
		ok   bool
	}{
		"who wrote it in ids":                  {model.CondByID("created_by", nil, model.In, true, list("parent")), model.String, true},
		"an edge not in who wrote":             {model.CondByID("parent", nil, model.NotIn, true, list("created_by")), model.Ref, true},
		"nobody in ids":                        {model.CondByID("", null, model.In, true, list("id")), model.String, true},
		"an edge in texts written out":         {model.CondByID("parent", nil, model.In, true, name, null), model.Ref, true},
		"who wrote it in who wrote":            {cond: model.CondByID("created_by", nil, model.In, true, list("updated_by"))},
		"an edge in ids":                       {cond: model.CondByID("parent", nil, model.In, true, id)},
		"a number in ids":                      {cond: model.CondByID("", &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "1"}, model.In, true, list("id"))},
		"who wrote it is an id":                {model.CondByID("created_by", nil, model.Eq, true, id), model.String, true},
		"an edge is not who wrote":             {model.CondByID("parent", nil, model.Ne, true, name), model.Ref, true},
		"an edge is an edge":                   {cond: model.CondByID("parent", nil, model.Eq, true, id)},
		"who wrote it is below an id":          {cond: model.CondByID("created_by", nil, model.Lt, true, id)},
		"who wrote it in ids, and not so read": {cond: model.CondByID("created_by", nil, model.In, false, list("parent"))},
	} {
		ws, err := folder.Scope([]model.Cond{c.cond})
		if (err == nil) != c.ok || c.ok && (!ws[0].ByID || ws[0].Type != c.left) {
			t.Errorf("%s: %+v %v", what, ws, err)
		}
	}
}

// A count is narrowed by the column of the ids beside who wrote another record, and not by who wrote it beside an id, which is read in lower case.
func TestNarrowOfWhoWroteBesideAnID(t *testing.T) {
	t.Parallel()
	of := &model.Expr{Op: model.ExprOuter}
	for what, c := range map[string]struct {
		where model.Where
		ok    bool
	}{
		"the edge is who wrote it":             {model.Where{Field: "account_id", Cmp: model.Eq, Value: of, Type: model.Ref, ByID: true}, true},
		"who wrote it is the edge":             {model.Where{Field: "created_by", Cmp: model.Eq, Value: of, Type: model.String, ByID: true}, false},
		"who wrote it is who wrote the record": {model.Where{Field: "created_by", Cmp: model.Eq, Value: of, Type: model.String}, true},
	} {
		if outer, ok := model.Narrow(c.where); ok != c.ok || ok && outer != of {
			t.Errorf("%s: %v %v, want %v", what, outer, ok, c.ok)
		}
	}
}
