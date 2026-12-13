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
