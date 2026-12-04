// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

func tableCatalogue() Catalogue {
	field := func(name, kind string, enum ...string) Field { return Field{Name: name, Kind: kind, Enum: enum} }
	return Catalogue{
		"refund": {Name: "refund", Actions: []string{"get", "list", "update", "patch", "approve"}, Fields: map[string]Field{
			"id": field("id", "ref"), "version": field("version", "int"), "amount": field("amount", "int"), "note": field("note", "string"), "title": field("title", "string"),
			"status": field("status", "string", "new", "paid")}},
		"refund_approval": {Name: "refund_approval", Actions: []string{"create"}, Fields: map[string]Field{"refund_id": field("refund_id", "ref"),
			"refund_version": field("refund_version", "int")}},
	}
}

type refundSchema struct{ z0.Schema }

func (refundSchema) Fields() []z0.Field { return []z0.Field{z0.Int("amount")} }

func table(inputs, rows string) string {
	if inputs != "" {
		inputs = `"inputs":` + inputs + `,`
	}
	return `{"schema":1,"meta":` + metaJSON + `,"tables":[{"key":"t","resource":"refund","hit":"PRIORITY",` + inputs +
		`"outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + rows + `]}]}`
}

func parsed(t *testing.T, s string) Document {
	t.Helper()
	d, err := ParseDocument([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(tableCatalogue()); err != nil {
		t.Fatal(err)
	}
	return d
}

// prio_spec: deny wins, and the fields of every allow row that matches are joined.
func TestPrioSpec(t *testing.T) {
	d := parsed(t, table("", `
		{"key":"note","when":{"field":"$request.action","in":["get","patch"]},"then":{"effect":"allow","fields":["note"]}},
		{"key":"small","when":{"field":"amount","lte":500},"then":{"effect":"allow","fields":["title"]}},
		{"key":"paid","when":{"all":[{"field":"$old.status","eq":"paid"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"deny"}}`))
	cat := tableCatalogue()
	c := Compile(d, cat, "")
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
		a, err := d.Eval(cat, nil, x.req, map[string]any{"amount": json.Number(x.amount)})
		if err != nil || a.Allow != x.want {
			t.Fatalf("%v %s: %+v %v, want %v", x.req.New, x.amount, a, err, x.want)
		}
		f, all, ok, _, err := c.plans["refund"].scope(x.req, Credential{})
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
	approvals := `[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"all":[
		{"field":"refund_id","eq":{"ref":"$record.id"}},{"field":"refund_version","eq":{"ref":"$old.version"}}]}}}}]`
	d := parsed(t, table(approvals, `{"key":"large","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.approvals","gte":2}]},"then":{"effect":"allow"}}`))
	if c := Compile(d, tableCatalogue(), ""); len(c.Health) != 0 {
		t.Fatal(c.Health)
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
		d, err := ParseDocument([]byte(doc))
		if err == nil {
			err = d.Validate(tableCatalogue())
		}
		if err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

// The request-only reading of a row, which the lock-out helpers ask.
func TestKnownRows(t *testing.T) {
	d := parsed(t, table("", `
		{"key":"agent","when":{"all":[{"field":"$request.kind","eq":"agent"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"deny"}},
		{"key":"people","when":{"any":[{"field":"$request.kind","eq":"person"},{"all":[{"field":"$request.kind","eq":"service"},{"field":"amount","gt":1}]}]},"then":{"effect":"allow"}}`))
	c := Compile(d, tableCatalogue(), "")
	get := func(kind z0.Kind) z0.Request {
		return z0.Request{Resource: "refund", Op: z0.OpGet, Actor: "a", Kind: kind}
	}
	p := c.plans["refund"]
	var got []bool
	for _, k := range []z0.Kind{z0.KindAgent, z0.KindPerson, z0.KindService, z0.KindSystem} {
		f := factsOf(get(k), p.res, Credential{})
		got = append(got, p.denyFires(f), p.allowMayMatch(f))
	}
	if want := []bool{true, false, false, true, false, true, false, false}; !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
