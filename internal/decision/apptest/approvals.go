// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import "github.com/agentum-cloud/z0"

// DecisionApproval is the approval of a version as an app declares it (18.21): core keeps no approval resource. record_version is the
// version of the record the approver read; deleting an approval withdraws it. It is repeated in testdata/ddldecisions (which imports this one).
type DecisionApproval struct{ z0.Schema }

// Immutable: an approval is never changed; a later version is approved by a new one.
func (DecisionApproval) Immutable() bool { return true }

// Fields lists the approval.
func (DecisionApproval) Fields() []z0.Field {
	return []z0.Field{z0.Int("record_version").Immutable(), z0.String("reason").MaxLen(500).Optional().Immutable()}
}

// Edges: the version approved.
func (DecisionApproval) Edges() []z0.Edge {
	return []z0.Edge{z0.To("decision_version", z0.DecisionVersion{}).Immutable()}
}

// Indexes: one approval for each version, content and actor.
func (DecisionApproval) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("decision_version", "record_version", "created_by")}
}

// one is the aggregate of an approval row: the count of the records of resource that satisfy the all of where.
func one(resource, where string) string {
	return `{"count":{"resource":"` + resource + `","where":{"all":[` + where + `]}}}`
}

const accounts = `{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}` // the actor and the agent behind them

// ApprovalsSeed is the permission table of decision_approval an app puts in force: owners create and withdraw; only people and agents approve;
// 403 stale-version unless the version is at the record_version read and not discarded; a writer of the version (the actor or the agent
// behind them) does not approve it; one eye for each account (an approval already made of that content by the actor or by the agent behind them, as maker or as chain, counts).
var ApprovalsSeed = []byte(`[{"name":"decision-approvals-access","resource":"decision_approval","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},` +
	`"inputs":[` +
	`{"name":"current","value":` + one("decision_version", `{"field":"id","eq":{"ref":"$new.decision_version_id"}},{"field":"version","eq":{"ref":"$new.record_version"}},{"field":"status","ne":"discarded"}`) + `},` +
	`{"name":"writers","value":` + one("decision_version", `{"field":"id","eq":{"ref":"$new.decision_version_id"}},{"field":"writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}`) + `},` +
	`{"name":"same","value":` + one("decision_approval", `{"field":"decision_version_id","eq":{"ref":"$new.decision_version_id"}},{"field":"record_version","eq":{"ref":"$new.record_version"}},`+
	`{"any":[{"field":"created_by","in":`+accounts+`},{"field":"created_via","intersects":`+accounts+`}]}`) + `}],` +
	`"rows":[` +
	`{"key":"owners","when":{"all":[{"field":"$request.action","in":["get","list","create","delete"]},{"field":"$actor.id","in":["@owners"]}]},"then":{"effect":"allow"}},` +
	`{"key":"people-and-agents-approve","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$request.kind","not_in":["person","agent"]}]},"then":{"effect":"deny"}},` +
	`{"key":"only-its-creator-withdraws","when":{"all":[{"field":"$request.action","in":["delete"]},{"field":"created_by","ne":{"ref":"$actor.id"}}]},"then":{"effect":"deny"}},` +
	`{"key":"stale-version","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$input.current","ne":1}]},"then":{"effect":"deny"}},` +
	`{"key":"a-writer-does-not-approve","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$input.writers","gte":1}]},"then":{"effect":"deny"}},` +
	`{"key":"one-eye-per-account","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$input.same","gte":1}]},"then":{"effect":"deny"}}]}}]`)
