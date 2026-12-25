// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// GuardResources are a block and a doc, each with one field declared required.
func GuardResources() []model.Resource {
	one := func(name, field string) model.Resource {
		return model.Resource{Name: name, Plural: name + "s", Fields: []model.Field{{Name: field, Type: model.String}}}
	}
	return []model.Resource{one("block", "who"), one("doc", "owner")}
}

// GuardTrustsNoDeclaration is Cond3 where_unknown_refuses where a field declared required holds a NULL all the same, as a column altered
// outside z0 can: s is a Store over GuardResources whose blocks.who and docs.owner can be NULL. The guard of a list takes neither the
// column nor the value from the record judged for never NULL.
func GuardTrustsNoDeclaration(t *testing.T, s model.Store) {
	rs := GuardResources()
	block, doc := rs[0], rs[1]
	doc.Peers = map[string]model.Resource{"block": block}
	insert(t, s, "doc", 1, model.Record{"owner": "ann"})
	insert(t, s, "doc", 2, model.Record{"owner": nil})
	insert(t, s, "block", 3, model.Record{"who": "bob"})
	// count(block where who eq v) eq 0, on the doc of ann and on the doc with no owner
	judge := func(what string, v *model.Expr, ann, none model.Tri) {
		t.Helper()
		n := &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "block", Conds: []model.Cond{model.CondExpr("who", nil, model.Eq, v)}}
		ws, err := doc.Scope([]model.Cond{model.CondExpr("", n, model.Eq, &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "0"})})
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		rows := map[string][]model.Record{}
		for _, r := range []string{"block", "doc"} {
			rows[r] = list(t, s, r, model.Query{SortField: "created_at", SortType: model.Time, Limit: 100})
		}
		got := threeValuesOf(t, s, rows, "doc", ws[0], what)
		for _, rec := range rows["doc"] {
			want := ann
			if rec["owner"] == nil {
				want = none
			}
			if got[rec["id"].(string)] != want {
				t.Errorf("%s: the doc of %v is %v, want %v", what, rec["owner"], got[rec["id"].(string)], want)
			}
		}
	}
	owner := &model.Expr{Op: model.ExprOuter, Field: "owner"}
	zed := &model.Expr{Op: model.ExprLit, Type: model.String, Value: "zed"}
	// the value: an empty owner leaves every block unknown, though none has an empty who
	judge("who eq $record.owner", owner, model.TriTrue, model.TriUnknown)
	// the column: an empty who is unknown beside any value
	insert(t, s, "block", 4, model.Record{"who": nil})
	judge("who eq zed, an empty who", zed, model.TriUnknown, model.TriUnknown)
	judge("who eq $record.owner, an empty who", owner, model.TriUnknown, model.TriUnknown)
}
