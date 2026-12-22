// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The asserts 18.23 found naming no refusing row, rebuilt as erptest.Lint reads them (parsed, never built). Each line the lint must flag ends
// with the comment "flagged"; the named asserts below them are the fixes, which it leaves alone.
package lint_test

// G1 L3 (finance/ap_test.go:75, :80): a bill approved by its own writer, and by a voter who wrote a line, asserted by status alone.
func g1L3(t *testing.T, b *books, own string) {
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+own, "approve", "", ""); c != 403 { // flagged
		t.Errorf("the writer approves: %d %v", c, out)
	}
	if c, out := cited(b.World, b.sam, "/vendor_bills/"+own, "approve", b.kimVote, ""); c != http.StatusForbidden { // flagged
		t.Errorf("a voter who wrote a line approves: %d %v", c, out)
	}
	if c, out := cited(b.World, b.sam, "/vendor_bills/"+own, "approve", b.kimVote, ""); !erptest.Refused(c, out, "four-eyes") {
		t.Errorf("the fix: %d %v", c, out)
	}
}

// G2 L5 (ops/order_test.go): another shopper's order, line and customer, the IDOR asserts the review asked for.
func g2L5(t *testing.T, s *shop, bob, order string) {
	for _, want := range []int{404, 403, 403} { // flagged
		_ = want
	}
	if c, out, _ := s.Do(bob, "POST", "/sales_order_lines", `{"sales_order_id":"`+order+`"}`); c != 403 { // flagged
		t.Errorf("bob adds a line to eve's order: %d %v", c, out)
	}
	if c, out, _ := s.Do(bob, "POST", "/sales_order_lines", `{"sales_order_id":"`+order+`"}`); !erptest.Refused(c, out, "placed-order-kept") {
		t.Errorf("the fix: %d %v", c, out)
	}
}

// G4 L2 (agents/agents_test.go:551-557): the sponsor's assistant patches a profile it cannot read, and the test only says it was no success.
func g4L2(t *testing.T, w *erptest.World, helper, path string) {
	if c := w.Patch(helper, path, `{"pay_envelope":"99999.00"}`); c == 200 { // flagged
		t.Errorf("the assistant raises the envelope: %d", c)
	}
	switch c, _ := w.PatchOut(helper, path, `{"pay_budget":"99999.00"}`); {
	case c == 204: // flagged
		t.Fatalf("the assistant raises the budget")
	}
	if c, out := w.PatchOut(helper, path, `{"pay_envelope":"99999.00"}`); !erptest.RefusedOrHidden(c, out, "agents-fields-kept") {
		t.Errorf("the fix: %d %v", c, out)
	}
}

// G4 L6 (agents/agents_test.go, TestCase19Suspend): a suspended payer releases a run within its envelope.
func g4L6(t *testing.T, l *ledger, run string) {
	if c, out := l.release(l.payer, run, ""); c != 403 && c != 404 { // flagged
		t.Errorf("a suspended payer releases: %d %v", c, out)
	}
	if code := fmt.Sprint(out["status"]); code != "403" { // flagged
		t.Errorf("a step's refusal by status: %s", code)
	}
	if c, out := l.release(l.payer, run, ""); !erptest.Refused(c, out, "agents-release") {
		t.Errorf("the fix: %d %v", c, out)
	}
}

// G4 E1 (ops/quote_test.go:121-123): the agent approves, asserted by status, so a missing scope passes it as well as the rows.
func g4E1(t *testing.T, w *erptest.World, agent, quote string) {
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c != 403 { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c, out := w.MoveOut(agent, "/quotes/"+quote, "approve", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("the fix: %d %v", c, out)
	}
	// a 403 in a comment, and a success asserted as such, are no assert of a refusal
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c == 200 && quote == "" {
		t.Errorf("an && is a different check: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c == 200 {
		return
	}
}

// The shapes 19.11 F5 found the lint missing: a case list on the status, http.StatusOK and its kin, an || of successes, < 300 and /100 == 2.
func f5(t *testing.T, w *erptest.World, agent, quote string) {
	switch c := w.Move(agent, "/quotes/"+quote, "approve", ""); c {
	case 200, http.StatusNoContent: // flagged
		t.Fatal("the agent approves")
	case 404:
		t.Fatal("a refusal named by its own status is no success")
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c == http.StatusOK { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c == 200 || (c == http.StatusCreated) { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c < 300 { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c/100 == 2 { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c == 200 || c == 404 {
		t.Errorf("an || with a failure is a different check: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c < 400 && c != 200 {
		t.Errorf("an && is a different check: %d", c)
	}
}

// The other ways to write "a success": the two bounds together, a bound by another name, and a comparison written the other way round.
func bounds(t *testing.T, w *erptest.World, agent, quote string) {
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c >= 200 && c < 300 { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c < http.StatusMultipleChoices && c >= http.StatusOK { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c > 199 && c <= 299 { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); 200 <= c && 300 > c { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); 299 >= c { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); 2 == c/100 { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); http.StatusOK == c { // flagged
		t.Errorf("the agent approves: %d", c)
	}
	switch c := w.Move(agent, "/quotes/"+quote, "approve", ""); c / 100 {
	case 2: // flagged
		t.Fatal("the agent approves")
	case 5:
		t.Fatal("a server error is no success")
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c >= 200 && c < 500 {
		t.Errorf("bounds past a success are a different check: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); c >= 400 && c < 300 {
		t.Errorf("another lower bound is a different check: %d", c)
	}
	if c := w.Move(agent, "/quotes/"+quote, "approve", ""); 300 < c {
		t.Errorf("300 < c is c > 300, no success: %d", c)
	}
}
