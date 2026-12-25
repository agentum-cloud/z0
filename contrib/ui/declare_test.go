// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/ui"
)

// menuOf is the menu of the page a person gets, as lines: the label of each group and the paths in it.
func menuOf(t *testing.T, doc map[string]json.RawMessage) (lines []string) {
	t.Helper()
	var groups []menuGroup
	if err := json.Unmarshal(doc["menus"], &groups); err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		name := g.Group
		if g.System {
			name = "(system)"
		}
		lines = append(lines, name+": "+strings.Join(paths(g.Links), " "))
	}
	return lines
}

// The groups stand in the order they are given in, then what is in none, then the system's. A person who may list nothing of a group does not have it, and is
// told no word that the application says of what they may not list.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheMenuHasOnlyWhatThisPersonMayList(t *testing.T) {
	s := newMenuSite(t,
		ui.Menu("Billing", "invoice_row"), ui.MenuIcon("Billing", "money"),
		ui.Menu("Papers", "note_row", "memo_row"),
		ui.Resource("invoice_row", ui.Columns("number", "created_at"), ui.Groups(ui.Group("For the auditors", "number"))),
		ui.Resource("memo_row", ui.Groups(ui.Group("For everybody", "number"))),
	)
	body, doc := s.page("accountant")
	if got, want := menuOf(t, doc), []string{"Billing: /invoice_rows", "Papers: /note_rows /memo_rows", ": /order_rows", "(system): /ui_appearances /ui_themes"}; !slices.Equal(got, want) {
		t.Errorf("the accountant's menu is %q; want %q", got, want)
	}
	for _, word := range []string{"For the auditors", `"money"`, `"invoice_row"`} {
		if !strings.Contains(body, word) {
			t.Errorf("the accountant's page does not have %s: the test below would pass for any page", word)
		}
	}
	body, doc = s.page("clerk")
	if got, want := menuOf(t, doc), []string{"Papers: /note_rows /memo_rows", ": /order_rows", "(system): /ui_appearances /ui_themes"}; !slices.Equal(got, want) {
		t.Errorf("the clerk's menu is %q; want %q", got, want)
	}
	for _, word := range []string{"invoice", "Billing", "auditors", "money"} {
		if strings.Contains(body, word) {
			t.Errorf("the clerk's page has the word %q, which is of what the clerk may not list", word)
		}
	}
	if !strings.Contains(body, "For everybody") {
		t.Error("the clerk's page does not have the groups of what the clerk may list")
	}
}

// Hidden is no permission: the menu has no entry, and the page, its API and its name in words are there for whoever the rules let list it.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAHiddenResourceIsStillServed(t *testing.T) {
	s := newMenuSite(t, ui.Resource("order_row", ui.Hidden()), ui.Resource("invoice_row", ui.Hidden()), ui.Resource("ui_theme", ui.Hidden()))
	_, doc := s.page("clerk")
	if got, want := menuOf(t, doc), []string{": /memo_rows /note_rows", "(system): /ui_appearances"}; !slices.Equal(got, want) {
		t.Errorf("the menu is %q; want %q", got, want)
	}
	var resources map[string]struct {
		Hidden bool
		Link   menuLink
	}
	if err := json.Unmarshal(doc["resources"], &resources); err != nil {
		t.Fatal(err)
	}
	if r := resources["order_row"]; !r.Hidden || r.Link != (menuLink{"/order_rows", "Order rows"}) {
		t.Errorf("the page of the hidden orders is told %+v; want their path and what they are called", r)
	}
	if _, told := resources["invoice_row"]; told {
		t.Error("the clerk is told of the hidden invoices, which the clerk may not list")
	}
	for _, target := range []string{"/app/order_rows", "/app/api/order_rows"} {
		if a := s.do("GET", target, "__Host-z0_session=clerk", navigation); a.status != 200 {
			t.Errorf("GET %s = %d; want 200: hidden is not forbidden", target, a.status)
		}
	}
	if a := s.do("GET", "/app/api/invoice_rows", "__Host-z0_session=clerk", fetch); a.status != 403 {
		t.Errorf("GET of the hidden invoices as the clerk = %d; want the 403 of the rules", a.status)
	}
}
