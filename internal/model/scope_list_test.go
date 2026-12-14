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
