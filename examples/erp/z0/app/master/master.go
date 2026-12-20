// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package master is the master data of the ERP: the customers, the vendors and the products every other module points at. Who may do what is
// seed/master.json: a signed-in person reads and writes it, an agent reads it, and nobody deletes it (a record others point at is kept).
package master

import "github.com/agentum-cloud/z0"

// Customer is a party the company sells to.
type Customer struct{ z0.Schema }

// Fields of a customer. code is the company's own key of the customer; tier and payment_terms are what the sales and finance rules read.
func (Customer) Fields() []z0.Field {
	return []z0.Field{
		z0.String("code").MaxLen(40).Unique().Filter(),
		z0.String("name").MaxLen(200).Title().Search(),
		z0.Email("email").Optional().Filter(),
		z0.Enum("tier").Values("standard", "gold", "vip").Default("standard").Filter(),
		z0.Int("payment_terms").Min(0).Max(365).Default(30).Comment("Days from an invoice to its due date."),
	}
}

// Vendor is a party the company buys from. A vendor is approved before the company pays it: a new payee is a person's decision.
type Vendor struct{ z0.Schema }

// Fields of a vendor.
func (Vendor) Fields() []z0.Field {
	return []z0.Field{
		z0.String("code").MaxLen(40).Unique().Filter(),
		z0.String("name").MaxLen(200).Title().Search(),
		z0.Email("email").Optional().Filter(),
		z0.Enum("status").Values("new", "approved").Default("new").Strict().Filter(),
	}
}

// Actions of a vendor: approve makes it a payee.
func (Vendor) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new")}
}

// Product is a thing the company buys, stocks and sells.
type Product struct{ z0.Schema }

// Fields of a product.
func (Product) Fields() []z0.Field {
	return []z0.Field{
		z0.String("sku").MaxLen(40).Unique().Filter(),
		z0.String("name").MaxLen(200).Title().Search(),
		z0.Decimal("price", 12, 2).Min(0),
		z0.Bool("active").Default(true).Filter(),
	}
}

// Edges: the vendor the product is bought from, when there is one.
func (Product) Edges() []z0.Edge { return []z0.Edge{z0.To("vendor", Vendor{}).Optional()} }
