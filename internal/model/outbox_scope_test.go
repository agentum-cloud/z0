// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// G7 H1: a permission table that reads the rows of the outbox (a count, a list of values) is refused when it is made, not met at run time:
// no SERIALIZABLE transaction reads z0_outbox, and a rule's aggregate runs inside the write it judges. The same aggregate over another resource is fine.
func TestAScopeThatReadsTheOutboxIsRefused(t *testing.T) {
	t.Parallel()
	outbox := model.Resource{Name: "outbox_message", Plural: model.OutboxViewName, ReadOnly: true, Fields: []model.Field{{Name: "handler", Type: model.String, MaxLength: 100}}}
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "handler", Type: model.String, MaxLength: 100}}}
	note.Peers = map[string]model.Resource{"note": note, "outbox_message": outbox}
	if !outbox.OnOutbox() || note.OnOutbox() {
		t.Fatalf("OnOutbox: outbox_message %v, note %v", outbox.OnOutbox(), note.OnOutbox())
	}
	if (model.Resource{Name: "mine", Plural: model.OutboxViewName}).OnOutbox() { // D-L1: only core's ReadOnly view is the outbox
		t.Error("OnOutbox is true for a resource that is not ReadOnly and has the plural of the view")
	}
	count := func(resource string) model.Cond {
		return model.CondExpr("", &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: resource}, model.Gte, &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "1"})
	}
	values := func(resource string) model.Cond {
		return model.CondExpr("handler", nil, model.In, &model.Expr{Op: model.ExprValues, Field: "handler", Resource: resource})
	}
	for name, mk := range map[string]func(string) model.Cond{"a count": count, "a list of values": values} {
		if _, err := note.Scope([]model.Cond{mk("note")}); err != nil {
			t.Errorf("%s over note: %v", name, err)
		}
		if _, err := note.Scope([]model.Cond{mk("outbox_message")}); err == nil || !strings.Contains(err.Error(), "outbox") {
			t.Errorf("%s over outbox_message: %v, want a refusal that names the outbox", name, err)
		}
	}
}
