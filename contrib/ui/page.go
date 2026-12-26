// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// page is an address under the prefix that the application adds: its title, and what a person must be allowed to do to have it.
type page struct {
	path, title string
	needs       []need
	icon        *string
}

// need is a question the rules answer with no record in hand.
type need struct {
	resource string
	op       z0.Op
}

// PageOption says more of a [Page]: [Need], [PageIcon].
type PageOption func(*page)

// Page adds a page of the application's own at path under the prefix ("/board" is /app/board), called title. Its screen is a React component of the
// application's own build, which [Bundle] gives: start({ pages: { '/board': Board } }) of the npm package @agentum-cloud/z0-ui. The page is what
// whoever has its [Need] comes to first, and stands before the lists in their menu; several stand in the order given. For anybody else it is not there: neither
// its path nor its title is in the page they are sent, and its address answers 403, which tells whoever guesses it that there is one.
//
// A page is a convenience and guards nothing: what it reads and does goes through the API, which judges each call as it does any other. The files of the
// bundle are public, and its script holds the paths and the words of every page, so no secret belongs in the source of one.
//
// [New] refuses a page with no title, one with no [Need], a path that is no clean path or is another page's, a path that is the list of a resource it was
// given, or of core, or under it (/orders/board is a record of /orders), and a page with no [Bundle], for the embedded one has the screen of none. The lists of
// a plugin New cannot know: a page at or under one (/users of contrib/identity) is left out for everybody when the app answers its first page, the list stays
// as it was, and an error in the log names both.
func Page(path, title string, opts ...PageOption) Option {
	p := page{path: path, title: title}
	for _, o := range opts {
		o(&p)
	}
	return func(u *UI) { u.added = append(u.added, p) }
}

// Need says who has a [Page]: whoever the rules allow to do op on resource, a name as [z0.ResourceName] gives it. A page is asked for with no record in
// hand, so op is one that is judged without one: [z0.OpList], or [z0.OpCreate], which is asked for a record that holds nothing yet but who
// makes it (a rule that reads what else is in the new record cannot say yes to that). With several, a person needs them all.
func Need(resource string, op z0.Op) PageOption {
	return func(p *page) { p.needs = append(p.needs, need{resource, op}) }
}

// PageIcon gives a [Page] its icon in the menu, by its name in Lucide as [Icon] takes one.
func PageIcon(name string) PageOption { return func(p *page) { p.icon = &name } }

// Bundle gives the pages the application's own build in the place of the one this module embeds: fsys is the folder that the Vite preset of
// @agentum-cloud/z0-ui wrote, with manifest.json at its top (fs.Sub of an embed.FS). The page itself, its policy and its nonce stay this module's: a
// build gives scripts, styles and other files, and no markup. [New] reads it and refuses one that has no manifest, names a file that is not there or not
// one entry, has a page of its own, a source map, which would tell the paths of the machine that built it, or no licences of the code it ships.
func Bundle(fsys fs.FS) Option { return func(u *UI) { u.files, u.built = fsys, true } }

// first is the first part of the path of p, which is the plural of a resource in the address of a list or a record.
func (p page) first() string {
	name, _, _ := strings.Cut(strings.TrimPrefix(p.path, "/"), "/")
	return name
}

// request is the question of n by p as a request of z0.Allowed. A record that p would make holds nothing yet but who makes it, which core writes itself.
func (n need) request(p z0.Principal) z0.Request {
	req := z0.Request{Resource: n.resource, Op: n.op}
	if n.op == z0.OpCreate {
		req.New = map[string]any{"created_by": p.Actor, "created_kind": p.Kind, "created_via": p.Via}
	}
	return req
}

// checkPages is what is wrong with the pages of the application; ops are the operations of the schemas New was given, and of core.
func (u *UI) checkPages(ops []z0.Operation) (errs []error) {
	seen := map[string]bool{}
	for _, p := range u.added {
		fault := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("ui.New: the page %q "+format, append([]any{p.path}, a...)...))
		}
		first := p.first()
		switch {
		case !cleanPrefix(p.path):
			fault("has no clean path: segments of letters, digits and -._~!$&'()*+,;=:@ (no escape), after a / and with none at the end")
		case first == "api" || p.path == themePath || p.path == iconPath:
			fault("is at a path of this module's own")
		case seen[p.path]:
			fault("is given twice")
		case slices.ContainsFunc(ops, func(o z0.Operation) bool { return o.Op == z0.OpList && o.Path == "/"+first }):
			fault("is at or under the list /%s of a resource: give it a path of its own", first)
		}
		seen[p.path] = true
		if strings.TrimSpace(p.title) == "" {
			fault("has no title")
		}
		if len(p.needs) == 0 {
			fault("has no Need: say who has it, as in ui.Need(\"order\", z0.OpList)")
		}
		if !u.built {
			fault("has no screen: the embedded bundle has those of z0 alone, so give your own with ui.Bundle")
		}
		for _, n := range p.needs {
			of := func(match func(z0.Operation) bool) bool {
				return slices.ContainsFunc(ops, func(o z0.Operation) bool { return o.Resource == n.resource && match(o) })
			}
			switch {
			case !of(func(z0.Operation) bool { return true }):
				fault("needs %q, which is no resource that New was given", n.resource)
			case !of(func(o z0.Operation) bool { return o.Op == n.op || o.Name == string(n.op) }):
				fault("needs %q of %q, which has no such operation", n.op, n.resource)
			case n.op != z0.OpList && n.op != z0.OpCreate:
				fault("needs %q of %q, which is asked about one record, and a page is opened with none: name %q or %q", n.op, n.resource, z0.OpList, z0.OpCreate)
			}
		}
	}
	return errs
}

// pageEntries are the places of the pages in the menu.
func pageEntries(pages []page) []menuEntry {
	var entries []menuEntry
	for _, p := range pages {
		e := menuEntry{needs: p.needs, link: linkConfig{Path: p.path, Label: p.title}}
		if p.icon != nil {
			e.link.Icon = *p.icon
		}
		entries = append(entries, e)
	}
	return entries
}

// pagesOf are the pages among the entries a person is shown.
func pagesOf(shown []menuEntry) []pageConfig {
	pages := []pageConfig{}
	for _, e := range shown {
		if e.needs != nil {
			pages = append(pages, pageConfig{Path: e.link.Path, Title: e.link.Label})
		}
	}
	return pages
}

// refused says path, under the prefix, is one of pages, those of the application, and not one of has, those of this person.
func refused(path string, pages []page, has []pageConfig) bool {
	return slices.ContainsFunc(pages, func(p page) bool { return p.path == path }) &&
		!slices.ContainsFunc(has, func(p pageConfig) bool { return p.Path == path })
}
