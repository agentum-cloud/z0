// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package company checks the approval tables of the trial's company app (z0-trial examples/company) against its schema: the tables the
// old bounds refused, counted per action, save.
package company

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

type (
	Department     struct{ z0.Schema }
	Membership     struct{ z0.Schema }
	ApprovalLimit  struct{ z0.Schema }
	Refund         struct{ z0.Schema }
	RefundApproval struct{ z0.Schema }
	Document       struct{ z0.Schema }
	Share          struct{ z0.Schema }
)

func (Document) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }
func (Document) Edges() []z0.Edge   { return []z0.Edge{z0.To("department", Department{})} }
func (Share) Fields() []z0.Field {
	return []z0.Field{z0.String("user").MaxLen(100).Optional().Filter(), z0.Enum("level").Values("view", "edit").Default("view").Optional()}
}
func (Share) Edges() []z0.Edge {
	return []z0.Edge{z0.To("document", Document{}), z0.To("department", Department{}).Optional()}
}

func (Department) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }
func (Department) Edges() []z0.Edge {
	return []z0.Edge{z0.To("parent", Department{}).Optional().Ref("children")}
}

func (Membership) Fields() []z0.Field {
	return []z0.Field{z0.String("user").MaxLen(100).Filter(), z0.Enum("role").Values("member", "lead", "manager").Default("member")}
}
func (Membership) Edges() []z0.Edge       { return []z0.Edge{z0.To("department", Department{})} }
func (Membership) Indexes() []z0.Index    { return []z0.Index{z0.Unique("user", "department")} }
func (ApprovalLimit) Edges() []z0.Edge    { return []z0.Edge{z0.To("department", Department{})} }
func (ApprovalLimit) Indexes() []z0.Index { return []z0.Index{z0.Unique("department", "role")} }
func (ApprovalLimit) Fields() []z0.Field {
	return []z0.Field{z0.Enum("role").Values("member", "lead", "manager"), z0.Int("amount").Min(0)}
}

func (Refund) Fields() []z0.Field {
	return []z0.Field{z0.String("title").MaxLen(200), z0.Int("amount").Min(1),
		z0.Enum("status").Values("pending", "approved").Default("pending").Strict().Filter()}
}
func (Refund) Edges() []z0.Edge { return []z0.Edge{z0.To("department", Department{})} }
func (Refund) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("pending")}
}

func (RefundApproval) Fields() []z0.Field { return []z0.Field{z0.Int("amount").Min(1)} }
func (RefundApproval) Edges() []z0.Edge {
	return []z0.Edge{z0.To("refund", Refund{}), z0.To("department", Department{})}
}

// The approval table as the trial first wrote it, the table in force, and the table in force with the row of an approver who withdraws
// while pending or of one who approves through an agent: the old bounds (8 reads, 64 conditions for every row) refused each but the one in
// force; per action they save.
//
//testhygiene:serial writes decision.Assembled (catalogue), package state other tests share
func TestTheTrialsApprovalTablesSave(t *testing.T) {
	cat := catalogue(t)
	inForce := read(t, "refund_approval")
	with := func(row string) string { return strings.Replace(inForce, `"rows": [`, `"rows": [`+row+`,`, 1) }
	for name, table := range map[string]string{
		"too-big":   read(t, "refund_approval-too-big"),
		"in force":  inForce,
		"+withdraw": with(`{"key": "withdraw-while-pending", "when": {"all": [{"field": "$request.action", "in": ["delete"]}, {"field": "$input.matches", "gte": 1}]}, "then": {"effect": "allow"}}`),
		"+direct":   with(`{"key": "not-through-an-agent", "when": {"all": [{"field": "$request.action", "in": ["create"]}, {"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}]}, "then": {"effect": "deny"}}`),
	} {
		if !strings.Contains(table, "refund") || table == inForce && name != "in force" {
			t.Fatalf("%s: the table did not change", name)
		}
		if _, err := decision.CheckDecisionTable(cat, "refund_approval", []byte(table)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// catalogue is the app of the trial's company schemas as the judge checks a table against it. The judge is built before the store is
// opened and the catalogue needs no store: z0.New gets a pool that answers nobody, and its "the database does not answer" is dropped.
func catalogue(t *testing.T) decision.App {
	t.Helper()
	nobody, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1") // lazy: no connection is made here
	if err != nil {
		t.Fatal(err)
	}
	defer nobody.Close()
	var j *decision.Judge
	decision.Assembled = func(built *decision.Judge) { j = built }
	app, err := z0.New([]z0.Interface{Department{}, Membership{}, ApprovalLimit{}, Refund{}, RefundApproval{}, Document{}, Share{}},
		z0.WithPool(nobody))
	decision.Assembled = nil
	if app != nil {
		app.Close()
	}
	if j == nil {
		t.Fatal(errors.Join(errors.New("z0.New built no judge"), err))
	}
	return j.App()
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 15.7 S12: a NULL a condition does not decide loses access without notice, so the save warns null_unguarded (never refuses): the
// trial's naive share count once, at its where; the guarded document table, a deny row that decides the NULL, and an allow row never.
//
//testhygiene:serial writes decision.Assembled (catalogue), package state other tests share
func TestANullNoSiblingDecidesIsWarnedAtSave(t *testing.T) {
	cat := catalogue(t)
	nulls := func(resource, table string) (ws []decision.Warning) {
		t.Helper()
		d, err := decision.CheckDecisionTable(cat, resource, []byte(table))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range d.Warnings {
			if w.Code == "null_unguarded" {
				ws = append(ws, w)
			}
		}
		return ws
	}
	ws := nulls("document", read(t, "document-naive-share"))
	if len(ws) != 1 || !strings.HasPrefix(ws[0].Pointer, "/inputs/5/value/count/where/") || !strings.Contains(ws[0].Detail, "user") {
		t.Fatalf("the naive share: want one null_unguarded at /inputs/5/value/count/where/..., got %+v", ws)
	}
	if ws := nulls("document", read(t, "document")); len(ws) != 0 {
		t.Fatalf("the guarded document table warns: %+v", ws)
	}
	table := func(effect, when string) string {
		return `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"all","then":{"effect":"allow"}},{"key":"r","when":` + when + `,"then":{"effect":"` + effect + `"}}]}`
	}
	agent := `{"field":"created_via","ne":{"ref":"$actor.id"}}`
	if ws := nulls("document", table("deny", agent)); len(ws) != 1 || ws[0].Pointer != "/rows/1/when" {
		t.Fatalf("a deny row on created_via: want one null_unguarded at /rows/1/when, got %+v", ws)
	}
	// an Optional field with a Default can still be NULL (a patch sets it null); only a field that is not Optional is never NULL
	if ws := nulls("share", table("deny", `{"field":"level","ne":"edit"}`)); len(ws) != 1 || !strings.Contains(ws[0].Detail, "level") {
		t.Fatalf("a deny row on share.level (Optional, Default view): want one null_unguarded, got %+v", ws)
	}
	for name, c := range map[string]struct{ effect, when string }{
		"an allow row":           {"allow", agent},
		"any[eq null, ne actor]": {"deny", `{"any":[{"field":"created_via","eq":null},` + agent + `]}`},
		"all[ne null, ne actor]": {"deny", `{"all":[{"field":"created_via","ne":null},` + agent + `]}`},
	} {
		if ws := nulls("document", table(c.effect, c.when)); len(ws) != 0 {
			t.Errorf("%s warns: %+v", name, ws)
		}
	}
	// a not is opaque (18.20): what a sibling decides does not reach inside it, and what it decides inside does not come out
	if ws := nulls("document", table("deny", `{"not":`+agent+`}`)); len(ws) != 1 || ws[0].Pointer != "/rows/1/when/not" {
		t.Fatalf("a deny row on not(created_via ne actor): want one null_unguarded at /rows/1/when/not, got %+v", ws)
	}
	if ws := nulls("document", table("deny", `{"all":[{"field":"created_via","ne":null},{"not":{"any":[`+agent+`]}}]}`)); len(ws) != 1 || ws[0].Pointer != "/rows/1/when/all/1/not/any/0" {
		t.Fatalf("an ne null sibling does not guard a not any[...]: want one null_unguarded at /rows/1/when/all/1/not/any/0, got %+v", ws)
	}
	if ws := nulls("document", table("deny", `{"not":{"any":[{"field":"created_via","eq":null},`+agent+`]}}`)); len(ws) != 0 {
		t.Errorf("not any[eq null, ne actor] decides the NULL inside the not and warns: %+v", ws)
	}
	// a read under a deny row: the text never offers `ne null` as a plain fix, it says it may lift the deny
	under := `{"hit":"PRIORITY","inputs":[{"name":"n","value":{"count":{"resource":"share","where":{"all":[{"field":"document_id","eq":{"ref":"$record.id"}},{"field":"user","ne":{"ref":"$actor.id"}}]}}}}],` +
		`"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"all","then":{"effect":"allow"}},` +
		`{"key":"r","when":{"field":"$input.n","gt":0},"then":{"effect":"deny"}}]}`
	if ws := nulls("document", under); len(ws) != 1 || !strings.Contains(ws[0].Detail, "may lift the deny") {
		t.Fatalf("a read under a deny row: %+v", ws)
	}
}
