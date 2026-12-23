// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Conditions with inputs and aggregates, judged by the Go judge over a PostgreSQL store (which gives only Aggregate). The tests are named
// after the laws and the controls of Z0laws.Cond3.

package postgres_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var (
	exprApprovals = model.Resource{Name: "approval", Plural: "approvals", Fields: []model.Field{
		{Name: "refund", Type: model.Ref, Target: "refund", Optional: true},
		{Name: "n", Type: model.Int, Optional: true},
		{Name: "pin", Type: model.Int, Secret: true, Optional: true},
	}}
	exprRefunds = model.Resource{Name: "refund", Plural: "refunds", Fields: []model.Field{
		{Name: "amount", Type: model.Decimal, Precision: 10, Scale: 2, Optional: true},
		{Name: "limit", Type: model.Int, Optional: true},
	}}
)

const exprRefundID = "11111111-1111-4111-8111-111111111111"

func exprFieldsOf(r model.Resource) []condition.Field {
	var out []condition.Field
	for _, f := range r.Fields {
		out = append(out, condition.Field{Name: f.Name, Kind: model.Types[f.Type].Name, Secret: f.Secret, Scale: f.Scale})
	}
	return out
}

func exprEnv(inputs []condition.Input) condition.Env {
	return condition.Env{At: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC), Inputs: inputs, Slots: map[string]condition.Slot{
		condition.Subject:                  {Fields: exprFieldsOf(exprRefunds)},
		condition.ResourceSlot("approval"): {Fields: exprFieldsOf(exprApprovals)},
		"request":                          {Fields: []condition.Field{{Name: "writers", Kind: "[]string"}}, Rec: map[string]any{"writers": []any{"a", "b"}}},
	}}
}

func exprDeclOf(e condition.Env) map[string][]condition.Field {
	d := map[string][]condition.Field{}
	for k, s := range e.Slots {
		d[k] = s.Fields
	}
	return d
}

// judgeExpr binds doc under inputs and judges rec against a store whose approvals of exprRefundID hold ns (nil is NULL).
func judgeExpr(t *testing.T, inputs, doc string, rec model.Record, ns ...any) model.Tri {
	t.Helper()
	var in []condition.Input
	if inputs != "" {
		var err error
		if in, err = condition.ParseInputs([]byte(inputs)); err != nil {
			t.Fatalf("%s: %v", inputs, err)
		}
	}
	n, err := condition.ParseNode([]byte(doc))
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	e := exprEnv(in)
	if err := n.Check(exprDeclOf(e), in...); err != nil {
		t.Fatalf("%s: check: %v", doc, err)
	}
	c, err := n.Bind(e)
	if err != nil {
		t.Fatalf("%s: bind: %v", doc, err)
	}
	rs := model.Link([]model.Resource{exprApprovals, exprRefunds})
	ws, err := rs[1].Scope([]model.Cond{c})
	if err != nil {
		t.Fatalf("%s: scope: %v", doc, err)
	}
	var out model.Tri
	err = testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
		refund := model.NewRecord(model.Record{}, model.Stamp{})
		refund["id"] = exprRefundID
		if err := tx.Insert("refund", refund); err != nil {
			return err
		}
		for i, v := range ns {
			row := model.NewRecord(model.Record{"refund": exprRefundID}, model.Stamp{})
			row["id"] = "00000000-0000-4000-8000-00000000000" + string(rune('a'+i))
			if v != nil {
				row["n"] = json.Number(v.(string))
			}
			if err := tx.Insert("approval", row); err != nil {
				return err
			}
		}
		var err error
		out, err = model.Eval(tx, ws[0], rec)
		return err
	})
	if err != nil {
		t.Fatalf("%s: eval: %v", doc, err)
	}
	return out
}

const exprOfRecord = `"where":{"field":"refund","eq":{"ref":"$record.id"}}`

func exprAgg(fn string) string {
	field := `"field":"n",`
	if fn == "count" {
		field = ""
	}
	return `[{"name":"x","value":{"` + fn + `":{"resource":"approval",` + field + exprOfRecord + `}}}]`
}

func exprRec(amount any) model.Record {
	return model.Record{"id": exprRefundID, "amount": amount, "limit": json.Number("7")}
}

const exprIsNull = `{"field":"$input.x","eq":null}`

func TestDivZeroBreaks(t *testing.T) {
	t.Parallel()
	for _, value := range []string{
		`{"/":[1,0]}`,                        // closed: folded
		`{"/":[{"ref":"$record.amount"},0]}`, // open
		`{"/":[null,0]}`,                     // a NULL divided by zero cannot be computed either
		`{"+":[{"/":[1,0]},1]}`,              // a failure stays one
		`{"*":[null,{"/":[{"ref":"$record.amount"},{"-":[1,1]}]}]}`,
	} {
		in := `[{"name":"x","value":` + value + `}]`
		for _, doc := range []string{exprIsNull, `{"field":"$input.x","ne":null}`, `{"field":"$input.x","eq":1}`, `{"field":"amount","eq":{"ref":"$input.x"}}`} {
			if got := judgeExpr(t, in, doc, exprRec("3.00")); got != model.TriUnknown {
				t.Errorf("%s %s: %v, want unknown", value, doc, got)
			}
		}
	}
	// x / NULL is NULL, which eq null reads as TRUE
	if got := judgeExpr(t, `[{"name":"x","value":{"/":[1,null]}}]`, exprIsNull, exprRec(nil)); got != model.TriTrue {
		t.Errorf("1/NULL eq null: %v", got)
	}
}

func TestEvC(t *testing.T) {
	t.Parallel()
	const in = `[{"name":"third","value":{"/":[1,3]}},{"name":"neg","value":{"/":[-1,3]}},
		{"name":"sum","value":{"+":[{"ref":"$record.amount"},{"ref":"$record.limit"}]}},
		{"name":"reads","value":{"ref":"$input.later"}},{"name":"later","value":1},{"name":"who","value":"b"}]`
	for doc, want := range map[string]model.Tri{
		`{"field":"amount","eq":{"+":[1,2]}}`:                                       model.TriTrue,
		`{"field":"$input.third","eq":0.333333333333}`:                              model.TriTrue,
		`{"field":"$input.third","eq":{"/":[-1,-3]}}`:                               model.TriTrue,
		`{"field":"$input.neg","eq":-0.333333333333}`:                               model.TriTrue, // toward zero
		`{"field":"$input.sum","eq":10}`:                                            model.TriTrue,
		`{"field":"limit","gt":{"ref":"$input.sum"}}`:                               model.TriFalse,
		`{"field":"$input.sum","in":[1,{"+":[{"ref":"$input.sum"},0]}]}`:            model.TriTrue,
		`{"field":"$input.sum","not_in":[1,{"/":[1,0]}]}`:                           model.TriUnknown,
		`{"field":"$input.reads","eq":null}`:                                        model.TriUnknown, // null_story: it reads one declared after it
		`{"field":"$input.later","eq":1}`:                                           model.TriTrue,
		`{"field":"$request.writers","has":{"ref":"$input.who"}}`:                   model.TriTrue,
		`{"field":"$request.writers","lacks":{"ref":"$input.who"}}`:                 model.TriFalse,
		`{"any":[{"field":"$input.sum","lt":0},{"field":"$input.third","gt":0.3}]}`: model.TriTrue,
		`{"field":"$input.sum","eq":{"ref":"$input.sum"}}`:                          model.TriTrue,
	} {
		if got := judgeExpr(t, in, doc, exprRec("3.00")); got != want {
			t.Errorf("%s: %v, want %v", doc, got, want)
		}
	}
}

func TestAggMeetsNull(t *testing.T) { // SkipNullBreaks: the sum over a NULL is not the sum of the rest; no min, max, mean or median of none
	t.Parallel()
	for _, fn := range []string{"sum", "min", "max", "mean", "median"} {
		for _, ns := range [][]any{{"1", nil}, {}} {
			if fn == "sum" && len(ns) == 0 {
				continue // the sum of none is 0: TestCountEmpty
			}
			for _, doc := range []string{exprIsNull, `{"field":"$input.x","gte":0}`} {
				if got := judgeExpr(t, exprAgg(fn), doc, exprRec(nil), ns...); got != model.TriUnknown {
					t.Errorf("%s of %v, %s: %v, want unknown", fn, ns, doc, got)
				}
			}
		}
	}
}

func TestCountEmpty(t *testing.T) {
	t.Parallel()
	if got := judgeExpr(t, exprAgg("count"), `{"field":"$input.x","eq":0}`, exprRec(nil)); got != model.TriTrue {
		t.Errorf("count of none: %v", got)
	}
	if got := judgeExpr(t, exprAgg("count"), `{"field":"$input.x","eq":2}`, exprRec(nil), "1", nil); got != model.TriTrue {
		t.Errorf("count counts a row with a NULL: %v", got)
	}
	// Cond3 empty_sum_zero: the sum of none is 0, so a deny row "sum gt 0" is FALSE, not unknown
	for doc, want := range map[string]model.Tri{`{"field":"$input.x","eq":0}`: model.TriTrue, exprIsNull: model.TriFalse, `{"field":"$input.x","gt":0}`: model.TriFalse} {
		if got := judgeExpr(t, exprAgg("sum"), doc, exprRec(nil)); got != want {
			t.Errorf("sum of none, %s: %v, want %v", doc, got, want)
		}
	}
}

func TestAggOf(t *testing.T) {
	t.Parallel()
	for fn, want := range map[string]string{"sum": "10", "min": "1", "max": "4", "mean": "2.5", "median": "2.5"} {
		if got := judgeExpr(t, exprAgg(fn), `{"field":"$input.x","eq":`+want+`}`, exprRec(nil), "4", "1", "3", "2"); got != model.TriTrue {
			t.Errorf("%s: not %s", fn, want)
		}
	}
}

// ins_agree: an input reads the ones before it, inside an aggregate's where too, and its $record stays the record judged.
func TestInsAgree(t *testing.T) {
	t.Parallel()
	in := `[{"name":"cap","value":{"-":[{"ref":"$record.limit"},5]}},
		{"name":"x","value":{"count":{"resource":"approval","where":{"all":[{"field":"refund","eq":{"ref":"$record.id"}},
			{"field":"n","lte":{"ref":"$input.cap"}},{"field":"n","lt":{"ref":"$record.limit"}}]}}}},
		{"name":"y","value":{"sum":{"resource":"approval","field":"n","where":{"field":"n","gt":{"ref":"$input.x"}}}}}]`
	if got := judgeExpr(t, in, `{"field":"$input.x","eq":2}`, exprRec(nil), "1", "2", "3"); got != model.TriTrue {
		t.Errorf("count: %v", got)
	}
	if got := judgeExpr(t, in, `{"field":"$input.y","eq":3}`, exprRec(nil), "1", "2", "3"); got != model.TriTrue {
		t.Errorf("nested: %v", got)
	}
}
