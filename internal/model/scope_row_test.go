// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// W5-S S4: ExprRow is the column of the record a where tests. Outside the where of an aggregate or of values there is no such record (the
// record judged is read by its field), so a scope that reads a row there is refused, in a set operation as in a plain test.
func TestScopeRowIsReadInAWhereOnly(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Writers: true, Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}}
	folder.Peers = map[string]model.Resource{"folder": folder}
	row := &model.Expr{Op: model.ExprRow, Field: "name"}
	count := func(conds ...model.Cond) *model.Expr {
		return &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "folder", Conds: conds}
	}
	if _, err := folder.Scope([]model.Cond{model.CondExpr("", count(model.CondExpr("", row, model.IsNull)), model.IsNull)}); err != nil {
		t.Errorf("a row inside the where of an aggregate: %v", err)
	}
	for name, c := range map[string]model.Cond{
		"a row tested":           model.CondExpr("", row, model.IsNull),
		"the writers of a row":   model.CondExpr("", &model.Expr{Op: model.ExprRow, Field: model.WritersField}, model.IsNull),
		"a row beside the where": model.CondExpr("", &model.Expr{Op: model.ExprAdd, Args: []*model.Expr{row, row}}, model.IsNull),
	} {
		if _, err := folder.Scope([]model.Cond{c}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// W5-S F1 (rws-2): a read shared by pointer is checked where it is met. A path whose from is a row is allowed inside the where of an
// aggregate, and refused at the top level whether or not the same pointer was met in the where first.
func TestScopeRowGuardHoldsForASharedRead(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Writers: true, Fields: []model.Field{{Name: "name", Type: model.String, Optional: true},
		{Name: "parent_id", Type: model.Ref, Target: "folder", Optional: true}}}
	folder.Peers = map[string]model.Resource{"folder": folder}
	path := &model.Expr{Op: model.ExprPath, Resource: "folder", Field: "parent_id", Args: []*model.Expr{{Op: model.ExprRow, Field: "parent_id"}}}
	inPath := model.CondExpr("id", nil, model.In, path)
	count := &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "folder", Conds: []model.Cond{inPath}}
	if _, err := folder.Scope([]model.Cond{model.CondExpr("", count, model.IsNull)}); err != nil {
		t.Errorf("the path inside a where: %v", err)
	}
	if _, err := folder.Scope([]model.Cond{inPath}); err == nil {
		t.Error("the path at the top level: no error")
	}
	if _, err := folder.Scope([]model.Cond{model.CondExpr("", count, model.IsNull), inPath}); err == nil {
		t.Error("the same path met in a where, then at the top level: no error")
	}
}
