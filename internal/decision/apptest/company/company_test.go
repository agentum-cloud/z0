// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package company checks the approval tables of the trial's company app (z0-trial examples/company) against its schema: the tables the
// old bounds refused, counted per action, save.
package company

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

type (
	Department     struct{ z0.Schema }
	Membership     struct{ z0.Schema }
	ApprovalLimit  struct{ z0.Schema }
	Refund         struct{ z0.Schema }
	RefundApproval struct{ z0.Schema }
)

func (Department) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }
func (Department) Edges() []z0.Edge {
	return []z0.Edge{z0.To("parent", Department{}).Optional().Ref("children")}
}

func (Membership) Fields() []z0.Field {
	return []z0.Field{z0.String("user").MaxLen(100).Filter(), z0.Enum("role").Values("member", "lead", "manager").Default("member").Optional()}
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
func (Refund) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("approve", "status", "approved").From("pending")}
}

func (RefundApproval) Fields() []z0.Field { return []z0.Field{z0.Int("amount").Min(1)} }
func (RefundApproval) Edges() []z0.Edge {
	return []z0.Edge{z0.To("refund", Refund{}), z0.To("department", Department{})}
}

// The approval table as the trial first wrote it, the table in force, and the table in force with the row of an approver who withdraws
// while pending or of one who approves through an agent: the old bounds (8 reads, 64 conditions for every row) refused each but the one in
// force; per action they save.
func TestTheTrialsApprovalTablesSave(t *testing.T) {
	var j *decision.Judge
	decision.Assembled = func(built *decision.Judge) { j = built }
	app, err := z0.New([]z0.Interface{Department{}, Membership{}, ApprovalLimit{}, Refund{}, RefundApproval{}}, z0.InMemory(), z0.WithDecisionTables(nil))
	decision.Assembled = nil
	if app != nil {
		app.Close()
	}
	if err == nil && j == nil {
		err = errors.New("z0.New built no judge")
	}
	if err != nil {
		t.Fatal(err)
	}
	cat := j.App()
	read := func(name string) string {
		b, err := os.ReadFile("testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	inForce := read("refund_approval")
	with := func(row string) string { return strings.Replace(inForce, `"rows": [`, `"rows": [`+row+`,`, 1) }
	for name, table := range map[string]string{
		"too-big":   read("refund_approval-too-big"),
		"in force":  inForce,
		"+withdraw": with(`{"key": "withdraw-while-pending", "when": {"all": [{"field": "$request.action", "in": ["delete"]}, {"field": "$input.matches", "gte": 1}]}, "then": {"effect": "allow"}}`),
		"+direct":   with(`{"key": "not-through-an-agent", "when": {"all": [{"field": "$request.action", "in": ["create"]}, {"field": "$actor.direct", "eq": false}]}, "then": {"effect": "deny"}}`),
	} {
		if !strings.Contains(table, "refund") || table == inForce && name != "in force" {
			t.Fatalf("%s: the table did not change", name)
		}
		if _, err := decision.CheckDecisionTable(cat, "refund_approval", []byte(table)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
