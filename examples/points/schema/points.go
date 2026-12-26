// Package schema declares cards that people collect points on.
package schema

import "github.com/agentum-cloud/z0"

// Card is of the person who made it. It has no field for its points: they are the sum of its moves.
type Card struct{ z0.Schema }

func (Card) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100).Title()} }

// PointMove is points that were given (above 0) or spent (below 0), and why.
type PointMove struct{ z0.Schema }

func (PointMove) Fields() []z0.Field {
	return []z0.Field{
		z0.String("reason").MaxLen(200).Title(),
		z0.Int("points").Check(`{"field": "points", "ne": 0}`),
	}
}

// Edges names the card, and the move this one takes back: Unique, so a move is taken back once.
func (PointMove) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("card", Card{}),
		z0.To("takes_back", PointMove{}).Optional().Unique(),
	}
}

// Immutable: no request changes a move.
func (PointMove) Immutable() bool { return true }
