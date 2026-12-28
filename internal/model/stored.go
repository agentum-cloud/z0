// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

// StoredRules is what a database holds of the rules and the flows, read by plain SQL in one snapshot and on few columns, so that a program can look
// at a database whose tables are not its own yet. A record has the columns that are named here and no other.
type StoredRules struct {
	New          bool              // no table of z0 is in the database, and nothing else is said of it
	Decisions    []Record          // every one, the deleted too, oldest first: id, name, resource, active_version_id, deleted_at
	Versions     map[string]Record // the version in force of each live decision that has one, by its id: id, decision_id, table, reason, created_by, created_kind
	Flows        map[string]string // the live flows: the id by the name
	FlowVersions []StoredFlow
	Known        []string // the names of KnownTable, none where a release that kept none left the database
	OwnersKeys   []string // the key of each set of owners that was declared
}

// StoredFlow is a version of a flow that is in force, or that Runs runs follow which have not ended (LiveRun); with no ID it is not stored yet, a
// flow that a first install saves.
type StoredFlow struct {
	ID, Flow   string // Flow is the name of its flow
	Definition any
	Saved      time.Time
	InForce    bool
	Runs       int
	By, Kind   string // created_by and created_kind of the version, "" for none
}
