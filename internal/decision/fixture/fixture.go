// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package fixture holds the resource the compile tests run the compiled tables on: its table is whatever the test installs.
package fixture

import "github.com/agentum-cloud/z0"

// Item is a resource with a nullable field of each kind a cell may test.
type Item struct{ z0.Schema }

// Writers makes the store keep the writers of each item.
func (Item) Writers() bool { return true }

// Fields lists the fields; every one but rank and stage may be NULL. rank is the one a list filters and sorts by.
func (Item) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("new", "open", "closed").Optional(),
		z0.Int("amount").Optional(),
		z0.Bool("flag").Optional(),
		z0.String("owner").MaxLen(20).Optional(),
		z0.String("label").MaxLen(20).Optional(),
		z0.Int("rank").Default(0).Filter().Sort(), //mutant:equivalent const-swap a fixture's default is arbitrary: no test reads its value, every twin and path is compared with its pair
		z0.Enum("stage").Values("draft", "review").Default("draft").Strict(),
	}
}

// Indexes makes owner indexed: a table reads the items of the record's owner (`owner eq $record.owner`), refused unindexed.
func (Item) Indexes() []z0.Index { return []z0.Index{z0.Fields("owner")} }

// Actions has one action, submit: a write a row asks about by its own name.
func (Item) Actions() []z0.Action {
	return []z0.Action{z0.Act("submit").Sets("stage", "review").From("draft")}
}
