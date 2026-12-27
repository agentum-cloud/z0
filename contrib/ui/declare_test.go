// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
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

// The words an application gives a list are in the menu and in what the page is told of it, whether it stands in a group or in none, and for one record too.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAListHasTheWordsTheApplicationGives(t *testing.T) {
	s := newMenuSite(t, ui.Menu("Papers", "note_row"), ui.Resource("note_row", ui.Called("Who may join", "app")), ui.Resource("order_row", ui.Called("Sales", "sale")))
	_, doc := s.page("clerk")
	for _, want := range []string{`{"path":"/note_rows","label":"Who may join","one":"app"}`, `{"path":"/order_rows","label":"Sales","one":"sale"}`} {
		for _, part := range []string{"menus", "resources"} {
			if !strings.Contains(string(doc[part]), want) {
				t.Errorf("the %s have no %s: %s", part, want, doc[part])
			}
		}
	}
	for _, words := range [][2]string{{"", "app"}, {"Apps", " "}} {
		if _, err := ui.New([]z0.Interface{NoteRow{}}, ui.WithSession(z0.Session{Cookie: "__Host-x", Login: "/login", Verify: menuVerify}), ui.Resource("note_row", ui.Called(words[0], words[1]))); err == nil || !strings.Contains(err.Error(), "are both needed") {
			t.Errorf("Called(%q, %q): %v", words[0], words[1], err)
		}
	}
}

// Of a submenu a person may list nothing of they get neither the submenu nor its name nor its icon, and of the icons of the others the drawing: each is in the
// page of whoever has what it stands for.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAnIconIsInThePageOfWhoeverHasWhatItStandsFor(t *testing.T) {
	s := newMenuSite(t,
		ui.Menu("Money", "order_row", "Bills"), ui.Submenu("Bills", "invoice_row"), ui.MenuIcon("Bills", "receipt-text"),
		ui.Resource("invoice_row", ui.Icon("banknote")), ui.Resource("order_row", ui.Icon("cart")), ui.Resource("ui_theme", ui.Icon("palette")),
	)
	icons := func(doc map[string]json.RawMessage) (names []string) {
		var of map[string]string
		if err := json.Unmarshal(doc["icons"], &of); err != nil {
			t.Fatal(err)
		}
		for name, d := range of {
			if !strings.HasPrefix(d, "M") {
				t.Errorf("the icon %q has the drawing %q", name, d)
			}
		}
		return slices.Sorted(maps.Keys(of))
	}
	body, doc := s.page("accountant")
	if got, want := icons(doc), []string{"banknote", "cart", "palette", "receipt-text"}; !slices.Equal(got, want) || !strings.Contains(body, `"submenu":"Bills","submenuIcon":"receipt-text"`) {
		t.Errorf("the accountant's icons are %q, want %q, with the submenu in the menu: %s", got, want, doc["menus"])
	}
	body, doc = s.page("clerk")
	if got, want := icons(doc), []string{"cart", "palette"}; !slices.Equal(got, want) {
		t.Errorf("the clerk's icons are %q; want %q", got, want)
	}
	for _, word := range []string{"Bills", "receipt-text", "banknote", "submenu"} {
		if strings.Contains(body, word) {
			t.Errorf("the clerk's page has the word %q, which is of what the clerk may not list", word)
		}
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
