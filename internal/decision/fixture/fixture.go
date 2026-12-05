// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package fixture holds the resource the compile tests run the compiled rules on, in both stores: its Rule is whatever the test sets.
package fixture

import (
	"context"
	"sync/atomic"

	"github.com/agentum-cloud/z0"
)

// Item is a resource with a nullable field of each kind a cell may test.
type Item struct{ z0.Schema }

// Writers makes the store keep the writers of each item.
func (Item) Writers() bool { return true }

// Public lets a visitor read: a row may test an anonymous request.
func (Item) Public() []z0.Op { return []z0.Op{z0.OpGet, z0.OpList} }

// Fields lists the fields; every one may be NULL.
func (Item) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("new", "open", "closed").Optional(),
		z0.Int("amount").Optional(),
		z0.Bool("flag").Optional(),
		z0.String("owner").MaxLen(20).Optional(),
		z0.String("label").MaxLen(20).Optional(),
		z0.Enum("stage").Values("draft", "review").Default("draft").Strict(),
	}
}

// Indexes makes owner indexed: a table reads the items of the record's owner (`owner eq $record.owner`), refused unindexed.
func (Item) Indexes() []z0.Index { return []z0.Index{z0.Fields("owner")} }

// Moves has one move, submit: a write the Rule is asked about by its own name.
func (Item) Moves() []z0.Move { return []z0.Move{z0.MoveTo("submit", "stage", "review").From("draft")} }

var current atomic.Pointer[z0.Rule]

// Set makes r the rule of Item; with none set Item denies.
func Set(r z0.Rule) { current.Store(&r) }

// Policy asks the rule Set made.
func (Item) Policy() z0.Rule {
	return func(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
		if r := current.Load(); r != nil {
			return (*r)(ctx, rd, req)
		}
		return z0.Deny(), nil
	}
}
