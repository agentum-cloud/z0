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

// KnownTable is the table of the resources this application has served: one row for each name, core's own included, written by the start that
// serves it first and never taken out by one. A resource closed on purpose has no decision, exactly as one nobody ever served, so the decisions
// cannot say which resource of a module is new here: this table does. It is a table of its own and no column of OwnerTable, for an installation
// may have no owner, and a hand-over writes a new row there. It is empty exactly in a database no start that writes it has touched.
// Law: FirstRules.older_opens_nothing
var KnownTable = Table{
	Name:       "z0_known",
	Columns:    []Column{{"resource", "text", false}},
	PrimaryKey: []string{"resource"},
}

// OwnerRow is one row of OwnerTable; its at is the clock of the database, taken by the insert, and its ids are its keys until
// [OwnerTx.ResolveOwners] writes the ones they resolved to.
type OwnerRow struct{ ID, Owners, OwnersKey, RequestID string }

// OwnerTx is the part of a Tx that keeps what a start declares: the owners, and the resources the application has served.
type OwnerTx interface {
	// DeclareOwners writes the row in this transaction unless a row with the same OwnersKey exists; it says whether it wrote one, and
	// whether the set is the last one declared (always when it wrote; else whether the newest row is the set).
	DeclareOwners(OwnerRow) (inserted, last bool, err error)
	// ResolveOwners writes ids, the JSON array text of the actor ids, on the row id that this transaction declared.
	ResolveOwners(id, ids string) error
	// OwnerIDs is the ids of the newest declaration, the set in force (the JSON array text core's tables name); "" when none was ever made.
	OwnerIDs() (string, error)
	// Known is every name of KnownTable. An error is an error: a table that cannot be read is never an empty one.
	Known() ([]string, error)
	// Know adds the names to KnownTable; one that is there stays.
	Know(resources []string) error
}
