// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"testing"
)

// New bounds the fetches of client metadata documents in flight at 8 (docs/identity.md). The count is the literal 8, not cap(m.cimdSlots), which
// the other tests of the slots read: with seven slots held a new document is still fetched (the eighth is free), with eight held it is refused
// (a 503: the fetch waits for no slot), and no ninth slot exists.
func TestNewBoundsTheDocumentFetchesInFlightAt8(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	for i := range 7 {
		select {
		case r.m.cimdSlots <- struct{}{}:
		default:
			t.Fatalf("slot %d of 8 is not there: the bound is less than 8", i+1)
		}
	}
	if w := getWithin(t, r.m, authz(cfx{id: r.other("seven")}, chal), "198.51.100.1"); w.Code != http.StatusSeeOther {
		t.Errorf("a new document with seven slots held: %d, the eighth is free", w.Code)
	}
	select {
	case r.m.cimdSlots <- struct{}{}:
	default:
		t.Fatal("slot 8 of 8 is not there: the bound is less than 8")
	}
	select {
	case r.m.cimdSlots <- struct{}{}:
		t.Fatal("a 9th slot: the bound is more than 8")
	default:
	}
	if w := getWithin(t, r.m, authz(cfx{id: r.other("eight")}, chal), "198.51.100.2"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("a new document with all eight held: %d, want the refusal 503", w.Code)
	}
}
