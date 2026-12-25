// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"testing"
)

// approvedBale makes Bob's request for the create of a bale of weight 5, has Alice approve it, and has Bob create the bale citing it: the id of
// the request and of the bale.
func approvedBale(t *testing.T, f *apFix) (request, bale string) {
	t.Helper()
	request = f.make(apBob, "/approval_requests", `{"operation":"create_bale","input":{"weight":5},"expires_at":"`+inAnHour()+`"}`)
	if code, b := f.vote(apAlice, request); code != 201 {
		t.Fatalf("Alice's vote: %d %s", code, b)
	}
	code, b := f.do(apBob, "POST", "/bales", `{"weight":5}`, "Approval-Request", request)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); code != 201 || err != nil || rec.ID == "" {
		t.Fatalf("the approved create: %d %s", code, b)
	}
	return request, rec.ID
}

// Law: Audit.erase_scrubs. N1 of the G4 security round 2: the request of a create names no record until the create has made one, so the run
// stamps the id of the record it made into the request's record_id (in its own transaction), and the erase of that record masks the input
// the request holds; a record not erased leaves its request as it is.
func TestAnApprovedCreateIsMaskedByTheEraseOfItsRecord(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"bale": createNeedsApproval}, map[string]string{"bale": votesInput}, Bale{})
	kept, keptBale := approvedBale(t, f)
	gone, goneBale := approvedBale(t, f)
	for _, r := range []struct{ request, bale string }{{kept, keptBale}, {gone, goneBale}} {
		if got := f.stored(r.request)["record_id"]; got != r.bale {
			t.Fatalf("the used request names %v, want the bale %s it made", got, r.bale)
		}
	}
	if code, b := f.do(apBob, "DELETE", "/bales/"+goneBale, "", "If-Match", `"1.z0"`); code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if code, b := f.do(apBob, "POST", "/bales/"+goneBale+"/erase", "", "If-Match", `"2.z0"`); code != 204 {
		t.Fatalf("erase: %d %s", code, b)
	}
	if got := f.stored(gone)["input"]; !jsonEq(got, `{"weight":{"changed":true}}`) {
		t.Errorf("the input of the erased bale's request is %v, want it masked", got)
	}
	if got := f.stored(kept)["input"]; !jsonEq(got, `{"weight":5}`) {
		t.Errorf("the input of the request of a bale that was not erased is %v, want it as it was", got)
	}
}

// jsonEq says whether got, a stored member, is the JSON want.
func jsonEq(got any, want string) bool {
	var w any
	_ = json.Unmarshal([]byte(want), &w) // marshalling both sorts the keys
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(w)
	return string(a) == string(b)
}
