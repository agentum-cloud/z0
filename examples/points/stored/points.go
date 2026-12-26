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

// Fields lists what a card holds: the balance is of the kind of the points, and no request writes it.
func (c Card) Fields() []z0.Field {
	return append(c.Card.Fields(), z0.Int("balance").Generated())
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
