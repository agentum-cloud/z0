// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// switchOn turns ConfirmSeparatePerson on (the switch is off, so one person proposes and confirms it).
func (h hi) switchOn() string {
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"true"}`)
	h.waitProbe("10 5 true")
	return id
}

// A client cannot write who proposed or what is proposed: a PATCH that names them is a write that changes no value, and the row keeps
// its proposers, so the person whose agent proposed still may not confirm.
func TestAClientCannotRewriteTheProposersOrTheProposal(t *testing.T) {
	h := newHI(t)
	h.switchOn()
	rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"value":"6"}`) // bob replaces the proposal of ann's agent
	h.must(200, "ann", "PATCH", "/settings/"+rid, `{"proposers":"[\"bob\"]","proposed_value":"99","proposed_by":"bob"}`)
	_, m := h.call("ann", "GET", "/settings/"+rid, "")
	if str(m, "proposed_value") != "6" || str(m, "proposed_by") != "bob" || str(m, "proposers") != `["agent7","ann","bob"]` || str(m, "proposal") != "set" {
		t.Fatalf("a client rewrote the proposal: %v", m)
	}
	if c, m := h.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"6"}`); c != 422 {
		t.Fatalf("ann confirms after rewriting the proposers: %d %v", c, m)
	}
	_, m = h.call("ann", "GET", "/settings/"+rid, "")
	if m["value"] != nil || str(m, "status") != "inactive" || str(m, "proposed_value") != "6" {
		t.Fatalf("the row changed: %v", m)
	}
}

// The agent of a proposal is one of its proposers, so a person who is that agent's id may not confirm it either.
func TestTheAgentIdOfAProposerMayNotConfirm(t *testing.T) {
	h := newHI(t)
	h.switchOn()
	rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"value":"6"}`) // bob replaces it: the agent is now only in the list of proposers
	if c, m := h.call("agent7id", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"6"}`); c != 422 {
		t.Fatalf("a principal whose id is the proposer's agent confirms: %d %v", c, m)
	}
	h.must(200, "carol", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"6"}`)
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
	h.waitProbe("10 5 false")
	if c, _ := h.call("ann", "GET", "/settings/"+rid, ""); c != 404 {
		t.Fatalf("the deleted proposal is still there: %d", c)
	}
}
