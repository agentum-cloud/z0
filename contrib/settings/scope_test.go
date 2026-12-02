// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// A write of a key that names its own scope needs that scope, set, patch, confirm and delete alike; settings:update does not do. The refusal
// is the 403 of every refused write (it names settings:update and settings:reveal for every key, so it tells nothing of this one), or the 404
// of a record the caller may not read: ann reads the record here, so she gets the 403.
func TestASettingWithItsOwnScopeAsksForIt(t *testing.T) {
	h := newHI(t)
	h.must(403, "ann", "POST", "/settings", `{"key":"shop.bill.limit","value":"7"}`)
	id := str(h.must(201, "biller", "POST", "/settings", `{"key":"shop.bill.limit","value":"7"}`), "id")
	path := "/settings/" + id
	// ann has settings:update only: she may read but write nothing of it
	for _, tc := range [][3]string{
		{"PATCH", `{"value":"8"}`, "patch"},
		{"PATCH", `{"proposal":"none","proposed_value":"7"}`, "confirm"},
		{"DELETE", ``, "delete"},
	} {
		if c, m := h.call("ann", tc[0], path, tc[1]); c != 403 {
			t.Errorf("ann %s of a key of billing:admin: %d %v", tc[2], c, m)
		}
	}
	// bill has the scope: patch (a new proposal), confirm, delete
	h.must(200, "biller", "PATCH", path, `{"value":"8"}`)
	h.must(200, "biller", "PATCH", path, `{"proposal":"none","proposed_value":"8"}`)
	if str(h.must(200, "ann", "GET", path, ""), "value") != "8" {
		t.Fatal("the confirm of the biller did not apply")
	}
	h.must(200, "biller", "PATCH", path, `{"proposal":"reset"}`)
	h.must(200, "biller", "PATCH", path, `{"proposal":"none"}`)
	h.must(204, "biller", "DELETE", path, "")
}
