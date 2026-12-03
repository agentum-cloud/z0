// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// A client cannot write who proposed or what is proposed: a PATCH that names them is a write that changes no value, and the row keeps
// its proposers.
func TestAClientCannotRewriteTheProposersOrTheProposal(t *testing.T) {
	h := newHI(t)
	rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"value":"6"}`) // bob replaces the proposal of ann's agent
	h.must(200, "ann", "PATCH", "/settings/"+rid, `{"proposers":"[\"bob\"]","proposed_value":"99","proposed_by":"bob"}`)
	_, m := h.call("ann", "GET", "/settings/"+rid, "")
	if str(m, "proposed_value") != "6" || str(m, "proposed_by") != "bob" || str(m, "proposers") != `["agent7","ann","bob"]` || str(m, "proposal") != "set" {
		t.Fatalf("a client rewrote the proposal: %v", m)
	}
}

// A reset needs an override in force: a first proposal that nobody confirmed is not one.
func TestResetNeedsAnOverrideInForce(t *testing.T) {
	h := newHI(t)
	rid := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	if c, m := h.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"reset"}`); c != 422 || str(m, "detail") == "" {
		t.Fatalf("a reset of a key with nothing in force: %d %v", c, m)
	}
}

// Any updater deletes a first proposal that was never confirmed: it removes the proposal and nothing in force.
func TestAnUpdaterMayDeleteAPendingFirstProposal(t *testing.T) {
	h := newHI(t)
	rid := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	h.must(204, "bob", "DELETE", "/settings/"+rid, "")
	h.waitProbe("10 5")
	if c, _ := h.call("ann", "GET", "/settings/"+rid, ""); c != 404 {
		t.Fatalf("the deleted proposal is still there: %d", c)
	}
}
