// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

func aggWhere(where string) string {
	return `[{"name":"x","value":{"count":{"resource":"approval","where":` + where + `}}}]`
}

// $record in the where of an aggregate is the record judged: a comparison of one value only, of a declared field, not Secret, of the kind of
// the field it is compared with; the aggregate binds it as an ExprOuter leaf, with its comparison.
func TestRecordTheReferenceInAnAggregateIsRefusedWhereItCannotBeJudged(t *testing.T) {
	for name, tc := range map[string]struct{ inputs, code string }{
		"in":                   {aggWhere(`{"field":"n","in":[{"ref":"$record.limit"}]}`), FaultKindMismatch},
		"another kind":         {aggWhere(`{"field":"n","eq":{"ref":"$record.id"}}`), FaultKindMismatch},
		"a missing field":      {aggWhere(`{"field":"n","eq":{"ref":"$record.nothing"}}`), FaultUnknownPath},
		"a missing related":    {aggWhere(`{"field":"nothing","eq":{"ref":"$record.limit"}}`), FaultUnknownPath},
		"a related Secret":     {aggWhere(`{"field":"pin","eq":{"ref":"$record.limit"}}`), FaultSecretField},
		"a reference too long": {aggWhere(`{"field":"n","eq":{"ref":"$record.limit.x"}}`), FaultBadReference},
	} {
		in, err := ParseInputs([]byte(tc.inputs))
		var n Node
		if err == nil {
			n, err = ParseNode([]byte(isNull))
		}
		if err == nil {
			err = n.Check(decl(exprEnv(nil)), ModeScope, in...)
		}
		if err == nil || !strings.Contains(strings.Join(codes(err), " "), tc.code) {
			t.Errorf("%s: %v (want %s)", name, codes(err), tc.code)
		}
	}
}

func TestRecordAnOrderedReferenceInAnAggregateCarriesItsComparison(t *testing.T) {
	for _, op := range []model.Cmp{model.Eq, model.Gt, model.Gte, model.Lt, model.Lte} {
		in, err := ParseInputs([]byte(aggWhere(`{"field":"n","` + string(op) + `":{"ref":"$record.limit"}}`)))
		if err != nil {
			t.Fatal(err)
		}
		n, err := ParseNode([]byte(`{"field":"$input.x","gte":1}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Check(decl(exprEnv(nil)), ModeScope, in...); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		c, err := n.Bind(exprEnv(in))
		if err != nil {
			t.Fatal(err)
		}
		r := refunds
		r.Peers = map[string]model.Resource{"approval": approvals}
		ws, err := r.Scope([]model.Cond{c})
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		agg := ws[0].Left
		if agg == nil || agg.Op != model.ExprAgg || len(agg.Where) != 1 || agg.Where[0].Cmp != op || agg.Where[0].Field != "n" {
			t.Fatalf("%s: %+v", op, ws[0])
		}
		if o, _ := agg.Where[0].Value.(*model.Expr); o == nil || o.Op != model.ExprOuter || o.Field != "limit" {
			t.Errorf("%s: the value is %+v, want the field limit of the record judged", op, agg.Where[0].Value)
		}
	}
}

func TestRecordTheActorIDNamesARecordOrNone(t *testing.T) {
	const uid, none = "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c", "00000000-0000-0000-0000-000000000000"
	fields := []Field{{Name: "owner", Kind: "ref"}}
	n, err := ParseNode([]byte(`{"field":"owner","eq":{"ref":"$actor.id"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{uid: uid, "mona": none, strings.ToUpper(uid): uid} {
		e := Env{At: time.Now(), Mode: ModeScope, Slots: map[string]Slot{
			Subject: {Fields: fields}, "actor": {Fields: []Field{{Name: "id", Kind: "string"}}, Rec: map[string]any{"id": id}},
		}}
		if err := n.Check(decl(e), ModeScope); err != nil {
			t.Fatal(err)
		}
		c, err := n.Bind(e)
		if err != nil {
			t.Fatal(err)
		}
		ws, err := model.Resource{Name: "r", Fields: []model.Field{{Name: "owner", Type: model.Ref}}}.Scope([]model.Cond{c})
		if err != nil || ws[0].Cmp != model.Eq || ws[0].Value != want {
			t.Errorf("%s binds %+v %v, want %s", id, ws, err, want)
		}
	}
}
