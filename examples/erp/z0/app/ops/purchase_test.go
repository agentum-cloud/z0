// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
)

// vendorBill is a new vendor bill of the vendor v that sam writes, of amount, with one line of qty at price (finance's resource).
func (o *world) vendorBill(v, amount string, qty int, price string) string {
	o.T.Helper()
	id := o.Make(o.sam, "/vendor_bills", `{"vendor_id":"`+v+`","reference":"B-`+amount+`","amount":"`+amount+`","due_at":"`+time.Now().Add(72*time.Hour).UTC().Format(time.RFC3339)+`"}`)
	o.Make(o.sam, "/vendor_bill_lines", `{"vendor_bill_id":"`+id+`","description":"goods","qty":`+strconv.Itoa(qty)+`,"unit_price":"`+price+`"}`)
	return id
}

// TestCase02MatchByLine: a requisition sam writes is frozen once submitted and approved in person by kim, who wrote none of it; the flow
// ops-po makes its purchase order line by line from the stored lines (staff cannot make one). Each line is matched on its own: the goods
// received never pass the quantity ordered, the vendor's bill of a line is refused over the quantity received and at another price, and is
// recorded once, on a new vendor bill of the order's vendor that it names (finance's vendor_bill); the order is matched when every line is
// billed. Nobody bills a line they received. The vendor bill is approved only for the amount its order lines were billed at, and not by one
// who received them; a bill of a vendor that has purchase orders is approved only when an order line names it (the three-way match gates the payment). No price is negative. Each refusal names its row or its constraint.
func TestCase02MatchByLine(t *testing.T) {
	t.Parallel()
	o := newWorld(t, false)
	v := o.Make(o.sam, "/vendors", `{"code":"V1","name":"Vendor"}`)
	if c := o.Move(o.kim, "/vendors/"+v, "approve", ""); c != 200 {
		t.Fatalf("approve the vendor: %d", c)
	}
	other := o.Make(o.sam, "/vendors", `{"code":"V2","name":"Other"}`)
	p1, p2 := o.product("P1", "6.00"), o.product("P2", "25.00")
	req := o.Make(o.sam, "/requisitions", `{"vendor_id":"`+v+`"}`)
	o.Make(o.sam, "/requisition_lines", `{"requisition_id":"`+req+`","product_id":"`+p1+`","qty":10,"unit_price":"5.00"}`)
	o.Make(o.sam, "/requisition_lines", `{"requisition_id":"`+req+`","product_id":"`+p2+`","qty":4,"unit_price":"20.00"}`)
	if c, out, _ := o.Do(o.sam, "POST", "/requisition_lines", `{"requisition_id":"`+req+`","product_id":"`+p1+`","qty":1,"unit_price":"-50.00"}`); c != 422 || out["detail"] != "requisition_lines_unit_price_check" {
		t.Errorf("a negative price: %d %v", c, out)
	}
	if c := o.Move(o.sam, "/requisitions/"+req, "submit", ""); c != 200 {
		t.Fatalf("submit: %d", c)
	}
	if c, out := patch(o.World, o.sam, "/requisitions/"+req, `{"vendor_id":"`+other+`"}`); !erptest.Refused(c, out, "requisition-frozen") {
		t.Errorf("a submitted requisition patched: %d %v", c, out)
	}
	if c, out, _ := o.Do(o.sam, "POST", "/requisition_lines", `{"requisition_id":"`+req+`","product_id":"`+p1+`","qty":100,"unit_price":"5.00"}`); !erptest.Refused(c, out, "sent-requisition-lines-kept") {
		t.Errorf("a line added to a submitted requisition: %d %v", c, out)
	}
	if c, out := cited(o.World, o.sam, "/requisitions/"+req, "approve", "", ""); !erptest.Refused(c, out, "four-eyes") {
		t.Errorf("its writer approves the requisition: %d %v", c, out)
	}
	if c, out, _ := o.Do(o.sam, "POST", "/purchase_orders", `{"vendor_id":"`+v+`","requisition_id":"`+req+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("staff make a purchase order: %d %v", c, out)
	}
	if c := o.Move(o.kim, "/requisitions/"+req, "approve", ""); c != 200 {
		t.Fatalf("approve: %d", c)
	}
	if run := o.RunOn(o.FlowID("ops-po"), req); o.Ends(run) != "completed" {
		t.Fatalf("the purchase order: %s", o.why(run))
	}
	if s := o.Get(o.sam, "/requisitions/"+req)["status"]; s != "ordered" {
		t.Errorf("the requisition is %v", s)
	}
	po := o.Items(o.sam, "/purchase_orders?requisition_id="+req)[0]["id"].(string)
	line := map[string]string{}
	for _, l := range o.Items(o.sam, "/purchase_order_lines?purchase_order_id="+po) {
		line[l["product_id"].(string)] = l["id"].(string)
		if want := map[string]string{p1: "5.00", p2: "20.00"}[l["product_id"].(string)]; l["unit_price"] != want {
			t.Errorf("the order line %v is not the requisition's", l)
		}
	}
	l1, l2 := line[p1], line[p2]
	vb1 := o.vendorBill(v, "50.00", 10, "5.00")       // the vendor's bill of l1: 10 at 5.00
	vb2 := o.vendorBill(v, "100.00", 5, "20.00")      // of l2, over what it is billed at: 4 at 20.00 is 80.00
	wrong := o.vendorBill(other, "50.00", 10, "5.00") // another vendor's
	receive := func(l string, qty string) (int, map[string]any) {
		c, out, _ := o.Do(o.lee, "POST", "/receipts", `{"purchase_order_line_id":"`+l+`","qty":`+qty+`}`)
		return c, out
	}
	billAs := func(tok, l, qty, price, vb string) (int, map[string]any) {
		body := `{"billed_qty":` + qty + `,"billed_price":"` + price + `"`
		if vb != "" {
			body += `,"vendor_bill_id":"` + vb + `"`
		}
		return cited(o.World, tok, "/purchase_order_lines/"+l, "bill", body+"}", "")
	}
	bill := func(l, qty, price, vb string) (int, map[string]any) { return billAs(o.kim, l, qty, price, vb) }
	if c, out := receive(l1, "6"); c != 201 {
		t.Fatalf("receive 6: %d %v", c, out)
	}
	if c, out := receive(l1, "5"); !erptest.Refused(c, out, "received-over-ordered") {
		t.Errorf("receive 11 of 10: %d %v", c, out)
	}
	if c, out := receive(l2, "5"); !erptest.Refused(c, out, "received-over-ordered") {
		t.Errorf("receive 5 of 4 at once: %d %v", c, out)
	}
	eve := o.Customer("eve") // a shopper who knows the id of the line learns neither what was ordered nor what came
	for _, qty := range []string{"1", "4", "5", "11"} {
		if c, out, _ := o.Do(eve, "POST", "/receipts", `{"purchase_order_line_id":"`+l1+`","qty":`+qty+`}`); !erptest.Refused(c, out, "staff-only") {
			t.Errorf("a shopper receives %s: %d %v", qty, c, out)
		}
	}
	if c, out := bill(l2, "4", "20.00", vb2); !erptest.Refused(c, out, "billed-over-received") {
		t.Errorf("a line billed with nothing received: %d %v", c, out)
	}
	for _, step := range []struct{ l, qty string }{{l1, "4"}, {l2, "3"}} {
		if c, out := receive(step.l, step.qty); c != 201 {
			t.Fatalf("receive %s: %d %v", step.qty, c, out)
		}
	}
	// the one who received bills the same line
	if c, out := billAs(o.lee, l1, "10", "5.00", vb1); !erptest.Refused(c, out, "receiver-bills") {
		t.Errorf("the receiver bills the line: %d %v", c, out)
	}
	if c, out := bill(l1, "10", "5.00", ""); !erptest.Refused(c, out, "bill-names-vendor-bill") {
		t.Errorf("a line billed on no vendor bill: %d %v", c, out)
	}
	if c, out := bill(l1, "10", "5.00", wrong); !erptest.Refused(c, out, "vendor-bill-differs") {
		t.Errorf("a line billed on another vendor's bill: %d %v", c, out)
	}
	if c, out := bill(l1, "10", "5.50", vb1); !erptest.Refused(c, out, "price-differs") {
		t.Errorf("a line billed at another price: %d %v", c, out)
	}
	if c, out := bill(l2, "4", "20.00", vb2); !erptest.Refused(c, out, "billed-over-received") {
		t.Errorf("4 billed of 3 received: %d %v", c, out)
	}
	if c, out := bill(l1, "10", "5.00", vb1); c != 200 {
		t.Fatalf("the first line billed: %d %v", c, out)
	}
	if c, out := bill(l1, "1", "5.00", vb1); !erptest.Refused(c, out, "billed-once") {
		t.Errorf("a line billed twice: %d %v", c, out)
	}
	if c, out := cited(o.World, o.kim, "/purchase_orders/"+po, "match", "", ""); !erptest.Refused(c, out, "lines-unbilled") {
		t.Errorf("an order matched with a line not billed: %d %v", c, out)
	}
	if c, out := receive(l2, "1"); c != 201 {
		t.Fatalf("receive the last: %d %v", c, out)
	}
	if c, out := bill(l2, "4", "20.00", vb2); c != 200 {
		t.Fatalf("the second line billed: %d %v", c, out)
	}
	if c, out := cited(o.World, o.kim, "/purchase_orders/"+po, "match", "", ""); c != 200 {
		t.Errorf("the order matched: %d %v", c, out)
	}
	// finance's approve of the vendor bills: the amount is what its order lines were billed at, and the receiver does not approve
	if c, out := cited(o.World, o.lee, "/vendor_bills/"+vb1, "approve", "", ""); !erptest.Refused(c, out, "ops-receiver-approves") {
		t.Errorf("the receiver approves the vendor bill: %d %v", c, out)
	}
	if c, out := cited(o.World, o.max, "/vendor_bills/"+vb2, "approve", "", ""); !erptest.Refused(c, out, "ops-po-unmatched") {
		t.Errorf("a vendor bill of 100.00 for order lines billed at 80.00 approved: %d %v", c, out)
	}
	if c, out := cited(o.World, o.max, "/vendor_bills/"+vb1, "approve", "", ""); c != 200 {
		t.Errorf("the matched vendor bill approved: %d %v", c, out)
	}
	// a bill of the order's vendor that no order line names is not approved: neither a second bill for goods already billed (vb3), nor
	// an unlinked bill the receiver approves (vb4)
	vb3, vb4 := o.vendorBill(v, "50.00", 10, "5.00"), o.vendorBill(v, "500.00", 100, "5.00")
	if c, out := cited(o.World, o.max, "/vendor_bills/"+vb3, "approve", "", ""); !erptest.Refused(c, out, "ops-po-bill-unlinked") {
		t.Errorf("a second bill for goods billed and approved, named by no order line: %d %v", c, out)
	}
	if c, out := cited(o.World, o.lee, "/vendor_bills/"+vb4, "approve", "", ""); !erptest.Refused(c, out, "ops-po-bill-unlinked") {
		t.Errorf("the receiver approves a bill no order line names: %d %v", c, out)
	}
}
