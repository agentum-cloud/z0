// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// The four resources of the menu tests. An order, a memo and a note may be listed by anyone signed in; an invoice only by a person who holds
// the scope "invoice_rows:list". The comment of a resource is its title in the menu.
type (
	OrderRow   struct{ z0.Schema }
	InvoiceRow struct{ z0.Schema }
	MemoRow    struct{ z0.Schema }
	NoteRow    struct{ z0.Schema }
)

const (
	invoiceComment = "Invoices of the customers (private to billing)"
	memoComment    = "</script><script>alert(1)</script><!-- &amp; <img onerror=x>"
)

var noteComment = strings.Repeat("n", 500)

func rowFields() []z0.Field { return []z0.Field{z0.String("number").MaxLen(100)} }

func (OrderRow) Fields() []z0.Field   { return rowFields() }
func (InvoiceRow) Fields() []z0.Field { return rowFields() }
func (MemoRow) Fields() []z0.Field    { return rowFields() }
func (NoteRow) Fields() []z0.Field    { return rowFields() }

func (InvoiceRow) Comment() string { return invoiceComment }
func (MemoRow) Comment() string    { return memoComment }
func (NoteRow) Comment() string    { return noteComment }

// menuSeed is a table for each resource: a get and a list are allowed to the people the condition names, and what they made is theirs to do anything with,
// a memo and an order alone.
func menuSeed(t *testing.T) []byte {
	t.Helper()
	signedIn := `{"field":"$actor.present","eq":true}`
	billing := `{"field":"$request.scopes","has":"invoice_rows:list"}`
	var entries []string
	for resource, who := range map[string]string{"order_row": signedIn, "invoice_row": billing, "memo_row": signedIn, "note_row": signedIn} {
		own := ""
		if resource == "memo_row" || resource == "order_row" {
			own = `,{"key":"own","when":{"field":"created_by","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}`
		}
		entries = append(entries, fmt.Sprintf(`{"name":"menu-%s","resource":"%s","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],`+
			`"default":{"effect":"deny"},"rows":[{"key":"reads","when":{"all":[%s,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}%s]}}`,
			resource, resource, who, own))
	}
	return []byte("[" + strings.Join(entries, ",") + "]")
}

// menuVerify knows three people: a clerk, a manager, and an accountant who holds the scope "billing".
func menuVerify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "clerk", "manager":
	case "accountant":
		// a token that holds a name of the catalogue is checked: the accountant holds the read scope of every list of the menu
		p.Scopes = []string{"invoice_rows:list", "memo_rows:list", "note_rows:list", "order_rows:list", "ui_appearances:read", "ui_appearances:list", "ui_themes:read", "ui_themes:list"}
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

func newMenuSite(t *testing.T, opts ...ui.Option) *site {
	t.Helper()
	schemas := []z0.Interface{ui.UITheme{}, ui.UIAppearance{}, OrderRow{}, InvoiceRow{}, MemoRow{}, NoteRow{}}
	u, err := ui.New(schemas, append([]ui.Option{ui.WithThemes(), ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: menuVerify, Login: "/login"}), ui.InEveryMenu("ui_theme", "ui_appearance")}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return serveMenuSite(t, u)
}

// serveMenuSite serves the app of the menu tests with the pages of u, whatever of its resources u was given.
func serveMenuSite(t *testing.T, u *ui.UI) *site {
	t.Helper()
	schemas := []z0.Interface{ui.UITheme{}, ui.UIAppearance{}, OrderRow{}, InvoiceRow{}, MemoRow{}, NoteRow{}}
	login := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "login") })
	newPG(t, "testdata/menu_schema.sql")
	app, err := z0.New(schemas, append([]z0.Option{u.Plugin()}, platformtest.Fixture(menuSeed(t)), z0.WithAuth(aud, menuVerify, "https://idp.test"),
		withPublic(login, "/login"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return &site{t: t, srv: srv, ui: u}
}

type menuLink struct{ Path, Label string }

// page is the config of the page the person gets at /app.
func (s *site) page(who string) (body string, doc map[string]json.RawMessage) {
	s.t.Helper()
	a := s.do("GET", "/app", "__Host-z0_session="+who, navigation)
	m := configIn.FindStringSubmatch(a.body)
	if a.status != 200 || m == nil || json.Unmarshal([]byte(m[1]), &doc) != nil {
		s.t.Fatalf("GET /app as %s = %d\n%s", who, a.status, a.body)
	}
	return a.body, doc
}

// menu is the links of the menu of the page the person gets: the application's own, then the group of the system, which is last.
func (s *site) menu(who string) (own, system []menuLink) {
	s.t.Helper()
	_, doc := s.page(who)
	var groups []menuGroup
	if err := json.Unmarshal(doc["menus"], &groups); err != nil {
		s.t.Fatal(err)
	}
	if len(groups) != 2 || groups[0].System || !groups[1].System || groups[0].Group != "" {
		s.t.Fatalf("the menu of %s is %s; want one group of the application's own, then the one of the system", who, doc["menus"])
	}
	return groups[0].Links, groups[1].Links
}

// listsOf is the member lists of the config, which is absent where there is none.
func listsOf(doc map[string]json.RawMessage) json.RawMessage {
	if doc["lists"] == nil {
		return json.RawMessage("[]")
	}
	return doc["lists"]
}

func paths(links []menuLink) []string {
	var out []string
	for _, l := range links {
		out = append(out, l.Path)
	}
	return out
}

//testhygiene:serial t.Setenv: the environment is the process's
func TestTheMenuHoldsWhatThePersonMayListAndNothingElse(t *testing.T) {
	s := newMenuSite(t)
	all := []string{"/invoice_rows", "/memo_rows", "/note_rows", "/order_rows"}
	clerk := all[1:]
	// the module's own two resources, which the application lists; core's (decisions and flows) are the owners' alone, so neither person has them
	themes := []menuLink{{"/ui_appearances", "Theme in force"}, {"/ui_themes", "Themes"}}
	for range 2 { // one request after the other: nothing of the first is left for the second
		got, system := s.menu("accountant")
		if !slices.Equal(paths(got), all) || !slices.Equal(system, themes) {
			t.Errorf("the accountant's menu is %v and the system %v; want %v and %v", paths(got), system, all, themes)
		}
		if got[0].Label != invoiceComment || got[3].Label != "Order rows" {
			t.Errorf("the titles are %q and %q; want the comment of the resource, else its plural made readable", got[0].Label, got[3].Label)
		}
		if got, system := s.menu("clerk"); !slices.Equal(paths(got), clerk) || !slices.Equal(system, themes) {
			t.Errorf("the clerk's menu is %v and the system %v; want %v and %v", paths(got), system, clerk, themes)
		}
	}
	// what the clerk may not list is not in the page: not its link, not its title
	if body, _ := s.page("clerk"); strings.Contains(body, "/invoice_rows") || strings.Contains(body, "private to billing") {
		t.Errorf("the clerk's page names the invoices:\n%s", body)
	}
	// a request with no session never reaches the menu: the page is not served at all
	for _, cookie := range []string{"", "__Host-z0_session=nobody"} {
		if a := s.do("GET", "/app", cookie, navigation); a.status != 303 || strings.Contains(a.body, "z0-ui") {
			t.Errorf("GET /app with the cookie %q = %d; want 303 with no config", cookie, a.status)
		}
	}
}

// The group of the system is for whoever may read the rules. Anybody else has of it what the application names, and of the rest, which they may open all the same,
// the page is told the lists and no menu: their addresses open, and the names of people are read from them.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheGroupOfTheSystemIsForWhoeverMayReadTheRules(t *testing.T) {
	t.Setenv("Z0_OWNER", "manager") //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	schemas := []z0.Interface{ui.UITheme{}, ui.UIAppearance{}, OrderRow{}, InvoiceRow{}, MemoRow{}, NoteRow{}}
	session := ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: menuVerify, Login: "/login"})
	for _, c := range []struct {
		opts        []ui.Option
		menu, lists []string
	}{
		{nil, nil, []string{"/ui_appearances", "/ui_themes"}},
		{[]ui.Option{ui.InEveryMenu("ui_theme")}, []string{"/ui_themes"}, []string{"/ui_appearances"}},
	} {
		u, err := ui.New(schemas, append([]ui.Option{session, ui.WithThemes()}, c.opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		s := serveMenuSite(t, u)
		groups := func(who string) (system, lists []string) {
			_, doc := s.page(who)
			var menus []menuGroup
			var others []menuLink
			if err := errors.Join(json.Unmarshal(doc["menus"], &menus), json.Unmarshal(listsOf(doc), &others)); err != nil {
				t.Fatal(err)
			}
			for _, g := range menus {
				if g.System {
					system = append(system, paths(g.Links)...)
				}
			}
			return system, paths(others)
		}
		if system, lists := groups("clerk"); !slices.Equal(system, c.menu) || !slices.Equal(lists, c.lists) {
			t.Errorf("the clerk has the system %v and the lists %v; want %v and %v", system, lists, c.menu, c.lists)
		}
		if system, lists := groups("manager"); !slices.Contains(system, "/decisions") || !slices.Contains(system, "/ui_themes") || !slices.Equal(lists, []string{"/decision_versions"}) {
			t.Errorf("the owner has the system %v and the lists %v; want all of it in the menu, and the versions of the rules beside it", system, lists)
		}
		if a := s.do("GET", "/app/api/ui_appearances", "__Host-z0_session=clerk", fetch); a.status != 200 {
			t.Errorf("a list that is not in the menu = %d; want 200: it is no permission", a.status)
		}
	}
}

// The title is the comment of the resource, which an application writes as it likes: it is data in the config, never markup, and a
// comment of the longest size is not cut.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAHostileOrVeryLongTitleStaysDataInTheConfig(t *testing.T) {
	s := newMenuSite(t)
	body, doc := s.page("clerk")
	start := strings.Index(body, `id="z0-ui"`)
	start += strings.IndexByte(body[start:], '>') + 1
	inside := body[start : start+strings.Index(body[start:], "</script>")]
	if strings.ContainsAny(inside, "<>&") || strings.Count(body, "<script") != strings.Count(body, "</script>") {
		t.Errorf("the config holds a character that can end or open markup: %q", inside)
	}
	if strings.Contains(body, "alert(1)</script>") {
		t.Error("the hostile title is in the page as markup")
	}
	var labels = map[string]string{}
	own, _ := s.menu("clerk")
	for _, l := range own {
		labels[l.Path] = l.Label
	}
	if labels["/memo_rows"] != memoComment || labels["/note_rows"] != noteComment || len(labels["/note_rows"]) != 500 {
		t.Errorf("the titles did not come back as written: memo %q, note of %d bytes", labels["/memo_rows"], len(labels["/note_rows"]))
	}
	if len(doc["menus"]) == 0 {
		t.Error("no menus")
	}
}

func TestTheLinksOfThePersonArePathsOfTheApplicationOnly(t *testing.T) {
	t.Parallel()
	session := ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: verify, Login: "/login"})
	for name, with := range map[string]func(string) ui.Option{"logout": ui.WithLogout, "account": ui.WithAccount} {
		for _, href := range []string{
			"end_session", "//evil.example/x", "https://evil.example/x", "javascript:alert(1)", "/a b", "/a?b=1", "/a#b", "/a/../b", "/end_session/", "/",
			`/\evil`, "/%2e%2e/x", "/a\x00b", "/a\nb", `/a"b`, "/a<b", "/ứng",
		} {
			u, err := ui.New([]z0.Interface{ui.UITheme{}}, session, with(href))
			if err == nil || u != nil || !strings.Contains(err.Error(), "the "+name) {
				t.Errorf("the %s %q: New gave a page (%t) and the error %v; want no page and an error naming it", name, href, u != nil, err)
			}
		}
		for _, href := range []string{"/end_session", "/oauth/end_session", "/a:b@c"} {
			if _, err := ui.New([]z0.Interface{ui.UITheme{}}, session, with(href)); err != nil {
				t.Errorf("the %s %q: %v", name, href, err)
			}
		}
	}
}

//testhygiene:serial t.Setenv: the environment is the process's
func TestTheConfigCarriesTheLinksOfThePersonOnlyWhenTheApplicationGaveThem(t *testing.T) {
	_, doc := newMenuSite(t, ui.WithLogout("/end_session"), ui.WithAccount("/account")).page("clerk")
	if string(doc["logout"]) != `"/end_session"` || string(doc["account"]) != `"/account"` {
		t.Errorf("logout = %s and account = %s; want \"/end_session\" and \"/account\"", doc["logout"], doc["account"])
	}
	if _, doc := newMenuSite(t).page("clerk"); doc["logout"] != nil || doc["account"] != nil || string(doc["login"]) != `"/login"` {
		t.Errorf("the config has a link nobody gave: %s %s, or not the login of the session: %s", doc["logout"], doc["account"], doc["login"])
	}
}
