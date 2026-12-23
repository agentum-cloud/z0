// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "errors"

// ErrLastOwner is the refusal of a write that would leave the owners in force with no live member (a disable or a delete of the last one): a
// rule of the database raises SQLStateLastOwner in the write's statement, after the rows allowed it, and the store turns it into this error,
// the API's 409 last_owner. The one rule today is contrib/identity's trigger on its users.
var ErrLastOwner = errors.New("z0: the write would leave the declared owners with no live member")

// The problem of ErrLastOwner, and the SQLSTATE of the class Z0 that core keeps for it (a plugin's rule raises it; no other code of a plugin
// is mapped).
const (
	CodeLastOwner     = "last_owner"
	TextLastOwner     = "no other declared owner would be left who can sign in: declare another owner (Z0_OWNER) first"
	SQLStateLastOwner = "Z0O01"
)

// OwnerTable is the table of the owner declarations: one row per set of owners the deploy has declared, written once (a set already
// declared writes nothing). It exists only in an app that wires decision tables. Owners is the JSON array text of the sorted, deduplicated
// normalized keys; OwnersKey is its hex SHA-256, the unique key, so the index never meets the size limit of a btree key. ids is the JSON array
// text of the actor ids the declaration resolved its keys to (the ids core's tables name), written in the declaration's transaction: the set in
// force is read by these ids, never resolved again by address (Accounts.by_address_strands).
var OwnerTable = Table{
	Name: "z0_owner",
	Columns: []Column{
		{"id", "uuid", false}, {"owners", "text", false}, {"owners_key", "text", false}, {"at", "timestamptz", false}, {"request_id", "text", true},
		{"ids", "text", false},
	},
	PrimaryKey: []string{"id"},
	Indexes:    []Index{{Name: "z0_owner_owners_key", Columns: []string{"owners_key"}, Unique: true}},
}

// OwnerRow is one row of OwnerTable; its at is the clock of the database, taken by the insert, and its ids are its keys until
// [OwnerTx.ResolveOwners] writes the ones they resolved to.
type OwnerRow struct{ ID, Owners, OwnersKey, RequestID string }

// OwnerTx is the part of a Tx that keeps the owner declarations.
type OwnerTx interface {
	// DeclareOwners writes the row in this transaction unless a row with the same OwnersKey exists; it says whether it wrote one, and
	// whether the set is the last one declared (always when it wrote; else whether the newest row is the set).
	DeclareOwners(OwnerRow) (inserted, last bool, err error)
	// ResolveOwners writes ids, the JSON array text of the actor ids, on the row id that this transaction declared.
	ResolveOwners(id, ids string) error
	// OwnerIDs is the ids of the newest declaration, the set in force (the JSON array text core's tables name); "" when none was ever made.
	OwnerIDs() (string, error)
}
