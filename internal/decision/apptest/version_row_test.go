// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"strings"
	"testing"
)

// A row may name `version`: the save check allowed it and the scope refused it at run time, so a table that passed the check failed on the
// first request. Here one row hides a refund from its second version on, another refuses a write that would make the third, and a get, a
// list and a write each honour them, the list showing what a get shows. (The table is judged through decision_versions.)
func TestARowOnVersionWorksOnGetListAndWrite(t *testing.T) {
	t.Parallel()
	a := newJudged(t)
	hide := row("worn-out", "deny", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"amount","eq":100},{"field":"version","gte":2}]}`)
	freeze := row("frozen", "deny", `{"all":[`+actionIn(`"patch","delete"`)+`,{"field":"amount","eq":200},{"field":"version","gte":3}]}`)
	var d string
	a.opened(func() { d = a.decision("refunds-access", "refund") })
	a.put(d, "version rows",
		permTable("", row("all", "allow", actionIn(`"get","list","create","patch"`))+","+hide+","+freeze))
	listed := func(id string) bool {
		t.Helper()
		_, out, _ := send(t, "ann", "GET", a.url+"/refunds", "")
		return strings.Contains(out, id)
	}
	p := a.want(201, "POST", "/refunds", `{"amount":100}`)["id"].(string) // version 1
	a.want(200, "GET", "/refunds/"+p, "")
	if !listed(p) {
		t.Fatalf("version 1: not listed")
	}
	a.want(200, "PATCH", "/refunds/"+p, `{"amount":100}`) // judged on version 2, passes: the row of the writes names another amount
	if code, _, _ := send(t, "ann", "GET", a.url+"/refunds/"+p, ""); code != 404 {
		t.Errorf("a get of a record at version 2: %d, want the 404 of a record the scope leaves out", code)
	}
	if listed(p) {
		t.Errorf("a list shows a record that a get refuses")
	}

	q := a.want(201, "POST", "/refunds", `{"amount":200}`)["id"].(string)
	a.want(200, "PATCH", "/refunds/"+q, `{"amount":200}`) // version 2
	a.want(403, "PATCH", "/refunds/"+q, `{"amount":200}`, `"row":"frozen"`)
	a.want(200, "GET", "/refunds/"+q, "")
	if !listed(q) {
		t.Errorf("the amount the row does not name stays read")
	}
}

// A saved version that reads values and path is checked when saved, put in force and judged: the rows allow the folders a values input
// names and a path through the tree locks.
func TestListsASavedVersionIsCheckedAndJudged(t *testing.T) {
	t.Parallel()
	a := newJudgedBy(t, verify, Folder{})
	table := func(edge string) string {
		return permTable(`[{"name":"shown","value":{"values":{"resource":"folder","field":"id","where":{"any":[{"field":"name","eq":"open"},{"field":"name","eq":"under"}]}}}},`+
			`{"name":"up","value":{"path":{"resource":"folder","edge":"`+edge+`","from":{"ref":"$record.parent_id"}}}},`+
			`{"name":"locked","value":{"count":{"resource":"folder","where":{"all":[{"field":"id","in":{"ref":"$input.up"}},{"field":"name","eq":"locked"}]}}}}]`,
			row("shown", "allow", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"id","in":{"ref":"$input.shown"}}]}`)+","+
				row("locked", "deny", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"$input.locked","gt":0}]}`))
	}
	ids, d := map[string]string{}, ""
	a.opened(func() {
		make := func(name, parent string) {
			if parent != "" {
				parent = `,"parent_id":"` + ids[parent] + `"`
			}
			ids[name] = a.want(201, "POST", "/folders", `{"name":"`+name+`"`+parent+`}`)["id"].(string)
		}
		make("locked", "")
		make("a", "locked")
		make("under", "a")
		make("open", "")
		make("other", "")
		d = a.decision("folders-access", "folder")
		// a path along a field that is no edge is refused at save
		a.want(422, "POST", "/decision_versions", versionOf(d, table("name")), "hook_refused")
	})
	a.put(d, "lists", table("parent_id"))

	_, out, _ := send(t, "ann", "GET", a.url+"/folders", "")
	for name, want := range map[string]bool{"open": true, "under": false, "other": false, "a": false, "locked": false} {
		if got := strings.Contains(out, ids[name]); got != want {
			t.Errorf("list: %s seen %v, want %v: %s", name, got, want, out)
		}
	}
	if code, _, _ := send(t, "ann", "GET", a.url+"/folders/"+ids["open"], ""); code != 200 {
		t.Errorf("get of the open folder: %d", code)
	}
	if code, _, _ := send(t, "ann", "GET", a.url+"/folders/"+ids["under"], ""); code != 404 {
		t.Errorf("get of a folder the path locks: %d, want 404", code)
	}
}
