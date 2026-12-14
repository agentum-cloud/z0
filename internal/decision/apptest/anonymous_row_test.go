// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// 18.49 (Audience.lean: visitor_needs_anonymous_row, visitor_store_follows_anonymous_row, no_anonymous_row_admits_no_visitor,
// unmarked_rows_invisible): a visitor is admitted by an allow row that carries "anonymous": true, whatever its condition reads, and by
// no other.

// getCode is the status a caller gets for the record labelled label.
func getCode(w *World, tok, label string) int {
	w.T.Helper()
	i := slices.IndexFunc(w.Recs, func(r map[string]any) bool { return r["label"] == label })
	code, _ := w.Call(tok, "GET", "/items/"+w.Recs[i]["id"].(string), "")
	return code
}

const statusNewOrOpen = `{"field":"status","in":["new","open"]}`

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAMarkedRowAdmitsAVisitorOnGetAndList(t *testing.T) {
	w := seeded(t)
	w.Install(TableJSON("", VisitorRowJSON("pub", "allow", anyList+","+statusNewOrOpen)))
	same(t, "list", w.visible(""), "a", "b")
	for label, want := range map[string]bool{"a": true, "b": true, "c": false, "d": false} {
		if got := getCode(w, "", label) == 200; got != want {
			t.Errorf("get %s: allowed %v, want %v", label, got, want)
		}
	}
	// a marked row that no record meets: the visitor is let in and sees nothing (it is not the 401 of no row)
	w.Install(TableJSON("", VisitorRowJSON("none", "allow", anyList+`,{"field":"amount","gt":1000}`)))
	same(t, "a row false on every record", w.visible(""))
}

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestADenyRowStillFiresForAVisitor(t *testing.T) {
	w := seeded(t)
	w.Install(TableJSON("", VisitorRowJSON("pub", "allow", anyList), RowJSON("closed", "deny", anyList+`,{"field":"status","eq":"closed"}`)))
	// c is closed; d has no status, a deny row on a NULL fires (closed by default), so neither is listed
	same(t, "list", w.visible(""), "a", "b")
	for label, want := range map[string]bool{"a": true, "b": true, "c": false, "d": false} {
		if got := getCode(w, "", label) == 200; got != want {
			t.Errorf("get %s: allowed %v, want %v", label, got, want)
		}
	}
}

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestARowThatNamesVisitorsWithoutTheMemberAdmitsNoVisitor(t *testing.T) {
	w := seeded(t)
	for name, row := range map[string]string{
		"an atom on the field":      RowJSON("r", "allow", anyList+`,{"field":"$request.anonymous","eq":true}`),
		"an any over the atom":      RowJSON("r", "allow", `{"any":[{"field":"$request.anonymous","eq":true},{"field":"$actor.present","eq":true}]}`),
		"a reference as a value":    RowJSON("r", "allow", anyList+`,{"field":"flag","eq":{"ref":"$request.anonymous"}}`),
		"the member false":          `{"key":"r","anonymous":false,"when":{"all":[` + anyList + `]},"then":{"effect":"allow"}}`,
		"marked, but a deny is not": RowJSON("r", "deny", anyList+`,{"field":"$request.anonymous","eq":true}`),
	} {
		w.Install(TableJSON("", row))
		same(t, name+": list", w.visible(""), "403")
		if code := getCode(w, "", "a"); code == 200 {
			t.Errorf("%s: get answered 200", name)
		}
	}
}

// The plan alone: a visitor's request is refused with no scope when no allow row is marked, and the store is never asked.
func TestAnUnmarkedTableGivesAVisitorNoScope(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	visitor := z0.Request{Resource: "item", Op: z0.OpList, Anonymous: true}
	for name, c := range map[string]struct {
		doc     string
		allowed bool
	}{
		"unmarked": {srcDoc(RowJSON("a", "allow", anyList+`,{"field":"$request.anonymous","eq":true}`)), false},
		"marked":   {srcDoc(VisitorRowJSON("a", "allow", anyList)), true},
	} {
		d := Checked(t, cat, "item", c.doc)
		ans, _, err := onPlan(decision.Compile(cat, cat.Resources["item"], d)).Decide(visitor, decision.Credential{})
		if err != nil || ans.Allowed != c.allowed {
			t.Errorf("%s: allowed %v (%v), want %v", name, ans.Allowed, err, c.allowed)
		}
	}
}

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAnUnmarkedRowAnywhereChangesNothingForAVisitor(t *testing.T) {
	w := seeded(t)
	marked := VisitorRowJSON("pub", "allow", anyList+","+statusNewOrOpen)
	signedIn := RowJSON("members", "allow", anyList+`,{"field":"$actor.present","eq":true}`)
	everyone := RowJSON("all", "allow", anyList)
	for name, rows := range map[string][]string{
		"first":  {signedIn, everyone, marked},
		"middle": {signedIn, marked, everyone},
		"last":   {marked, signedIn, everyone},
	} {
		w.Install(TableJSON("", rows...))
		same(t, name+": a visitor", w.visible(""), "a", "b")
		same(t, name+": a person", w.visible("ann"), "a", "b", "c", "d")
	}
}
