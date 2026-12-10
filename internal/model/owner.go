// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

// OwnerTable is the table of the owner declarations: one row per set of owners the deploy has declared, written once (a set already
// declared writes nothing). It exists only in an app that wires decision tables. Owners is the JSON array text of the sorted, deduplicated
// normalized keys; OwnersKey is its hex SHA-256, the unique key, so the index never meets the size limit of a btree key.
var OwnerTable = Table{
	Name: "z0_owner",
	Columns: []Column{
		{"id", "uuid", false}, {"owners", "text", false}, {"owners_key", "text", false}, {"at", "timestamptz", false}, {"request_id", "text", true},
	},
	PrimaryKey: []string{"id"},
	Indexes:    []Index{{Name: "z0_owner_owners_key", Columns: []string{"owners_key"}, Unique: true}},
}

// OwnerRow is one row of OwnerTable.
type OwnerRow struct {
	ID, Owners, OwnersKey, RequestID string
	At                               time.Time
}

// OwnerTx is the part of a Tx that keeps the owner declarations.
type OwnerTx interface {
	// DeclareOwners writes the row in this transaction unless a row with the same OwnersKey exists; it says whether it wrote one, and
	// whether the set is the last one declared (always when it wrote; else whether the newest row is the set).
	DeclareOwners(OwnerRow) (inserted, last bool, err error)
}
