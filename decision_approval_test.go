// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "reflect"

// DecisionApproval is the approval of a version as an app declares it (18.21): core keeps no approval resource, so a test that needs one
// declares this one, with an edge to [DecisionVersion]. Its rows are the app's: the version check, four eyes and withdrawal are tables.
type DecisionApproval struct{ Schema }

// Immutable: an approval is never changed; a later version is approved by a new one.
func (DecisionApproval) Immutable() bool { return true }

// Fields lists the approval.
func (DecisionApproval) Fields() []Field {
	return []Field{
		Int("record_version").Immutable(),
		String("reason").MaxLen(500).Optional().Immutable(),
	}
}

// Edges: the version approved.
func (DecisionApproval) Edges() []Edge {
	return []Edge{To("decision_version", DecisionVersion{}).Immutable()}
}

// Indexes: one approval for each version, content and actor.
func (DecisionApproval) Indexes() []Index {
	return []Index{Unique("decision_version", "record_version", "created_by")}
}

func init() { rowsOf[reflect.TypeOf(DecisionApproval{})] = "[" + allowRow + "]" }
