// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"cmp"
	"context"
	_ "embed" // the short forms
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0"
)

// menuEntry is one place the menu may offer: the link, whether it is one of the application's own places or of the group of the system, and the
// resource the viewer must be allowed to list for it to be shown; for a page of the application ([Page]), what they need instead.
type menuEntry struct {
	resource string
	needs    []need
	group    string // the label of its [Menu], and the icon of that; empty when it is in none
	icon     string
	system   bool
	link     linkConfig
}

// asks are the questions whose yes shows e.
func (e menuEntry) asks() []need {
	if e.needs != nil {
		return e.needs
	}
	return []need{{e.resource, z0.OpList}}
}

// ownTitles are the titles of this module's two resources, and what one record of each is called, which it knows by name because they are its own.
// They are the system's wherever the application lists them: [New] reads the base theme from its list.
var ownTitles = map[string][2]string{"ui_theme": {"Themes", "theme"}, "ui_appearance": {"Theme in force", "theme in force"}}

// systemFirst are the resources of core, and two of its modules, that the group of the system begins with, in this order, before the others by their titles: what waits for a
// person, what they may do, and what runs by itself. A title is given where the plural is not what a person calls it.
var systemFirst = []struct{ resource, title, one string }{
	{"approval_request", "Approvals", "request for approval"},
	{"decision", "Rules", "rule"},
	{"flow", "Flows", "flow"},
	{"flow_run", "Flow runs", "flow run"},
	{"setting", "Settings", "setting"},
	{"audit", "Audit trail", "entry of the audit trail"},
}

// systemUnder are the resources of core whose records a person reads on the page of another: the versions of a rule or of a flow, the votes on a
// request, the steps, the waits and the scans of a run. The menu has no place for them; their addresses are pages as those of any list.
var systemUnder = []string{"approval", "decision_version", "flow_version", "flow_step", "flow_wait", "flow_scan"}

// systemPlace is where a resource stands in the group of the system: the index in systemFirst, or behind all of them.
func systemPlace(resource string) int {
	if i := slices.IndexFunc(systemFirst, func(f struct{ resource, title, one string }) bool { return f.resource == resource }); i >= 0 {
		return i
	}
	return len(systemFirst)
}

// menuEntries is every entry of the resources named in own, one for each that has a list route, in the order of the
// paths; ops holds core's too, which are the system's. The link is the path of the list under the prefix and the title is the Comment of the
// resource, else its plural made readable. It holds no viewer: who sees which entry is [shownTo].
func menuEntries(ops []z0.Operation, own []string) []menuEntry {
	var entries []menuEntry
	for _, op := range ops {
		if op.Op != z0.OpList || !slices.Contains(own, op.Resource) || strings.Count(op.Path, "/") != 1 || strings.ContainsAny(op.Path, "{}") {
			continue // a list of a part of a record is not a place of its own
		}
		title := cmp.Or(op.Description, readable(strings.TrimPrefix(op.Path, "/")))
		one := oneOf(op.Resource, title)
		if words, ours := ownTitles[op.Resource]; ours {
			title, one = words[0], words[1]
		}
		entries = append(entries, menuEntry{resource: op.Resource, link: linkConfig{Path: op.Path, Label: title, One: one}})
	}
	return entries
}

// systemOf gives the entries of every resource of the app that [New] was not given: core's own and those of the plugins. The app says which they
// are (the entry document of its API, docs/hypermedia.md section 3.1), so no list of names is kept here. It is asked once, by the first request, and
// kept, because the resources of an app do not change while it runs; an answer that is not one is logged and asked again by the next request.
//
// With them it gives the pages of the application ([Page]). New has refused one at the list of a resource it was given; one at a list it could not know, a
// plugin's, is dropped here, because the list was there for whoever may read it: it is no page of this app then, for anybody, and the log says so once.
func (u *UI) systemOf(api http.Handler) func(*http.Request) ([]menuEntry, []page) {
	var mu sync.Mutex
	var kept []menuEntry
	var pages []page
	return func(r *http.Request) ([]menuEntry, []page) {
		mu.Lock()
		defer mu.Unlock()
		if kept != nil {
			return kept, pages
		}
		var entry struct {
			Links struct {
				Item []struct{ Name, Href string }
			} `json:"_links"`
		}
		if !readAs(r, api, "/", "application/vnd.z0+json", &entry) {
			slog.WarnContext(r.Context(), "ui: the menu could not read the resources of the app, so it has no group of the system")
			return nil, u.added
		}
		found := []menuEntry{}
		pages = slices.DeleteFunc(slices.Clone(u.added), func(p page) bool {
			at := slices.IndexFunc(entry.Links.Item, func(item struct{ Name, Href string }) bool { return path.Base(item.Href) == p.first() })
			if at >= 0 {
				slog.ErrorContext(r.Context(), "ui: a page is at or under the list of a resource, so the page is left out: give it a path of its own", "page", p.path, "list", "/"+p.first(), "resource", entry.Links.Item[at].Name)
			}
			return at >= 0
		})
		for _, item := range entry.Links.Item {
			if slices.Contains(systemUnder, item.Name) || slices.Contains(u.hidden, item.Name) {
				continue
			}
			plural := path.Base(item.Href) // the href may carry the base path of the service, which the paths of the pages do not
			words, ours := ownTitles[item.Name]
			if !ours {
				if slices.Contains(u.own, item.Name) {
					continue
				}
				words = [2]string{readable(plural), spaced(item.Name)}
			}
			if at := systemPlace(item.Name); at < len(systemFirst) {
				words = [2]string{systemFirst[at].title, systemFirst[at].one}
			}
			found = append(found, menuEntry{resource: item.Name, system: true, link: linkConfig{Path: "/" + plural, Label: words[0], One: words[1], Icon: u.icons[item.Name], Resource: item.Name}})
		}
		slices.SortFunc(found, func(a, b menuEntry) int {
			return cmp.Or(cmp.Compare(systemPlace(a.resource), systemPlace(b.resource)), strings.Compare(a.link.Label, b.link.Label))
		})
		for _, name := range u.said.everybody {
			if !slices.Contains(u.hidden, name) && !slices.ContainsFunc(found, func(e menuEntry) bool { return e.resource == name }) {
				slog.ErrorContext(r.Context(), "ui: InEveryMenu names no resource of the group of the system", "resource", name)
			}
		}
		kept = found
		return kept, pages
	}
}

// shortForms are the words that are written in their own way, "api" as "API": one list, which the page reads too (words of web/src/logic/fields.ts).
//
//go:embed web/src/locales/short-forms.json
var shortFormsFile []byte

var shortForms = sync.OnceValue(func() (forms map[string]string) {
	if err := json.Unmarshal(shortFormsFile, &forms); err != nil {
		panic(err) // a fault of the build: the file is in the module
	}
	return forms
})

// spaced is a name as words in a sentence: "purchase_order" is "purchase order" and "api_key" is "API key".
func spaced(name string) string {
	words := strings.Split(name, "_")
	for i, w := range words {
		words[i] = cmp.Or(shortForms()[w], w)
	}
	return strings.Join(words, " ")
}

// readable makes a plural a person can read in a menu: "purchase_orders" is "Purchase orders".
func readable(plural string) string {
	s := spaced(plural)
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// oneOf is what one record of a resource is called in a sentence: its name as words, one of which is in capitals where the title of its list has it so ("IT
// tickets" are each an "IT ticket").
func oneOf(resource, title string) string {
	words := strings.Split(spaced(resource), " ")
	for i, w := range words {
		if capitals := strings.ToUpper(w); len(w) > 1 && slices.Contains(strings.Fields(title), capitals) {
			words[i] = capitals
		}
	}
	return strings.Join(words, " ")
}

// answersOf is what the rules answer to a question about p. Each is asked once for the request, with ask ([z0.Allowed]); one that fails for a reason other than a
// refusal (the database, a cancelled context) is logged, with the name of the resource only.
func answersOf(ctx context.Context, p z0.Principal, ask func(context.Context, z0.Request, z0.Principal) error) func(need) error {
	answers := map[need]error{}
	return func(n need) error {
		err, asked := answers[n]
		if !asked {
			err = ask(ctx, n.request(p), p)
			if err != nil && !errors.Is(err, z0.ErrForbidden) {
				slog.WarnContext(ctx, "ui: the menu could not ask what a person may do with a resource, so what needs it is left out", "resource", n.resource)
			}
			answers[n] = err
		}
		return err
	}
}

// mayOf says whether an answer is yes: one that could not be given is a no.
func mayOf(answer func(need) error) func(need) bool {
	return func(n need) bool { return answer(n) == nil }
}

// closedFor are the application's own resources that somebody who may write rules may not list, by name, with their lists: closed, those that have no rule in force,
// which are nobody's yet, and shut, those that have one. Both are said to that person, who can change it, and to nobody else. Which of them have a rule is read, as
// this person, from the rules, for no refusal of a question tells the two apart; where that cannot be read, nothing is said.
func (u *UI) closedFor(r *http.Request, api http.Handler, answer func(need) error) (closed, shut map[string]linkConfig) {
	refused := map[string]linkConfig{}
	for name, c := range u.config.Resources {
		if !c.System && errors.Is(answer(need{name, z0.OpList}), z0.ErrForbidden) {
			refused[name] = c.Link
		}
	}
	if len(refused) == 0 || answer(need{"decision", z0.OpCreate}) != nil || answer(need{"decision_version", z0.OpCreate}) != nil {
		return nil, nil
	}
	closed, shut = refused, map[string]linkConfig{}
	for next := "/decisions?limit=200"; next != ""; { // one for each resource of the application, core's too, and its tables of values
		var page struct {
			Items []struct {
				Resource string
				Active   string `json:"active_version_id"`
			}
			Next string
		}
		if !readAs(r, api, next, "application/json", &page) {
			slog.WarnContext(r.Context(), "ui: the menu could not read which resources have a rule in force, so it does not say which have none")
			return nil, nil
		}
		for _, rule := range page.Items {
			if link, is := closed[rule.Resource]; is && rule.Active != "" {
				delete(closed, rule.Resource)
				shut[rule.Resource] = link
			}
		}
		if next = ""; page.Next != "" {
			next = "/decisions?limit=200&cursor=" + url.QueryEscape(page.Next)
		}
	}
	return closed, shut
}

// shownTo are the entries a person is shown: those whose every question is answered with yes, and the lists that are closed (see [UI.closedFor]).
func shownTo(entries []menuEntry, may func(need) bool, closed map[string]linkConfig) []menuEntry {
	var shown []menuEntry
	for _, e := range entries {
		_, isClosed := closed[e.resource] // (a page of the application has no resource: what it needs is not there yet)
		if isClosed || !slices.ContainsFunc(e.asks(), func(n need) bool { return !may(n) }) {
			shown = append(shown, e)
		}
	}
	return shown
}

// forMenu parts the entries a person may be shown: those of their menu, and the lists of the system that are left out of it, which their pages still open and read
// names from. The group of the system is for whoever runs the application, and that is for its rules to say: it is whoever may read them. Anybody else has of it
// what the application names ([InEveryMenu]).
func (u *UI) forMenu(shown []menuEntry, may func(need) bool) (menu []menuEntry, others []linkConfig) {
	for _, e := range shown {
		// The account page lists assistant callbacks. That does not make
		// the administration of sign-in clients a personal menu entry.
		if (e.system || e.resource == "oauth_client") && e.resource != "approval_request" && !slices.Contains(u.said.everybody, e.resource) && !may(need{"decision", z0.OpList}) {
			others = append(others, e.link)
			continue
		}
		menu = append(menu, e)
	}
	if may(need{"decision", z0.OpList}) && may(need{"decision_version", z0.OpList}) { // read by the page to say that one waits (systemUnder: no place of its own)
		others = append(others, linkConfig{Path: "/decision_versions", Label: "Versions of the rules", One: "version of a rule"})
	}
	return menu, others
}

// menusOf is the menu of the entries a person is shown, in their order: the pages of the application, the groups it has made, its resources that are in none, and
// the group of the system. The pages and the resources in no group are one, where no group stands between them. What holds nothing is not there.
func menusOf(shown []menuEntry) []menuConfig {
	menus := []menuConfig{}
	for _, e := range shown {
		i := len(menus) - 1
		if i < 0 || menus[i].System != e.system || menus[i].Group != e.group {
			menus = append(menus, menuConfig{Group: e.group, Icon: e.icon, System: e.system, Links: []linkConfig{}})
			i++
		}
		menus[i].Links = append(menus[i].Links, e.link)
	}
	return menus
}

// resourcesFor is what the config says of the resources that a person may list. Of the others it says nothing, not even that they are there: the names of the
// columns and the groups are the application's words. (Of one that is closed it says the link, to whoever may open it: see [UI.closedFor].)
func (u *UI) resourcesFor(may func(need) bool) map[string]resourceConfig {
	theirs := map[string]resourceConfig{}
	for name, r := range u.config.Resources {
		if may(need{name, z0.OpList}) {
			theirs[name] = r
		}
	}
	return theirs
}
