// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
)

// shop is a world with its parties, a product of 10.00 with 10 in stock, eve, a shopper tied to the customer by a shop account, and the books
// the flow issues the invoice in (finance's accounts receivable posts to and the number series of the year).
type shop struct {
	*world
	product, level, eve string
}

func newShop(t *testing.T) *shop {
	t.Helper()
	s := newBareShop(t)
	s.Make(s.sam, "/number_series", `{"code":"INV","fiscal_year":`+strconv.Itoa(time.Now().UTC().Year())+`}`)
	return s
}

// newBareShop is newShop with no number series open: the run of a paid order is an incident at its invoice's issue until staff open one.
func newBareShop(t *testing.T) *shop {
	t.Helper()
	s := &shop{world: newWorld(t, true)}
	s.product, s.level = s.world.level("P1", 0, 1)
	if c, out := s.move(s.sam, s.product, 10); c != 201 {
		t.Fatalf("stock in: %d %v", c, out)
	}
	s.eve = s.Customer("eve")
	s.Make(s.sam, "/shop_accounts", `{"shopper":"`+s.UserID("eve")+`","customer_id":"`+s.customer+`"}`)
	s.Make(s.sam, "/accounts", `{"code":"1100","name":"Receivables","kind":"asset"}`)
	s.Make(s.sam, "/accounts", `{"code":"4000","name":"Revenue","kind":"income"}`)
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

// pays has the gateway capture the order's payment and the carrier deliver its shipment.
func (s *shop) pays(order string) {
	s.T.Helper()
	if c, out := cited(s.World, s.caller["gateway"], "/payment_intents/"+s.intent(order)["id"].(string), "capture", "", ""); c != 200 {
		s.T.Fatalf("the gateway captures: %d %v", c, out)
	}
	ship := s.one(s.sam, "/shipments?sales_order_id="+order, "the shipment is sent", func(r map[string]any) bool { return r["status"] == "sent" })
	if c, out := cited(s.World, s.caller["carrier"], "/shipments/"+ship["id"].(string), "deliver", "", ""); c != 200 {
		s.T.Fatalf("the carrier delivers: %d %v", c, out)
	}
}

// remove deletes the record at path as tok and answers the status and the answer.
func remove(w *erptest.World, tok, path string) (int, map[string]any) {
	w.T.Helper()
	_, _, h := w.Do(tok, "GET", path, "")
	c, out, _ := w.Do(tok, "DELETE", path, "", "If-Match", h.Get("ETag"))
	return c, out
}

// TestCase17Paid: eve orders 3 at 10.00 for the customer of their shop account; the line's price and the order's total are the database's. Placed, the flow ops-order
// reserves the stock, makes the payment intent of the total (the handler ops sends it to the gateway), and waits; the gateway, and only it,
// captures it. The order is paid, shipped (the carrier, and only it, delivers), the stock taken out, the reservation released, an invoice of
// the total issued for the customer (finance's invoice, the cross-module rows: numbered and posted, so no staff member edits or deletes it),
// and the order completed. A placed order is frozen; another customer's shopper neither reads it nor adds to it nor orders for its customer;
// a shopper with no shop account orders for nobody, a staff member named as a shopper orders nothing, and no line names an inactive product;
// an order past the stock is refused at its reservation (out-of-stock).
func TestCase17Paid(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	bob := s.Customer("bob")
	if c, out, _ := s.Do(bob, "POST", "/sales_orders", `{"customer_id":"`+s.customer+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("a shopper with no account orders for the customer: %d %v", c, out)
	}
	c2 := s.Make(s.sam, "/customers", `{"code":"C2","name":"Two"}`)
	s.Make(s.sam, "/shop_accounts", `{"shopper":"`+s.UserID("bob")+`","customer_id":"`+c2+`"}`)
	o := s.Make(s.eve, "/sales_orders", `{"customer_id":"`+s.customer+`"}`)
	if c, out, _ := s.Do(s.eve, "POST", "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+s.product+`","qty":1,"unit_price":"0.01"}`); c != 400 {
		t.Errorf("a line names its own price: %d %v", c, out)
	}
	off := s.world.product("P9", "1.00")
	if c := s.Patch(s.sam, "/products/"+off, `{"active":false}`); c != 200 {
		t.Fatalf("deactivate a product: %d", c)
	}
	if c, out, _ := s.Do(s.eve, "POST", "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+off+`","qty":1}`); !erptest.Refused(c, out, "product-inactive") {
		t.Errorf("a line of an inactive product: %d %v", c, out)
	}
	if c, out := cited(s.World, s.eve, "/sales_orders/"+o, "place", "", ""); !erptest.Refused(c, out, "no-lines") {
		t.Errorf("an empty order placed: %d %v", c, out)
	}
	s.Make(s.eve, "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+s.product+`","qty":3}`)
	// L5: another customer's shopper (bob, of C2)
	if c, out, _ := s.Do(bob, "GET", "/sales_orders/"+o, ""); c != 404 {
		t.Errorf("another shopper reads the order: %d %v", c, out)
	}
	if c, out, _ := s.Do(bob, "POST", "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+s.product+`","qty":1}`); !erptest.Refused(c, out, "placed-order-kept") {
		t.Errorf("another shopper adds a line to the order: %d %v", c, out)
	}
	if c, out, _ := s.Do(bob, "POST", "/sales_orders", `{"customer_id":"`+s.customer+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("another shopper orders for the customer: %d %v", c, out)
	}
	// L4: a shop account that names a staff member opens no order
	s.Make(s.sam, "/shop_accounts", `{"shopper":"`+s.UserID("kim")+`","customer_id":"`+c2+`"}`)
	if c, out, _ := s.Do(s.kim, "POST", "/sales_orders", `{"customer_id":"`+c2+`"}`); !erptest.Refused(c, out, "staff-not-shopper") {
		t.Errorf("a staff member orders as a shopper: %d %v", c, out)
	}
	if c := s.Move(s.eve, "/sales_orders/"+o, "place", ""); c != 200 {
		t.Fatalf("place: %d", c)
	}
	if c, out, _ := s.Do(s.eve, "POST", "/sales_order_lines", `{"sales_order_id":"`+o+`","product_id":"`+s.product+`","qty":1}`); !erptest.Refused(c, out, "placed-order-kept") {
		t.Errorf("a line added to a placed order: %d %v", c, out)
	}
	run := s.RunOn(s.FlowID("ops-order"), o)
	in := s.intent(o)
	id := in["id"].(string)
	if m, n := s.parties.Held(id); in["amount"] != "30.00" || m.Amount != "30.00" || n != 1 {
		t.Errorf("the gateway holds %v after %d posts; the intent is %v", m, n, in)
	}
	for name, tok := range map[string]string{"staff": s.sam, "eve": s.eve, "carrier": s.caller["carrier"]} {
		if c, out := attempt(s.World, s.sam, tok, "/payment_intents/"+id, "capture"); !erptest.RefusedOrHidden(c, out, "default") {
			t.Errorf("%s captures the payment: %d %v", name, c, out)
		}
	}
	if c, out := cited(s.World, s.caller["gateway"], "/payment_intents/"+id, "capture", "", ""); c != 200 {
		t.Fatalf("the gateway captures: %d %v", c, out)
	}
	ship := s.one(s.sam, "/shipments?sales_order_id="+o, "the shipment is sent", func(r map[string]any) bool { return r["status"] == "sent" })
	if c, out := cited(s.World, s.sam, "/shipments/"+ship["id"].(string), "deliver", "", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("staff deliver the shipment: %d %v", c, out)
	}
	if c, out := cited(s.World, s.caller["carrier"], "/shipments/"+ship["id"].(string), "deliver", "", ""); c != 200 {
		t.Fatalf("the carrier delivers: %d %v", c, out)
	}
	if got := s.Ends(run); got != "completed" {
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
	if len(invs) != 1 || invs[0]["status"] != "issued" || invs[0]["total"] != "30.00" || invs[0]["number"] == nil {
		t.Fatalf("the invoices of the customer: %v", invs)
	}
	inv := "/invoices/" + invs[0]["id"].(string)
	lines := s.Items(s.sam, "/invoice_lines?invoice_id="+invs[0]["id"].(string))
	if len(lines) != 1 || lines[0]["amount"] != "30.00" {
		t.Fatalf("the invoice lines: %v", lines)
	}
	// L2: the paid order's invoice is issued, so staff neither edit nor delete it, nor its line
	if c, out := patch(s.World, s.sam, inv, `{"due_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`); !erptest.Refused(c, out, "issued-invoice-frozen") {
		t.Errorf("staff patch the order's invoice: %d %v", c, out)
	}
	if c, out := remove(s.World, s.sam, inv); !erptest.Refused(c, out, "issued-invoice-kept") {
		t.Errorf("staff delete the order's invoice: %d %v", c, out)
	}
	if c, out := patch(s.World, s.sam, "/invoice_lines/"+lines[0]["id"].(string), `{"unit_price":"0.01"}`); !erptest.Refused(c, out, "run-invoice-lines-kept") {
		t.Errorf("staff patch the order's invoice line: %d %v", c, out)
	}

	// the hold expects the row out-of-stock: an order past the stock is no incident, its run cancels it (no person)
	big, run := s.order(8)
	got := s.Ends(run)
	hold := s.Steps(run)["reserve:0:hold"]
	if got != "completed" || erptest.Code(hold) != "not_allowed" || erptest.Row(hold) != "out-of-stock" {
		t.Errorf("an order of 8 with 7 in stock: %s", s.why(run))
	}
	if n := len(s.Items(s.sam, "/reservations?sales_order_id="+big)); n != 0 {
		t.Errorf("an order past the stock holds %d reservations", n)
	}
	if st := s.Get(s.eve, "/sales_orders/"+big)["status"]; st != "cancelled" {
		t.Errorf("the order past the stock is %v", st)
	}
}

// TestCase17ShortOrderReleased (H1): an order with a line short of stock is refused that line's hold by the row out-of-stock, which the hold
// expects, while another line's stock may be held. Three such orders would hold 9 of the 10 in stock for orders that never go on. Each run
// takes its own exit with no person: it deletes the order's reservations and cancels the order, and ends completed, so the stock is as it was and
// can be ordered again whole.
func TestCase17ShortOrderReleased(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	none, _ := s.world.level("PB", 0, 1) // in the catalogue, nothing in stock
	short := func() (order, run string) {
		order = s.Make(s.eve, "/sales_orders", `{"customer_id":"`+s.customer+`"}`)
		s.Make(s.eve, "/sales_order_lines", `{"sales_order_id":"`+order+`","product_id":"`+s.product+`","qty":3}`)
		s.Make(s.eve, "/sales_order_lines", `{"sales_order_id":"`+order+`","product_id":"`+none+`","qty":1}`)
		if c := s.Move(s.eve, "/sales_orders/"+order, "place", ""); c != 200 {
			t.Fatalf("place: %d", c)
		}
		return order, s.RunOn(s.FlowID("ops-order"), order)
	}
	for range 3 { // the leak of the review's probe A (9 of 10 held) is closed by each run's own exit
		o, run := short()
		if got := s.Ends(run); got != "completed" {
			t.Fatalf("a short order's run: %s", s.why(run))
		}
		if st := s.Get(s.eve, "/sales_orders/"+o)["status"]; st != "cancelled" {
			t.Errorf("the short order is %v: %s", st, s.why(run))
		}
		if st := s.Steps(run); st["void"]["status"] != "completed" || st["intent"] != nil {
			t.Errorf("the short order's run went on: %s", s.why(run))
		}
	}
	if held := s.Items(s.sam, "/reservations?product_id="+s.product); len(held) != 0 {
		t.Errorf("the short orders hold %v", held)
	}
	o, _ := s.order(10)
	s.intent(o)
	if held := s.Items(s.sam, "/reservations?sales_order_id="+o); len(held) != 1 || held[0]["qty"] != float64(10) {
		t.Errorf("the whole stock ordered again holds %v", held)
	}
}

// TestCase17RunInvoiceKept (DL1): with no INV series open, the paid and delivered order's run is an incident at its invoice's issue. Staff
// then neither change, add to nor delete the draft invoice and line the run made (created_by the flow ops-order: rows run-invoice-kept and
// run-invoice-lines-kept); once they open the series, the owner's retry issues the invoice at the order's total.
func TestCase17RunInvoiceKept(t *testing.T) {
	t.Parallel()
	s := newBareShop(t)
	s.AddRows("flow_run", `{"key":"world-owner-retries","when":{"all":[{"field":"$actor.id","eq":"`+s.OwnerID()+`"},{"field":"$request.action","in":["retry","patch"]},{"field":"$old.status","eq":"incident"}]},"then":{"effect":"allow"}}`)
	o, run := s.order(3)
	s.pays(o)
	if got := s.Ends(run); got != "incident" || s.Get(s.Owner(), "/flow_runs/"+run)["node"] != "bill" {
		t.Fatalf("a paid order with no INV series: %s", s.why(run))
	}
	invs := s.Items(s.sam, "/invoices?customer_id="+s.customer)
	if len(invs) != 1 || invs[0]["status"] != "draft" {
		t.Fatalf("the invoices of the customer: %v", invs)
	}
	id := invs[0]["id"].(string)
	line := "/invoice_lines/" + s.Items(s.sam, "/invoice_lines?invoice_id="+id)[0]["id"].(string)
	if c, out := patch(s.World, s.sam, line, `{"unit_price":"0.01"}`); !erptest.Refused(c, out, "run-invoice-lines-kept") {
		t.Errorf("staff patch the run's invoice line: %d %v", c, out)
	}
	if c, out, _ := s.Do(s.sam, "POST", "/invoice_lines", `{"invoice_id":"`+id+`","description":"extra","qty":1,"unit_price":"1.00"}`); !erptest.Refused(c, out, "run-invoice-lines-kept") {
		t.Errorf("staff add a line to the run's invoice: %d %v", c, out)
	}
	if c, out := remove(s.World, s.sam, line); !erptest.Refused(c, out, "run-invoice-lines-kept") {
		t.Errorf("staff delete the run's invoice line: %d %v", c, out)
	}
	if c, out := patch(s.World, s.sam, "/invoices/"+id, `{"due_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`); !erptest.Refused(c, out, "run-invoice-kept") {
		t.Errorf("staff patch the run's invoice: %d %v", c, out)
	}
	if c, out := remove(s.World, s.sam, "/invoices/"+id); !erptest.Refused(c, out, "run-invoice-kept") {
		t.Errorf("staff delete the run's invoice: %d %v", c, out)
	}
	s.Make(s.sam, "/number_series", `{"code":"INV","fiscal_year":`+strconv.Itoa(time.Now().UTC().Year())+`}`)
	if c := s.Move(s.Owner(), "/flow_runs/"+run, "retry", ""); c != 200 {
		t.Fatalf("the owner retries: %d", c)
	}
	s.Eventually("the run is done", func() bool { return s.Get(s.Owner(), "/flow_runs/"+run)["status"] == "completed" })
	if got := s.Get(s.sam, "/invoices/"+id); got["status"] != "issued" || got["total"] != "30.00" {
		t.Errorf("the run's invoice after the retry: %v", got)
	}
}

// TestCase17ReservedStockKept (M2): a staff move takes no stock an order holds (available is on hand less the reservations, the server's
// sums); what is not held moves. The order then ships out of its reservation and is invoiced.
func TestCase17ReservedStockKept(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	o, run := s.order(3)
	s.intent(o)
	if c, out := s.move(s.sam, s.product, -10); !erptest.Refused(c, out, "reserved-stock") {
		t.Errorf("staff move reserved stock out: %d %v", c, out)
	}
	if c, out := s.move(s.sam, s.product, -7); c != 201 {
		t.Fatalf("staff move the stock not held: %d %v", c, out)
	}
	if c, out := s.move(s.sam, s.product, -1); !erptest.Refused(c, out, "reserved-stock") {
		t.Errorf("staff move the last held unit: %d %v", c, out)
	}
	s.pays(o)
	if got := s.Ends(run); got != "completed" {
		t.Fatalf("the order's run: %s", s.why(run))
	}
	if stored, summed := s.onHand(s.product, s.level); stored != 0 || summed != 0 {
		t.Errorf("on hand %d stored, %d summed: want 0", stored, summed)
	}
	if invs := s.Items(s.sam, "/invoices?customer_id="+s.customer); len(invs) != 1 || invs[0]["total"] != "30.00" {
		t.Errorf("the invoices of the customer: %v", invs)
	}
}

// TestCase17UnpaidReleases: the gateway's link expires with no capture. The run's wait on the payment times out at the instant the gateway gave
// (expect wait_timeout; the wait's own row looks at its deadline), and the run expires the intent, releases the reservation and cancels the
// order; a capture after it is refused. A second order's run is paused before its link expires: a capture after `expires_at` is refused by the
// row link-expired in the capture's own transaction while the run's timeout has not settled, and the resumed run cancels the order.
func TestCase17UnpaidReleases(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.AddRows("flow_run", `{"key":"world-owner-pauses","when":{"all":[{"field":"$actor.id","eq":"`+s.OwnerID()+`"},{"field":"$request.action","in":["pause","resume","patch"]}]},"then":{"effect":"allow"}}`)
	s.parties.LinkLives(2 * time.Second)
	o, run := s.order(2)
	in := s.intent(o)
	id := in["id"].(string)
	if n := len(s.Items(s.sam, "/reservations?sales_order_id="+o)); n != 1 {
		t.Errorf("the placed order holds %d reservations", n)
	}
	expires, err := time.Parse(time.RFC3339, in["expires_at"].(string))
	if err != nil {
		t.Fatalf("the intent's expires_at: %v", in)
	}
	if !waitFor(2*time.Minute, func() bool { return s.Get(s.Owner(), "/flow_runs/"+run)["status"] != "running" }) || s.Ends(run) != "completed" {
		t.Fatalf("the unpaid order's run: %s", s.why(run))
	}
	if ended := time.Now(); ended.Sub(expires) > 15*time.Second {
		t.Errorf("the unpaid order's run ended %v after the link expired: P is five minutes", ended.Sub(expires))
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
	if c, out := cited(s.World, s.caller["gateway"], "/payment_intents/"+id, "capture", "", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("a capture after the expiry: %d %v", c, out)
	}
	if stored, _ := s.onHand(s.product, s.level); stored != 10 {
		t.Errorf("on hand %d, want 10", stored)
	}

	// link-expired, in a fixed order: the run paused before the link expires, the capture after it, then the resume
	s.parties.LinkLives(5 * time.Second)
	o, run = s.order(2)
	in = s.one(s.sam, "/payment_intents?sales_order_id="+o, "the intent is made", func(map[string]any) bool { return true })
	id = in["id"].(string)
	if c := s.Move(s.Owner(), "/flow_runs/"+run, "pause", ""); c != 200 {
		t.Fatalf("the owner pauses the run: %d", c)
	}
	in = s.intent(o)
	if expires, err = time.Parse(time.RFC3339, in["expires_at"].(string)); err != nil {
		t.Fatalf("the intent's expires_at: %v", in)
	}
	paused, err := time.Parse(time.RFC3339Nano, s.Get(s.Owner(), "/flow_runs/"+run)["paused_at"].(string))
	if err != nil || !paused.Before(expires) {
		t.Fatalf("the run was paused at %v, its link expires at %v", paused, expires)
	}
	time.Sleep(time.Until(expires) + 100*time.Millisecond)
	if c, out := cited(s.World, s.caller["gateway"], "/payment_intents/"+id, "capture", "", ""); !erptest.Refused(c, out, "link-expired") {
		t.Errorf("a capture after the link expired: %d %v", c, out)
	}
	if c := s.Move(s.Owner(), "/flow_runs/"+run, "resume", ""); c != 200 {
		t.Fatalf("the owner resumes the run: %d", c)
	}
	if s.Ends(run) != "completed" {
		t.Fatalf("the paused order's run: %s", s.why(run))
	}
	if st := s.Get(s.eve, "/sales_orders/"+o)["status"]; st != "cancelled" {
		t.Errorf("the paused unpaid order is %v", st)
	}
}

// TestCase17OwnerCompensates (19.8 L1): an unpaid order's run waits for the capture, and the owner compensates it (the owner's row on
// flow_run, as docs/flow.md shows it). ops-order's undos run, last first: the intent expires, the reservation is deleted and the order
// cancelled, and the run is compensated. The stock is whole again, and a capture after it is refused.
func TestCase17OwnerCompensates(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.AddRows("flow_run", `{"key":"world-owner-compensates","when":{"all":[{"field":"$actor.id","eq":"`+s.OwnerID()+`"},{"field":"$request.action","in":["compensate","patch"]}]},"then":{"effect":"allow"}}`)
	o, run := s.order(2)
	id := s.intent(o)["id"].(string)
	s.Eventually("the run waits for the capture", func() bool { return s.Steps(run)["link"]["status"] == "completed" })
	if c := s.Move(s.Owner(), "/flow_runs/"+run, "compensate", ""); c != 200 {
		t.Fatalf("the owner compensates: %d", c)
	}
	s.Eventually("the run is compensated", func() bool { return s.Get(s.Owner(), "/flow_runs/"+run)["status"] == "compensated" })
	if st := s.Get(s.eve, "/sales_orders/"+o)["status"]; st != "cancelled" {
		t.Errorf("the compensated order is %v", st)
	}
	if n := len(s.Items(s.sam, "/reservations?sales_order_id="+o)); n != 0 {
		t.Errorf("%d reservations left", n)
	}
	if st := s.Get(s.sam, "/payment_intents/"+id)["status"]; st != "expired" {
		t.Errorf("the compensated intent is %v", st)
	}
	if stored, _ := s.onHand(s.product, s.level); stored != 10 {
		t.Errorf("on hand %d, want 10", stored)
	}
	if c, out := cited(s.World, s.caller["gateway"], "/payment_intents/"+id, "capture", "", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("a capture after the compensation: %d %v", c, out)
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
