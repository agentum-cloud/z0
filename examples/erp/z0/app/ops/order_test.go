// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
)

// shop is a world with its parties, a product of 10.00 with 10 in stock, and eve, a shopper tied to the customer by a shop account.
type shop struct {
	*world
	product, level, eve string
}

func newShop(t *testing.T) *shop {
	t.Helper()
	s := &shop{world: newWorld(t, true)}
	s.product, s.level = s.world.level("P1", 0, 1)
	if c, out := s.move(s.sam, s.product, 10); c != 201 {
		t.Fatalf("stock in: %d %v", c, out)
	}
	s.eve = s.Customer("eve")
	s.Make(s.sam, "/shop_accounts", `{"shopper":"`+s.UserID("eve")+`","customer_id":"`+s.customer+`"}`)
	return s
}

// order is eve's order of qty of the product, placed; it answers the order and the run of ops-order on it.
func (s *shop) order(qty int) (order, run string) {
	s.T.Helper()
	order = s.Make(s.eve, "/sales_orders", `{"customer_id":"`+s.customer+`"}`)
	s.Make(s.eve, "/sales_order_lines", `{"sales_order_id":"`+order+`","product_id":"`+s.product+`","qty":`+strconv.Itoa(qty)+`}`)
	if c := s.Move(s.eve, "/sales_orders/"+order, "place", ""); c != 200 {
		s.T.Fatalf("place: %d", c)
	}
	return order, s.RunOn(s.FlowID("ops-order"), order)
}

// intent is the payment intent of the order once the handler sent it to the gateway.
func (s *shop) intent(order string) map[string]any {
	s.T.Helper()
	return s.one(s.sam, "/payment_intents?sales_order_id="+order, "the payment is sent", func(r map[string]any) bool { return r["status"] == "sent" })
}

// TestCase17Paid: eve orders 3 at 10.00 for the customer of their shop account; the line's price and the order's total are the database's. Placed, the flow ops-order
// reserves the stock, makes the payment intent of the total (the handler ops sends it to the gateway), and waits; the gateway, and only it,
// captures it. The order is paid, shipped (the carrier, and only it, delivers), the stock taken out, the reservation released, a draft invoice
// of the total written for the customer (finance's invoice, the cross-module row), and the order completed. A placed order is frozen; a
// shopper with no shop account orders for nobody; an order past the stock is refused at its reservation (out-of-stock).
func TestCase17Paid(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	if c, out, _ := s.Do(s.Customer("bob"), "POST", "/sales_orders", `{"customer_id":"`+s.customer+`"}`); c != 403 {
		t.Errorf("a shopper with no account orders for the customer: %d %v", c, out)
	}
	o := s.Make(s.eve, "/sales_orders", `{"customer_id":"`+s.customer+`"}`)
	if c, out, _ := s.Do(s.eve, "POST", "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+s.product+`","qty":1,"unit_price":"0.01"}`); c != 400 {
		t.Errorf("a line names its own price: %d %v", c, out)
	}
	if c, out := cited(s.World, s.eve, "/sales_orders/"+o, "place", "", ""); c != 403 || out["row"] != "no-lines" {
		t.Errorf("an empty order placed: %d %v", c, out)
	}
	s.Make(s.eve, "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+s.product+`","qty":3}`)
	if c := s.Move(s.eve, "/sales_orders/"+o, "place", ""); c != 200 {
		t.Fatalf("place: %d", c)
	}
	if c, out, _ := s.Do(s.eve, "POST", "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+s.product+`","qty":1}`); c != 403 || out["row"] != "placed-order-kept" {
		t.Errorf("a line added to a placed order: %d %v", c, out)
	}
	run := s.RunOn(s.FlowID("ops-order"), o)
	in := s.intent(o)
	id := in["id"].(string)
	if m, n := s.parties.Held(id); in["amount"] != "30.00" || m.Amount != "30.00" || n != 1 {
		t.Errorf("the gateway holds %v after %d posts; the intent is %v", m, n, in)
	}
	for name, tok := range map[string]string{"staff": s.sam, "eve": s.eve, "carrier": s.caller["carrier"]} {
		if c, out := attempt(s.World, s.sam, tok, "/payment_intents/"+id, "capture"); c != 403 && c != 404 {
			t.Errorf("%s captures the payment: %d %v", name, c, out)
		}
	}
	if c, out := cited(s.World, s.caller["gateway"], "/payment_intents/"+id, "capture", "", ""); c != 200 {
		t.Fatalf("the gateway captures: %d %v", c, out)
	}
	ship := s.one(s.sam, "/shipments?sales_order_id="+o, "the shipment is sent", func(r map[string]any) bool { return r["status"] == "sent" })
	if c, out := cited(s.World, s.sam, "/shipments/"+ship["id"].(string), "deliver", "", ""); c != 403 || out["row"] != "default" {
		t.Errorf("staff deliver the shipment: %d %v", c, out)
	}
	if c, out := cited(s.World, s.caller["carrier"], "/shipments/"+ship["id"].(string), "deliver", "", ""); c != 200 {
		t.Fatalf("the carrier delivers: %d %v", c, out)
	}
	if got := s.Ends(run); got != "done" {
		t.Fatalf("the order's run: %s", s.why(run))
	}
	if got := s.Get(s.eve, "/sales_orders/"+o); got["status"] != "completed" || got["total"] != "30.00" {
		t.Errorf("the order is %v", got)
	}
	if stored, summed := s.onHand(s.product, s.level); stored != 7 || summed != 7 {
		t.Errorf("on hand %d stored, %d summed: want 7", stored, summed)
	}
	if n := len(s.Items(s.sam, "/reservations?sales_order_id="+o)); n != 0 {
		t.Errorf("%d reservations left", n)
	}
	invs := s.Items(s.sam, "/invoices?customer_id="+s.customer)
	if len(invs) != 1 || invs[0]["status"] != "draft" {
		t.Fatalf("the invoices of the customer: %v", invs)
	}
	if lines := s.Items(s.sam, "/invoice_lines?invoice_id="+invs[0]["id"].(string)); len(lines) != 1 || lines[0]["amount"] != "30.00" {
		t.Errorf("the invoice lines: %v", lines)
	}

	// the step keeps the code of the refusal, not its row: out-of-stock is the one row of reservation that refuses the flow a create
	big, run := s.order(8)
	if got := s.Ends(run); got != "incident" || erptest.Code(s.Steps(run)["reserve:0:hold"]) != "not_allowed" {
		t.Errorf("an order of 8 with 7 in stock: %s", s.why(run))
	}
	if n := len(s.Items(s.sam, "/reservations?sales_order_id="+big)); n != 0 {
		t.Errorf("an order past the stock holds %d reservations", n)
	}
}

// TestCase17UnpaidReleases: the gateway's link expires with no capture. The run's wait on the payment times out at the instant the gateway
// gave (expect wait_timeout; the engine sees a deadline at its next poll, z0.flow.wait_poll, 5 minutes), and the run expires the intent,
// releases the reservation and cancels the order; a capture after it is refused.
func TestCase17UnpaidReleases(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.parties.LinkLives(3 * time.Second)
	o, run := s.order(2)
	id := s.intent(o)["id"].(string)
	if n := len(s.Items(s.sam, "/reservations?sales_order_id="+o)); n != 1 {
		t.Errorf("the placed order holds %d reservations", n)
	}
	if !waitFor(7*time.Minute, func() bool { return s.Get(s.Owner(), "/flow_runs/"+run)["status"] != "running" }) || s.Ends(run) != "done" {
		t.Fatalf("the unpaid order's run: %s", s.why(run))
	}
	if st := s.Get(s.eve, "/sales_orders/"+o)["status"]; st != "cancelled" {
		t.Errorf("the unpaid order is %v", st)
	}
	if n := len(s.Items(s.sam, "/reservations?sales_order_id="+o)); n != 0 {
		t.Errorf("%d reservations left", n)
	}
	if st := s.Get(s.sam, "/payment_intents/"+id)["status"]; st != "expired" {
		t.Errorf("the unpaid intent is %v", st)
	}
	if c, out := cited(s.World, s.caller["gateway"], "/payment_intents/"+id, "capture", "", ""); c == 200 {
		t.Errorf("a capture after the expiry: %d %v", c, out)
	}
	if stored, _ := s.onHand(s.product, s.level); stored != 10 {
		t.Errorf("on hand %d, want 10", stored)
	}
}

// TestCase17Guest records N1: a visitor (no token) cannot open an order, since a create needs an actor; the guest checks out as a signed-up
// shopper (erp-shop's open sign-up, then a shop account), which TestCase17Paid runs.
func TestCase17Guest(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	if c, out, _ := w.Do("", "POST", "/sales_orders", `{"customer_id":"00000000-0000-4000-8000-000000000000"}`); c != 401 {
		t.Errorf("a visitor opens an order: %d %v", c, out)
	}
}
