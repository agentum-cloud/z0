// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package master is the master data of the ERP: the customers, the vendors and the products every other module points at, and the staff
// members. Who may do what is the owners' to say. In the twenty cases staff (a user with a staff_member) read and write it, in person or through an agent they
// consented to, and approve a vendor in person; a customer (signed up through the shop, no staff_member) reads the products and nothing else of
// it; nobody deletes (a record others point at is kept).
package master

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// StaffMember makes a user staff: the master tables count the staff members of the actor (their input staff). Staff join
// by an owner's invitation through erp-web, as case 7 hires them, and the owner (or the hire's flow) makes the record; a customer signs up
// through the shop and has none.
type StaffMember struct{ z0.Schema }

// Fields: none; the record is the mark, its edge the user.
func (StaffMember) Fields() []z0.Field { return nil }

// Edges: the user who is staff.
func (StaffMember) Edges() []z0.Edge { return []z0.Edge{z0.To("user", identity.User{})} }

// Customer is a party the company sells to.
type Customer struct{ z0.Schema }

// Fields of a customer. code is the company's own key of the customer; tier and payment_terms are what the sales and finance rules read.
func (Customer) Fields() []z0.Field {
	return []z0.Field{
		z0.String("code").MaxLen(40).Unique().Filter(),
		z0.String("name").MaxLen(200).Title(),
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
		z0.String("name").MaxLen(200).Title(),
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
		z0.String("sku").Label("SKU").MaxLen(40).Unique().Filter(),
		z0.String("name").MaxLen(200).Title(),
		z0.Decimal("price", 12, 2),
		z0.Bool("active").Default(true).Filter(),
	}
}

// Edges: the vendor the product is bought from, when there is one.
func (Product) Edges() []z0.Edge { return []z0.Edge{z0.To("vendor", Vendor{}).Optional()} }
