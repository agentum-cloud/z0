// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

// WarnHiddenSource depends on the current reader and the current table.
const WarnHiddenSource = "source_may_be_hidden"

// Requirement is one operation of the account of a flow. Written is the
// subset of Fields named by the write, as distinct from its outputs.
type Requirement struct {
	Phase, Resource, Operation string
	Fields, Written            []string
	Unsupported                bool
	Sources                    []RequirementSource
}

// RequirementSource locates one use in a definition. A trigger has no step.
type RequirementSource struct {
	StepID string `json:"step_id,omitempty"`
	Field  string `json:"field"`
}
