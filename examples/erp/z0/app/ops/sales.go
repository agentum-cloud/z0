// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/master"
)

// Quote is an offer to a customer at a discount (case 1). Its writers are kept: the four-eyes row and the votes read them. A quote is edited
// while it is a draft; submit freezes it, revise takes it back to a draft (and moves its version, so an approval asked before is spent).
type Quote struct{ z0.Schema }

// Fields of a quote. discount_pct is the percent off the lines; the approval levels of seed/ops.json read it.
func (Quote) Fields() []z0.Field {
	return []z0.Field{
		z0.String("subject").MaxLen(200).Optional().Title().Comment("What is offered, in a few words: the quote is called by it."),
		z0.Int("discount_pct").Label("Discount").Min(0).Max(100).Default(0).Comment("In percent of the lines."),
		z0.Enum("status").Values("draft", "submitted", "approved", "rejected").Default("draft").Strict().Filter(),
	}
}

// Edges: the customer offered.
func (Quote) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", master.Customer{})} }

// Writers: the four-eyes row and the votes read who wrote the quote.
func (Quote) Writers() bool { return true }

// Actions of a quote.
func (Quote) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("submit").Sets("status", "submitted").From("draft"),
		z0.Act("revise").Sets("status", "draft").From("submitted"),
		z0.Act("approve").Sets("status", "approved").From("submitted"),
		z0.Act("reject").Sets("status", "rejected").From("submitted"),
	}
}

// QuoteLine is a product offered in a quote; its unit price is the catalogue's, given by the database (ops.sql).
type QuoteLine struct{ z0.Schema }

// Fields of a quote line.
func (QuoteLine) Fields() []z0.Field {
	return []z0.Field{z0.Int("qty").Label("Quantity").Min(1), z0.Decimal("unit_price", 12, 2).Generated()}
}

// Edges: the quote (a part of it: a line written moves the quote's version) and the product.
func (QuoteLine) Edges() []z0.Edge {
	return []z0.Edge{z0.To("quote", Quote{}).Part().Immutable(), z0.To("product", master.Product{})}
}

// ShopAccount ties a shop login (a user signed up through erp-shop) to the customer it buys for. Staff write it; the shopper's orders are
// for that customer only.
type ShopAccount struct{ z0.Schema }

// Fields: the shop user's id, one account each. It is a text, not an edge to identity's user: a write checks an edge against the user's
// table, which gives staff no get of a user. So it may name any text, a staff user's id too; a staff user opens no order (staff-not-shopper).
func (ShopAccount) Fields() []z0.Field {
	return []z0.Field{z0.String("shopper").MaxLen(36).Unique().Filter()}
}

// Edges: the customer.
func (ShopAccount) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", master.Customer{})} }

// SalesOrder is a shop order (case 17). The shopper fills a draft and places it; the flow ops-order reserves the stock, takes the payment,
// ships and invoices. Its total is the database's: the sum of its live lines (ops.sql).
type SalesOrder struct{ z0.Schema }

// Fields of an order.
func (SalesOrder) Fields() []z0.Field {
	return []z0.Field{
		z0.Decimal("total", 14, 2).Generated().Comment("The sum of qty times unit price of the live lines, kept by the database."),
		z0.Enum("status").Values("draft", "placed", "paid", "completed", "cancelled").Default("draft").Strict().Filter(),
	}
}

// Edges: the customer the order is for.
func (SalesOrder) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", master.Customer{})} }

// Actions of an order.
func (SalesOrder) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("place").Sets("status", "placed").From("draft"),
		z0.Act("pay").Sets("status", "paid").From("placed"),
		z0.Act("complete").Sets("status", "completed").From("paid"),
		z0.Act("cancel").Sets("status", "cancelled").From("placed"),
	}
}

// SalesOrderLine is a product in an order, at the catalogue's price (ops.sql).
type SalesOrderLine struct{ z0.Schema }

// Fields of an order line.
func (SalesOrderLine) Fields() []z0.Field {
	return []z0.Field{z0.Int("qty").Label("Quantity").Min(1), z0.Decimal("unit_price", 12, 2).Generated()}
}

// Edges: the order (a part of it) and the product.
func (SalesOrderLine) Edges() []z0.Edge {
	return []z0.Edge{z0.To("sales_order", SalesOrder{}).Part().Immutable(), z0.To("product", master.Product{})}
}

// Reservation holds stock of a product for a line of a placed order, until it ships or the order is cancelled. Only the flow ops-order
// writes it, from the stored line.
type Reservation struct{ z0.Schema }

// Fields of a reservation.
func (Reservation) Fields() []z0.Field { return []z0.Field{z0.Int("qty").Label("Quantity").Min(1)} }

// Edges: the order, its line and the product held.
func (Reservation) Edges() []z0.Edge {
	return []z0.Edge{z0.To("sales_order", SalesOrder{}), z0.To("sales_order_line", SalesOrderLine{}), z0.To("product", master.Product{})}
}

// PaymentIntent is the payment of an order at the gateway: its amount is the order's total (ops.sql), the handler ops sends it and marks it
// sent with the gateway's reference and the instant its link expires; the gateway captures it before that instant, or the flow lets it expire
// (also one never sent, when an incident's run is compensated).
type PaymentIntent struct{ z0.Schema }

// Comment is what the list is called.
func (PaymentIntent) Comment() string { return "Shop payments" }

// Fields of a payment intent.
func (PaymentIntent) Fields() []z0.Field {
	return []z0.Field{
		z0.Decimal("amount", 14, 2).Generated(),
		z0.String("ref").Label("Reference").MaxLen(64).Optional().Strict(),
		z0.Time("expires_at").Label("Link expires").Optional().Strict(),
		z0.Enum("status").Values("pending", "sent", "captured", "expired").Default("pending").Strict().Filter(),
	}
}

// Edges: the order paid, one intent each.
func (PaymentIntent) Edges() []z0.Edge { return []z0.Edge{z0.To("sales_order", SalesOrder{}).Unique()} }

// Actions of a payment intent.
func (PaymentIntent) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("mark_sent").Sets("status", "sent").From("pending").Input("ref", "expires_at"),
		z0.Act("capture").Sets("status", "captured").From("sent"),
		z0.Act("expire").Sets("status", "expired").From("pending", "sent"),
	}
}

// Shipment is the delivery of a paid order by the carrier: the handler ops sends it, the carrier marks it delivered.
type Shipment struct{ z0.Schema }

// Fields of a shipment.
func (Shipment) Fields() []z0.Field {
	return []z0.Field{
		z0.String("ref").Label("Reference").MaxLen(64).Optional().Strict(),
		z0.Enum("status").Values("pending", "sent", "delivered").Default("pending").Strict().Filter(),
	}
}

// Edges: the order shipped, one shipment each.
func (Shipment) Edges() []z0.Edge { return []z0.Edge{z0.To("sales_order", SalesOrder{}).Unique()} }

// Actions of a shipment.
func (Shipment) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("mark_sent").Sets("status", "sent").From("pending").Input("ref"),
		z0.Act("deliver").Sets("status", "delivered").From("sent"),
	}
}
