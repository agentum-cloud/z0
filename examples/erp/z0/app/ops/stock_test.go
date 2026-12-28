// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops_test

import (
	"strconv"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
)

// level is a stock level of a new product with the reorder point and quantity, as sam writes it; it answers the product and the level.
func (o *world) level(sku string, at, qty int) (product, level string) {
	o.T.Helper()
	product = o.product(sku, "10.00")
	return product, o.Make(o.sam, "/stock_levels", `{"product_id":"`+product+`","reorder_point":`+strconv.Itoa(at)+`,"reorder_qty":`+strconv.Itoa(qty)+`}`)
}

// move moves qty of the product as tok and answers the status and the answer.
func (o *world) move(tok, product string, qty int) (int, map[string]any) {
	c, out, _ := o.Do(tok, "POST", "/stock_moves", `{"product_id":"`+product+`","qty":`+strconv.Itoa(qty)+`}`)
	return c, out
}

// onHand is the level's on hand (the stored roll-up) and the sum of the product's moves (the read-time one).
func (o *world) onHand(product, level string) (stored, summed int) {
	o.T.Helper()
	n, _ := o.Get(o.sam, "/stock_levels/"+level)["on_hand"].(float64)
	return int(n), o.Count(`SELECT coalesce(sum(qty), 0)::int FROM stock_moves WHERE product_id = $1 AND deleted_at IS NULL`, product)
}

// TestCase03CrossesLevelOnce: the flow ops-reorder writes a reorder when a move takes the stock on hand from above the reorder point to it or
// below, once for each crossing: a move that stays above, or one that is already below, writes none; a restock and a new crossing write the
// second. No move takes the stock below zero (below-zero), on hand is the database's (a client cannot write it), and a product with no level
// takes no move (the Hook).
func TestCase03CrossesLevelOnce(t *testing.T) {
	t.Parallel()
	o := newWorld(t, false)
	p, l := o.level("P1", 5, 20)
	reorders := func() int { return len(o.Items(o.sam, "/reorders?stock_level_id="+l)) }
	steps := []struct{ qty, reorders int }{{15, 0}, {-3, 0}, {-4, 0}, {-3, 1}, {-2, 1}, {20, 1}, {-18, 2}}
	for _, s := range steps {
		if c, out := o.move(o.sam, p, s.qty); c != 201 {
			t.Fatalf("move %d: %d %v", s.qty, c, out)
		}
		o.drained(l)
		if s.reorders > 0 {
			o.Eventually("reorder "+strconv.Itoa(s.reorders), func() bool { return reorders() == s.reorders })
		}
		o.drained(l)
		if got := reorders(); got != s.reorders {
			t.Fatalf("after the move %d: %d reorders, want %d", s.qty, got, s.reorders)
		}
	}
	if r := o.Items(o.sam, "/reorders?stock_level_id="+l); r[0]["qty"] != float64(20) {
		t.Errorf("the reorder is %v", r[0])
	}
	if stored, summed := o.onHand(p, l); stored != 5 || summed != 5 {
		t.Errorf("on hand %d stored, %d summed: want 5", stored, summed)
	}
	if c, out := o.move(o.sam, p, -6); !erptest.Refused(c, out, "below-zero") {
		t.Errorf("a move below zero: %d %v", c, out)
	}
	if c, out := patch(o.World, o.sam, "/stock_levels/"+l, `{"on_hand":500}`); c != 400 {
		t.Errorf("staff write on hand: %d %v", c, out)
	}
	bare := o.product("P2", "1.00")
	if c, out := o.move(o.sam, bare, 5); c != 422 || out["code"] != "hook_refused" {
		t.Errorf("a move of a product with no level: %d %v", c, out)
	}
	fresh, _ := o.level("P3", 0, 1)
	if c, out := o.move(o.sam, fresh, -1); !erptest.Refused(c, out, "below-zero") { // the sum of no move is 0
		t.Errorf("a first move out of nothing: %d %v", c, out)
	}
}

// TestRollupConcurrentMoves: the two roll-ups agree under parallel moves. The stored on hand (the database's, computed again in each move's
// transaction) and the read-time sum of the moves (what below-zero reads) are equal after 20 moves in parallel, none lost; and parallel moves
// out of a small stock never take it below zero (the judge reads the sum in each move's SERIALIZABLE transaction, so two that would each
// pass alone are not both kept). A move the server answers 409 (contention) or 503 (its retry budget spent) is sent again, as a client does,
// a bounded number of times; the sums are asserted on the moves that landed.
func TestRollupConcurrentMoves(t *testing.T) {
	t.Parallel()
	o := newWorld(t, false)
	p, l := o.level("P1", 0, 1)
	if c, out := o.move(o.sam, p, 100); c != 201 {
		t.Fatalf("stock in: %d %v", c, out)
	}
	send := func(q int) (c int, out map[string]any) { // a 409 or a 503 sent again, up to 20 tries
		for range 20 {
			if c, out = o.move(o.sam, p, q); c != 409 && c != 503 {
				return c, out
			}
		}
		return c, out
	}
	answers := func(qtys ...int) ([]int, []map[string]any) {
		got, outs := make([]int, len(qtys)), make([]map[string]any, len(qtys))
		var wg sync.WaitGroup
		for i, q := range qtys {
			wg.Go(func() { got[i], outs[i] = send(q) })
		}
		wg.Wait()
		return got, outs
	}
	codes := func(qtys ...int) []int { got, _ := answers(qtys...); return got }
	var qtys []int
	for range 10 {
		qtys = append(qtys, -5, 3)
	}
	landed := 100
	for i, c := range codes(qtys...) {
		switch c {
		case 201:
			landed += qtys[i]
		case 409, 503:
			t.Logf("the parallel move %d of %d did not land in 20 tries: %d", i, qtys[i], c)
		default:
			t.Errorf("the parallel move %d of %d: %d", i, qtys[i], c)
		}
	}
	if stored, summed := o.onHand(p, l); stored != landed || summed != landed || stored < 0 {
		t.Fatalf("after 20 parallel moves: %d stored, %d summed, want %d (the moves that landed)", stored, summed, landed)
	}
	if c, out := send(10 - landed); c != 201 {
		t.Fatalf("down to 10: %d %v", c, out)
	}
	kept := 0
	got, outs := answers(-2, -2, -2, -2, -2, -2, -2, -2)
	for i, c := range got {
		switch {
		case c == 201:
			kept++
		case !erptest.Refused(c, outs[i], "below-zero"):
			t.Errorf("a parallel move out: %d %v", c, outs[i])
		}
	}
	if stored, summed := o.onHand(p, l); kept != 5 || stored != 10-2*kept || summed != stored || stored < 0 {
		t.Errorf("8 moves of 2 out of 10: %d kept, %d stored, %d summed; want 5 and 0", kept, stored, summed)
	}
}

// TestARefusalTellsAShopperNoStock: a shopper who asks for a move or a hold gets one answer whatever the quantity: below, at and above what is on hand
// (10), and what is on hand and not held (6).
func TestARefusalTellsAShopperNoStock(t *testing.T) {
	t.Parallel()
	s := newBareShop(t)
	order, _ := s.order(4)
	s.Eventually("the order holds its stock", func() bool { return len(s.Items(s.sam, "/reservations?product_id="+s.product)) == 1 })
	line := s.Items(s.sam, "/sales_order_lines?sales_order_id="+order)[0]["id"].(string)
	for _, who := range []string{s.eve, s.Customer("bob")} {
		for _, qty := range []int{5, 0, -1, -6, -7, -10, -11} {
			if c, out := s.move(who, s.product, qty); !erptest.Refused(c, out, "staff-only") {
				t.Errorf("a shopper moves %d: %d %v", qty, c, out)
			}
		}
		for _, qty := range []string{"1", "6", "7", "10", "11"} {
			if c, out, _ := s.Do(who, "POST", "/reservations", `{"product_id":"`+s.product+`","sales_order_id":"`+order+`","sales_order_line_id":"`+line+`","qty":`+qty+`}`); !erptest.Refused(c, out, "default") {
				t.Errorf("a shopper holds %s: %d %v", qty, c, out)
			}
		}
	}
}
