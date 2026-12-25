// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops

import (
	"context"
	"errors"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/master"
)

// StockMove is a quantity of a product in (positive) or out (negative) of the warehouse (case 3). It never changes. Its Hook touches the
// product's stock level, whose on hand the database computes again from the moves (ops.sql), so the level's patch is an event with the old
// and the new quantity, which the flow ops-reorder reads to reorder when the quantity crosses the reorder point.
type StockMove struct{ z0.Schema }

// Fields of a move.
func (StockMove) Fields() []z0.Field { return []z0.Field{z0.Int("qty").Label("Quantity")} }

// Edges: the product moved.
func (StockMove) Edges() []z0.Edge { return []z0.Edge{z0.To("product", master.Product{})} }

// Immutable: a move is never updated; a wrong move is answered by another.
func (StockMove) Immutable() bool { return true }

// Hook: a move of a product with no stock level is refused; else the level is touched (its last_move set to the move), so the database
// computes its on hand again in the move's transaction and the level's patch carries the old and the new on hand.
func (StockMove) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op != z0.OpCreate {
			return nil
		}
		levels, err := z0.ReaderFrom(ctx).List("stock_level", 1, z0.Eq("product_id", rec["product_id"]))
		if err != nil {
			return err
		}
		id, _ := rec["id"].(string)
		if len(levels) == 0 || id == "" {
			return errors.New("the product has no stock level")
		}
		level, _ := levels[0]["id"].(string)
		return z0.WriterFrom(ctx).Patch("stock_level", level, map[string]any{"last_move": id})
	}
}

// StockLevel is the stock of one product: on hand is the sum of its live moves (the database's), the reorder point and quantity are staff's.
type StockLevel struct{ z0.Schema }

// Fields of a level.
func (StockLevel) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("on_hand").Generated().Comment("The sum of the product's live moves, kept by the database."),
		z0.Int("reorder_point").Min(0).Comment("A move that takes on hand from above it to it or below reorders."),
		z0.Int("reorder_qty").Label("Reorder quantity").Min(1),
		z0.String("last_move").MaxLen(36).Optional().Comment("The last move, set by its Hook."),
	}
}

// Edges: the product, one level each.
func (StockLevel) Edges() []z0.Edge { return []z0.Edge{z0.To("product", master.Product{}).Unique()} }

// Reorder is a purchase to make: the flow ops-reorder writes one when a level crosses its reorder point.
type Reorder struct{ z0.Schema }

// Fields of a reorder.
func (Reorder) Fields() []z0.Field { return []z0.Field{z0.Int("qty").Label("Quantity").Min(1)} }

// Edges: the level that crossed.
func (Reorder) Edges() []z0.Edge { return []z0.Edge{z0.To("stock_level", StockLevel{})} }
