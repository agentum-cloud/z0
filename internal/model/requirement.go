// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

// Requirement is one operation of the account of a flow. Written is the
// subset of Fields named by the write, as distinct from its outputs.
type Requirement struct {
	Phase, Resource, Operation string
	Fields, Written            []string
	Unsupported                bool
}
