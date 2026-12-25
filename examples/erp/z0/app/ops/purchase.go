// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/finance"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/master"
)

// Requisition is a request to buy from a vendor (case 2). Staff write it while it is a draft and submit it; a staff member who wrote none of
// it approves it in person, and the flow ops-po makes its purchase order line by line.
type Requisition struct{ z0.Schema }

// Fields of a requisition.
func (Requisition) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("draft", "submitted", "approved", "ordered").Default("draft").Strict().Filter(),
	}
}

// Edges: the vendor.
func (Requisition) Edges() []z0.Edge { return []z0.Edge{z0.To("vendor", master.Vendor{})} }

// Writers: the four-eyes row reads who wrote the requisition.
func (Requisition) Writers() bool { return true }

// Actions of a requisition.
func (Requisition) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("submit").Sets("status", "submitted").From("draft"),
		z0.Act("approve").Sets("status", "approved").From("submitted"),
		z0.Act("order").Sets("status", "ordered").From("approved"),
	}
}

// RequisitionLine is a product asked for, at the vendor's price.
type RequisitionLine struct{ z0.Schema }

// Fields of a requisition line.
func (RequisitionLine) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("qty").Label("Quantity").Min(1),
		z0.Decimal("unit_price", 12, 2).Check(`{"field":"unit_price","gte":0}`),
	}
}

// Edges: the requisition (a part of it) and the product.
func (RequisitionLine) Edges() []z0.Edge {
	return []z0.Edge{z0.To("requisition", Requisition{}).Part().Immutable(), z0.To("product", master.Product{})}
}

// PurchaseOrder is what the company orders from a vendor: made by the flow ops-po from an approved requisition, one order each. match closes
// it once every line is billed.
type PurchaseOrder struct{ z0.Schema }

// Fields of a purchase order.
func (PurchaseOrder) Fields() []z0.Field {
	return []z0.Field{z0.Enum("status").Values("open", "matched").Default("open").Strict().Filter()}
}

// Edges: the vendor and the requisition it orders.
func (PurchaseOrder) Edges() []z0.Edge {
	return []z0.Edge{z0.To("vendor", master.Vendor{}), z0.To("requisition", Requisition{}).Unique()}
}

// Actions of a purchase order.
func (PurchaseOrder) Actions() []z0.Action {
	return []z0.Action{z0.Act("match").Sets("status", "matched").From("open")}
}

// PurchaseOrderLine is a line of an order, copied by the flow from the requisition's line. bill records the vendor's bill for the line,
// once, on finance's vendor_bill it names: the rows hold it to the quantity received and to the ordered price (the three-way match, line by
// line), to a new bill of the order's vendor, and to a staff member who received none of the line; finance's rows then approve that vendor
// bill only for the amount its order lines were billed at, and not by one who received them.
type PurchaseOrderLine struct{ z0.Schema }

// Fields of an order line.
func (PurchaseOrderLine) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("qty").Label("Quantity").Min(1),
		z0.Decimal("unit_price", 12, 2).Check(`{"field":"unit_price","gte":0}`),
		z0.Int("billed_qty").Label("Billed quantity").Min(1).Optional().Strict(),
		z0.Decimal("billed_price", 12, 2).Check(`{"field":"billed_price","gte":0}`).Optional().Strict(),
		z0.Decimal("billed_amount", 14, 2).GeneratedAs(`{"*":[{"ref":"$record.billed_qty"},{"ref":"$record.billed_price"}]}`).
			Comment("billed_qty times billed_price, the database's: what the vendor bill's approve sums."),
	}
}

// Edges: the order (a part of it), the product, and the vendor bill the line is billed on (Strict: bill alone sets it).
func (PurchaseOrderLine) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("purchase_order", PurchaseOrder{}).Part().Immutable(), z0.To("product", master.Product{}),
		z0.To("vendor_bill", finance.VendorBill{}).Optional().Strict(),
	}
}

// Actions of an order line.
func (PurchaseOrderLine) Actions() []z0.Action {
	return []z0.Action{z0.Act("bill").Input("billed_qty", "billed_price", "vendor_bill_id")}
}

// Receipt is goods received against an order line. It never changes: a wrong receipt is answered by the next one.
type Receipt struct{ z0.Schema }

// Fields of a receipt.
func (Receipt) Fields() []z0.Field { return []z0.Field{z0.Int("qty").Label("Quantity").Min(1)} }

// Edges: the order line received.
func (Receipt) Edges() []z0.Edge {
	return []z0.Edge{z0.To("purchase_order_line", PurchaseOrderLine{})}
}

// Immutable: a receipt is never updated.
func (Receipt) Immutable() bool { return true }

// Indexes: the vendor bill's approve reads the approver's receipts among the order lines it names (the input po_received); an `in` over
// those lines narrows no read, the approver does.
func (Receipt) Indexes() []z0.Index { return []z0.Index{z0.Fields("created_by")} }
