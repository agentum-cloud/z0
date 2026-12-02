// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

// OperatorLogTable is the table of what the operator did outside the API (`<app> settings force`). It exists only in an app
// that stores its settings in a resource. A row holds digests, never a value.
var OperatorLogTable = Table{
	Name: "z0_operator_log",
	Columns: []Column{
		{"id", "uuid", false}, {"at", "timestamptz", false}, {"actor", "text", false}, {"kind", "text", false}, {"action", "text", false},
		{"key", "text", false}, {"old_digest", "text", true}, {"new_digest", "text", true}, {"reason", "text", false}, {"request_id", "text", true},
	},
	PrimaryKey: []string{"id"},
	Indexes:    []Index{{Name: "z0_operator_log_at_idx", Columns: []string{"at", "id"}}},
}

// OperatorLogRow is one row of OperatorLogTable. Actor is always "operator" and Kind "system".
type OperatorLogRow struct {
	ID, Actor, Kind, Action, Key string
	At                           time.Time
	OldDigest, NewDigest         string // hex SHA-256 of the stored text, "" when there was none
	Reason, RequestID            string
}

// OperatorLogTx is the part of a Tx that keeps the operator log.
type OperatorLogTx interface {
	// AppendOperatorLog writes one row in this transaction.
	AppendOperatorLog(OperatorLogRow) error
}
