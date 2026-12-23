// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

func tableCatalogue() decision.App {
	refund := model.Resource{Name: "refund", Plural: "refunds", Fields: []model.Field{fieldOf("amount", model.Int), fieldOf("note", model.String),
		fieldOf("title", model.String), {Name: "status", Type: model.String, Enum: []string{"new", "paid"}}},
		Actions: []model.Action{{Name: "approve", Field: "status", To: "paid", From: []string{"new"}}}}
	approval := model.Resource{Name: "refund_approval", Plural: "refund_approvals", Fields: []model.Field{{Name: "refund_id", Type: model.Ref, Target: "refund", Filter: true},
		fieldOf("refund_version", model.Int)}}
	return decision.AppOf(model.Link([]model.Resource{refund, approval}))
}

type refundSchema struct{ z0.Schema }

func (refundSchema) Fields() []z0.Field { return []z0.Field{z0.Int("amount")} }

func table(inputs, rows string) string {
	if inputs != "" {
		inputs = `"inputs":` + inputs + `,`
	}
	return `{"hit":"PRIORITY",` + inputs +
		`"outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + rows + `]}`
}

func parsed(t *testing.T, s string) decision.Table {
	t.Helper()
	return Checked(t, tableCatalogue(), "refund", s)
}

// prio_spec: deny wins, and the fields of every allow row that matches are joined.
func TestPrioSpec(t *testing.T) {
	t.Parallel()
	d := parsed(t, table("", `
		{"key":"note","when":{"field":"$request.action","in":["get","patch"]},"then":{"effect":"allow","fields":["note"]}},
		{"key":"small","when":{"field":"amount","lte":500},"then":{"effect":"allow","fields":["title"]}},
		{"key":"paid","when":{"all":[{"field":"$old.status","eq":"paid"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"deny"}}`))
	cat := tableCatalogue()
	c := decision.Compile(cat, cat.Resources["refund"], d)
	patch := func(status string, changed ...string) z0.Request {
		old, new := map[string]any{"status": status}, map[string]any{"status": status}
		for _, name := range changed {
			new[name] = "x"
		}
		return z0.Request{Resource: "refund", Op: z0.OpPatch, Old: old, New: new}
	}
	for _, x := range []struct {
		req    z0.Request
		amount string
		want   bool
	}{
		{patch("new", "note"), "900", true},
		{patch("new", "title"), "900", false},
		{patch("new", "note", "title"), "100", true},
		{patch("new", "note", "title"), "900", false},
		{patch("new", "amount"), "100", false},
		{patch("paid", "note"), "100", false},
	} {
		a, err := onTable(d).Eval(cat, nil, x.req, decision.Credential{}, map[string]any{"amount": json.Number(x.amount)})
		if err != nil || a.Allow != x.want {
			t.Fatalf("%v %s: %+v %v, want %v", x.req.New, x.amount, a, err, x.want)
		}
		f, all, ok, _, err := onPlan(c).Scope(x.req, decision.Credential{})
		if err != nil {
			t.Fatal(err)
		}
		got := ok && all
		if ok && !all {
			if got, err = z0.Match(refundSchema{}, f, map[string]any{"amount": json.Number(x.amount)}); err != nil {
				t.Fatal(err)
			}
		}
		if got != x.want {
			t.Fatalf("%v %s: the compiled rule says %v, want %v", x.req.New, x.amount, got, x.want)
		}
	}
}

// decide_spec: the check of a permission table.
func TestDecideSpec(t *testing.T) {
	t.Parallel()
	approvals := `[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"all":[
		{"field":"refund_id","eq":{"ref":"$record.id"}},{"field":"refund_version","eq":{"ref":"$old.version"}}]}}}}]`
	d := parsed(t, table(approvals, `{"key":"large","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.approvals","gte":2}]},"then":{"effect":"allow"}}`))
	if c := decision.Compile(tableCatalogue(), tableCatalogue().Resources["refund"], d); len(HealthOf(c)) != 0 {
		t.Fatal(HealthOf(c))
	}
	for name, doc := range map[string]string{
		"another hit":              strings.Replace(table("", ""), "PRIORITY", "FIRST", 1),
		"allow before deny":        strings.Replace(table("", ""), `["deny","allow"]`, `["allow","deny"]`, 1),
		"default allow":            strings.Replace(table("", ""), `"default":{"effect":"deny"}`, `"default":{"effect":"allow"}`, 1),
		"unknown action":           table("", `{"key":"a","when":{"field":"$request.action","eq":"aprove"},"then":{"effect":"deny"}}`),
		"unknown enum":             table("", `{"key":"a","when":{"field":"$new.status","eq":"gone"},"then":{"effect":"deny"}}`),
		"exists in a row":          table("", `{"key":"a","when":{"exists":{"resource":"refund_approval","field":"refund_id","where":[]}},"then":{"effect":"allow"}}`),
		"fields on a deny":         table("", `{"key":"a","then":{"effect":"deny","fields":["note"]}}`),
		"policy table in an input": table(strings.Replace(approvals, "refund_approval", "policy_version", 1), ""),
		"no such field":            table("", `{"key":"a","when":{"field":"nope","eq":1},"then":{"effect":"allow"}}`),
	} {
		if err := CheckOnly(tableCatalogue(), "refund", doc); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}
