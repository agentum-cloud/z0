// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"

	"github.com/agentum-cloud/z0/internal/model"
)

// Approval is core's: a request to run one operation once, and the votes on it (docs/policy.md, "Approvals"). A policy row counts the votes
// of the request a write cites; core stamps what the votes are about, and the Hooks of internal/approval keep the rest. The permission table in
// force of each judges it; one with none is closed.

// approvalRequest is the request to run ONE operation of the app once, as it is written here: the operation, the record it acts on (and the
// version of it that the request is about), the body it must send, who made it, and when it ends.
type approvalRequest struct{ Schema }

// Fields lists the request. The Hook of the create stamps resource, record_version and authors; no client writes them.
func (approvalRequest) Fields() []Field {
	return []Field{
		String("operation").MaxLen(100).Immutable().Filter().Comment("The operationId of a write of the app that this request lets run once."),
		String("resource").MaxLen(40).HookSet().Filter().Comment("The resource of the operation; stamped by core."),
		String("record_id").MaxLen(36).Optional().Immutable().Filter().NotEdge().Comment("The record the operation acts on, of the resource named in resource; none for an operation on a collection. Not an edge: the resource varies, and the request outlives a delete of the record."),
		Int("record_version").Optional().HookSet().Comment("The version of the record when the request was made: any write of it after this voids the request; stamped by core."),
		JSON("input").Immutable().Comment("The body the run must send, in its prepared form; {} for an operation with no body. A member no answer may hold (a Secret field) shows as true."),
		String("reason").MaxLen(500).Optional().Immutable().Comment("Why the requester asks, in their own words, for whoever votes. It is no part of the input: core judges, matches and runs a request without it. An erase of a record that the request names takes it away."),
		JSON("secrets").Secret().HookSet().Optional().Comment("The one-way digests of the members of the input that no answer may hold (a Secret field, a hidden setting value): the input shows each as true; stamped by core, in no answer."),
		JSON("authors").HookSet().Comment("The ids of the requester, the agents it acted through and the makers of the records the input names: a vote of one of them counts as by_author; stamped by core."),
		Time("expires_at").Immutable().Comment("The instant after which the request cannot be voted on or run, by the database's clock."),
		Enum("status").Values(model.RequestOpen, model.RequestUsed, model.RequestCancelled).Default(model.RequestOpen).Strict().Filter().Comment("open; used: the run it names committed, set by core alone; cancelled."),
	}
}

// Hook: the one of internal/approval is set at assembly (judged), over this one, which only lets the schema check that the HookSet fields it
// leaves required have a Hook to give them a value.
func (approvalRequest) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// contains: an erase finds the requests that name a record by jsonb containment on the input (internal/postgres, namingInput), and by its
// record_id, whose index of the Filter leaves the deleted rows out: the full one serves it.
func (approvalRequest) contains() []string { return []string{"input"} }

func (approvalRequest) partials() []model.Index {
	return []model.Index{{Name: "approval_requests_record_id_all_idx", Columns: []string{"record_id"}}}
}

// Actions: cancel ends a request that is open. `used` has no action: core alone writes it, in the transaction of the run.
func (approvalRequest) Actions() []Action {
	return []Action{Act(model.ActionCancel).Sets("status", model.RequestCancelled).From(model.RequestOpen)}
}

// approval is one vote on a request. It is immutable: a vote is made and, while the request is open, withdrawn (deleted).
type approval struct{ Schema }

// Immutable: a vote is created, read and deleted, never written.
func (approval) Immutable() bool { return true }

// Fields lists the vote. The voter and the instant are the system fields created_by, created_via and created_at.
func (approval) Fields() []Field {
	return []Field{
		Enum("verdict").Values("approve", "reject"),
		Bool("by_author").HookSet().Comment("The voter's account meets the authors of the request; stamped by core."),
		String("reason").MaxLen(500).Optional(),
	}
}

// Hook: as approvalRequest's.
func (approval) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// Edges: the request voted on.
func (approval) Edges() []Edge {
	return []Edge{To("approval_request", approvalRequest{}).Immutable()}
}
