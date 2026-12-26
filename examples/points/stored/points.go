// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package stored is package schema with the sum kept on the card, for cards of many moves: the two methods that differ. balance.sql keeps the
// sum, balance.json is the input that reads it, and check.sql finds a card whose sum is not that of its moves.
package stored

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/points/schema"
)

// Card is a card with the sum of its moves.
type Card struct{ schema.Card }

// Fields lists what a card holds.
func (Card) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100).Title(),
		z0.Int("balance").Generated(), // the database writes it, and no request
	}
}

// PointMove is a move of such a card.
type PointMove struct{ schema.PointMove }

// Edges makes a move a part of its card: the version of the card counts the moves too.
func (PointMove) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("card", Card{}).Part(),
		z0.To("takes_back", PointMove{}).Optional().Unique(),
	}
}
