// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"strings"
	"testing"
)

// A row may name `version`: the save check allowed it and the scope refused it at run time, so a table that passed the check failed on the
// first request. Here one row hides a record from its second version on, another refuses a write that would make the third, and a get, a
// list and a write each honour them, the list showing what a get shows.
func TestARowOnVersionWorksOnGetListAndWrite(t *testing.T) {
	hide := `{"key":"worn-out","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"key","eq":"shop.api.rate"},{"field":"version","gte":2}]},"then":{"effect":"deny"}}`
	freeze := `{"key":"frozen","when":{"all":[{"field":"$request.action","in":["patch","delete"]},{"field":"key","eq":"shop.api.rate2"},{"field":"version","gte":3}]},"then":{"effect":"deny"}}`
	a := newSettingsApp(t, settingsDoc(metaSettingsOne, hide, freeze))
	listed := func(path string) bool {
		t.Helper()
		_, out, _ := send(t, "ann", "GET", a.url+"/settings", "")
		return strings.Contains(out, strings.TrimPrefix(path, "/settings/"))
	}
	p := a.propose("ann") // version 1
	if c, _ := a.call("ann", "GET", p, ""); c != 200 || !listed(p) {
		t.Fatalf("version 1: a get answers %d, listed %v", c, listed(p))
	}
	if c := a.reject("ann", p); c != 200 { // the write is judged on version 2 and passes: the row of the writes names another key
		t.Fatalf("a patch to version 2: %d", c)
	}
	if c, _ := a.call("ann", "GET", p, ""); c != 404 {
		t.Errorf("a get of a record at version 2: %d, want the 404 of a record the scope leaves out", c)
	}
	if listed(p) {
		t.Errorf("a list shows a record that a get refuses")
	}

	code, m := a.call("ann", "POST", "/settings", `{"key":"shop.api.rate2","value":"5"}`)
	if code != 201 {
		t.Fatalf("create: %d %v", code, m)
	}
	q := "/settings/" + m["id"].(string)
	if c := a.reject("ann", q); c != 200 { // version 2
		t.Fatalf("a patch to version 2: %d", c)
	}
	if c, _ := a.call("ann", "PATCH", q, `{"value":"6"}`); c != 403 {
		t.Errorf("a patch that makes version 3: %d, want the 403 of the row", c)
	}
	if c, _ := a.call("ann", "GET", q, ""); c != 200 || !listed(q) {
		t.Errorf("the key the row does not name stays read: %d, listed %v", c, listed(q))
	}
}
