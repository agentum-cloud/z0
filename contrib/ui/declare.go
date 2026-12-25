// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	_ "embed" // the names of the icons
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0"
)

// declared is what the application says of its screens, as it says it: [UI.declare] checks each name of it when [New] runs, and gives it to the config.
type declared struct {
	resources []shownResource
	menus     []menuGroup
	icons     [][2]string // the label of a [Menu], and the name of its icon
}

// shownResource is one [Resource].
type shownResource struct {
	name    string
	columns []string
	groups  []FieldGroup
	hidden  bool
}

// menuGroup is one [Menu].
type menuGroup struct {
	label     string
	resources []string
}

// ResourceOption says one thing of how the pages show a resource: [Columns], [Groups], [Hidden].
type ResourceOption func(*shownResource)

// Resource says how the pages show one of the resources whose schemas [New] is given, by its name ("purchase_order"). What it does not say is as it is without
// it. It is given once for a resource. It shows nobody anything: a field the rules hide from a person is neither a column nor in a group for them, and a person
// who may not list the resource is not told what is said of it here.
func Resource(name string, opts ...ResourceOption) Option {
	r := shownResource{name: name}
	for _, o := range opts {
		o(&r)
	}
	return func(u *UI) { u.said.resources = append(u.said.resources, r) }
}

// Columns names the columns of the list of a resource, in this order: the first is the link to the record. A member is named as the documents of the API name it
// ("total"; an edge "customer" is "customer_id"), and "created_at" and "updated_at" are two more. The other members are offered in the menu of the columns,
// and what a person chooses there is before what is said here. A column that is an edge has the names of its records as far as the person may list them:
// begin with something else where those who read the list may not.
func Columns(members ...string) ResourceOption {
	return func(r *shownResource) { r.columns = append(r.columns, members...) }
}

// Groups names the sections of a record, which are those of its form too, in this order. A member that is in none stands in the last section, "Other"; a record
// has "Lists of this record" and "About this record" besides, so call none of yours so.
func Groups(groups ...FieldGroup) ResourceOption {
	return func(r *shownResource) { r.groups = append(r.groups, groups...) }
}

// FieldGroup is a section of a record and of its form: make it with [Group].
type FieldGroup struct {
	label   string
	members []string
}

// Group is a section of [Groups]: its heading, and its members in this order, named as [Columns] names them.
func Group(label string, members ...string) FieldGroup {
	return FieldGroup{label: label, members: members}
}

// Hidden leaves a resource out of the menu. It is not forbidden: its pages open, links lead to them, and whoever the rules let read it does.
func Hidden() ResourceOption { return func(r *shownResource) { r.hidden = true } }

// Menu is a group of the menu: its label, and its resources by name, in this order. It is given once for each group. The groups stand in the order they are
// given in, then the application's resources that are in none, then "System". A group is closed until the person opens it or the page is in it, and it is not
// there for a person who may list nothing of it. "System" is z0's own: call none of yours so.
func Menu(label string, resources ...string) Option {
	return func(u *UI) {
		u.said.menus = append(u.said.menus, menuGroup{label: label, resources: resources})
	}
}

// MenuIcon gives the group of the menu of this label an icon: agent, box, building, calendar, cart, chart, document, money, people, support, tool or truck. A
// group with none has none, and its first letters where the menu is folded.
func MenuIcon(label, icon string) Option {
	return func(u *UI) { u.said.icons = append(u.said.icons, [2]string{label, icon}) }
}

// iconsFile holds the names of the icons, which the page reads too: its test holds that it draws each (web/src/shell/shell.test.tsx).
//
//go:embed web/src/locales/icons.json
var iconsFile []byte

var iconNames = sync.OnceValue(func() (names []string) {
	if err := json.Unmarshal(iconsFile, &names); err != nil {
		panic(err) // a fault of the build: the file is in the module
	}
	return names
})

// stamped are the members that z0 stamps on every record. A list has the first two as columns (web/src/logic/columns.ts).
var stamped = []string{"created_at", "updated_at", "id", "version", "created_by", "updated_by", "created_kind", "created_via", "deleted_at", "deleted_by"}

// faults are what is wrong with what the application says, each with the place it is said at.
type faults []error

func (f *faults) add(where, format string, args ...any) {
	*f = append(*f, fmt.Errorf("ui.New: %s: %s", where, fmt.Sprintf(format, args...)))
}

// declare checks what the application says of its screens against the operations of its schemas, and gives each fault. given are the resources New was given.
// What is right goes into the config and into the entries of the menu.
func (u *UI) declare(ops []z0.Operation, given []string) (errs faults) {
	links := map[string]linkConfig{}
	fields := map[string][]z0.FormField{} // the _fields of the documents of each resource
	for _, op := range ops {
		if op.Op == z0.OpCreate {
			fields[op.Resource] = op.Fields
		}
	}
	entries := menuEntries(ops, given)
	for _, e := range entries {
		links[e.resource] = e.link
		if slices.Contains(u.own, e.resource) {
			u.config.Resources[e.resource] = resourceConfigOf(e.link)
		}
	}

	var seen []string
	for _, r := range u.said.resources {
		where := fmt.Sprintf("Resource(%q)", r.name)
		link, listed := links[r.name]
		switch {
		case !slices.Contains(given, r.name):
			errs.add(where, "New was given no such resource%s", nearest(r.name, given))
			continue
		case slices.Contains(seen, r.name):
			errs.add(where, "it is given twice")
			continue
		case !listed:
			errs.add(where, "it has no list, so no page shows it")
			continue
		}
		seen = append(seen, r.name)
		conf := resourceConfigOf(link)
		conf.Hidden, conf.System = r.hidden, !slices.Contains(u.own, r.name)
		conf.Columns = append(conf.Columns, r.columns...)
		for _, g := range r.groups {
			conf.Groups = append(conf.Groups, groupConfig{Label: g.label, Members: slices.Clone(g.members)})
		}
		u.config.Resources[r.name] = conf
		r.checkColumns(&errs, where, fields[r.name])
		r.checkGroups(&errs, where, fields[r.name])
		if r.hidden {
			u.hidden = append(u.hidden, r.name)
		}
	}

	groups := u.checkMenus(&errs, given, links)
	for _, m := range u.said.menus {
		for _, name := range m.resources {
			u.entries = append(u.entries, menuEntry{resource: name, group: m.label, icon: groups.icons[m.label], link: links[name]})
		}
	}
	for _, e := range entries {
		if _, in := groups.of[e.resource]; !in && slices.Contains(u.own, e.resource) && !slices.Contains(u.hidden, e.resource) {
			u.entries = append(u.entries, e)
		}
	}
	return errs
}

func (r shownResource) checkColumns(errs *faults, where string, fields []z0.FormField) {
	var shown []string
	for _, f := range fields {
		if !f.WriteOnly {
			shown = append(shown, f.Name)
		}
	}
	shown = append(shown, stamped[:2]...)
	for i, m := range r.columns {
		switch {
		case slices.ContainsFunc(fields, func(f z0.FormField) bool { return f.Name == m && f.WriteOnly }):
			errs.add(where, "Columns: %q is a secret, which no document shows", m)
		case slices.Contains(stamped[2:], m):
			errs.add(where, "Columns: %q is stamped by z0, and is no column", m)
		case !slices.Contains(shown, m):
			errs.add(where, "Columns: it has no member %q%s", m, nearest(m, shown))
		case slices.Contains(r.columns[:i], m):
			errs.add(where, "Columns: %q is named twice", m)
		}
	}
}

func (r shownResource) checkGroups(errs *faults, where string, fields []z0.FormField) {
	var all, labels, grouped []string
	for _, f := range fields {
		all = append(all, f.Name)
	}
	for _, g := range r.groups {
		in := fmt.Sprintf("Group(%q)", g.label)
		switch {
		case strings.TrimSpace(g.label) == "":
			errs.add(where, "a group of %q has no label", g.members)
		case slices.Contains(labels, g.label):
			errs.add(where, "two groups are called %q", g.label)
		case len(g.members) == 0:
			errs.add(where, "%s names no member", in)
		}
		labels = append(labels, g.label)
		for _, m := range g.members {
			switch {
			case slices.Contains(stamped, m):
				errs.add(where, "%s: %q is stamped by z0, and every record has it in a section of its own", in, m)
			case !slices.Contains(all, m):
				errs.add(where, "%s: it has no member %q%s", in, m, nearest(m, all))
			case slices.Contains(grouped, m):
				errs.add(where, "%s: %q is named twice", in, m)
			}
			grouped = append(grouped, m)
		}
	}
}

// menuGroups is what the groups of the menu come to: the one each resource stands in, and the icon of each.
type menuGroups struct{ of, icons map[string]string }

func (u *UI) checkMenus(errs *faults, given []string, links map[string]linkConfig) menuGroups {
	groups := menuGroups{of: map[string]string{}, icons: map[string]string{}}
	var labels []string
	for _, m := range u.said.menus {
		where := fmt.Sprintf("Menu(%q)", m.label)
		switch {
		case strings.TrimSpace(m.label) == "":
			errs.add(where, "a group of %q has no label", m.resources)
		case slices.Contains(labels, m.label):
			errs.add(where, "two groups are called so")
		case len(m.resources) == 0:
			errs.add(where, "it names no resource")
		}
		labels = append(labels, m.label)
		for _, name := range m.resources {
			_, listed := links[name]
			group, twice := groups.of[name]
			switch {
			case !slices.Contains(given, name):
				errs.add(where, "New was given no resource %q%s", name, nearest(name, given))
			case !slices.Contains(u.own, name):
				errs.add(where, "%q stands in the group of the system", name)
			case !listed:
				errs.add(where, "%q has no list to open", name)
			case twice:
				errs.add(where, "%q is named twice: it is in %q", name, group)
			case slices.Contains(u.hidden, name):
				errs.add(where, "%q is Hidden, so it is in no group", name)
			}
			groups.of[name] = m.label
		}
	}
	for _, i := range u.said.icons {
		where := fmt.Sprintf("MenuIcon(%q, %q)", i[0], i[1])
		if !slices.Contains(labels, i[0]) {
			errs.add(where, "no group of the menu is called so%s", nearest(i[0], labels))
		}
		if _, twice := groups.icons[i[0]]; twice {
			errs.add(where, "the group has an icon already")
		}
		if !slices.Contains(iconNames(), i[1]) {
			errs.add(where, "there is no such icon%s", nearest(i[1], iconNames()))
		}
		groups.icons[i[0]] = i[1]
	}
	return groups
}

// nearest is what an error says after a name that is none of names: the one that differs from it in the fewest letters.
func nearest(name string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("; the nearest name is %q", slices.MinFunc(names, func(a, b string) int { return distance(name, a) - distance(name, b) }))
}

// distance is how many letters are to be put in, taken out or changed to make b of a (Levenshtein).
func distance(a, b string) int {
	to := []rune(b)
	row := make([]int, len(to)+1)
	for i := range row {
		row[i] = i
	}
	for i, r := range []rune(a) {
		before := row[0]
		row[0] = i + 1
		for j, s := range to {
			change := before
			if r != s {
				change++
			}
			before = row[j+1]
			row[j+1] = min(change, before+1, row[j]+1)
		}
	}
	return row[len(to)]
}
