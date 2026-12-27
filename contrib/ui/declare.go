// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// declared is what the application says of its screens, as it says it: [UI.declare] checks each name of it when [New] runs, and gives it to the config.
type declared struct {
	resources []shownResource
	menus     []menuGroup
	submenus  []menuGroup
	icons     [][2]string // the label of a [Menu] or a [Submenu], and the name of its icon
	everybody []string    // the resources of [InEveryMenu]
}

// shownResource is one [Resource].
type shownResource struct {
	name    string
	columns []string
	groups  []FieldGroup
	hidden  bool
	called  *[2]string // the title of its list, and what one record of it is called
	icon    *string
	tones   []fieldTones
	create  []createConfig
	begins  map[string]string
}

// fieldTones is one [Tones].
type fieldTones struct {
	field string
	of    map[string]string
}

// menuGroup is one [Menu], whose names are of resources and of submenus, or one [Submenu], whose names are of resources.
type menuGroup struct {
	label string
	names []string
}

// ResourceOption says one thing of how the pages show a resource: [Columns], [Groups], [Begins], [Called], [CreateWords], [Hidden], [Icon], [Tones].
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

// FieldGroup is a section of a record and of its form: make it with [Group] or [Folded].
type FieldGroup struct {
	label   string
	members []string
	folded  bool
}

// Group is a section of [Groups]: its heading, and its members in this order, named as [Columns] names them.
func Group(label string, members ...string) FieldGroup {
	return FieldGroup{label: label, members: members}
}

// Folded is a [Group] that a form shows closed, for what most people leave as it is: a line with its heading, which opens it. It is open when something in it was
// typed before, when somebody else has changed it, and as soon as something in it is wrong. The page of a record shows it as any other.
func Folded(label string, members ...string) FieldGroup {
	return FieldGroup{label: label, members: members, folded: true}
}

// Begins is what the form of a new record holds in a field at first, as a person would type it, or a value of an Enum: a proposal that the person sees, may
// change, and sends. A record that is made by the API alone has the Default of its schema, if there is one, and nothing of this.
func Begins(field, value string) ResourceOption {
	return func(r *shownResource) {
		if r.begins == nil {
			r.begins = map[string]string{}
		}
		r.begins[field] = value
	}
}

// Called gives a resource the words people have for it, in place of those of its name: the title of its list, in the menu too ("Who may join"), and one record
// of it in a sentence, with no capital ("app": the button is "New app").
func Called(list, one string) ResourceOption {
	return func(r *shownResource) { r.called = &[2]string{list, one} }
}

// Hidden leaves a resource out of the menu. It is not forbidden: its pages open, links lead to them, and whoever the rules let read it does.
func Hidden() ResourceOption { return func(r *shownResource) { r.hidden = true } }

// Icon gives a resource its icon in the menu, by its name in Lucide (https://lucide.dev/icons): "receipt-text". One with none has a dot, and the first
// letters of its name where the menu is folded: an icon is never guessed.
func Icon(name string) ResourceOption { return func(r *shownResource) { r.icon = &name } }

// Tones gives the words of an Enum of the resource a colour of the theme, in its list and on its record: neutral, info, success, warning or danger, by the
// value as the schema has it. A value that is not named is neutral. The word is always there, so a colour never says anything alone.
func Tones(field string, tones map[string]string) ResourceOption {
	return func(r *shownResource) { r.tones = append(r.tones, fieldTones{field, maps.Clone(tones)}) }
}

// CreateWords says what the making of a record of the resource is called, where "Create" is not the word for it: the button that sends the form, and what is said
// once it was done, with {name} where the record is named: CreateWords("Send the invitation", "{name} is invited. The mail is on its way."). Say no more there
// than is so when the record is there: what a handler does afterwards may still fail.
func CreateWords(button, done string) ResourceOption {
	return func(r *shownResource) { r.create = append(r.create, createConfig{button, done}) }
}

// InEveryMenu names resources of the group "System" that whoever the rules let list them finds in the menu. Without it that group is for those who may read the
// rules of the application (the owners, in core's first tables): what else a person may list of it, their own sessions and passkeys, is on the page of their
// account ([WithAccount]). It is no permission and takes none away: their pages open as before. A name is one of the API of the application ("passkey"); one that
// is none is said in the log. The requests for an approval are not of the group: they stand at the top for whoever may list them.
func InEveryMenu(names ...string) Option {
	return func(u *UI) { u.said.everybody = append(u.said.everybody, names...) }
}

// toneNames are the tones there are, which the page has a colour for each (web/src/components/value.tsx).
var toneNames = []string{"neutral", "info", "success", "warning", "danger"}

// Menu is a group of the menu: its label, and what stands in it, in this order, each a resource by its name or a [Submenu] by its label. It is given once for
// each group. It is a section: a heading that folds, open until the person closes it. With a [MenuIcon] it is an entry that opens instead, closed until the person
// opens it, and holds resources alone. The groups stand in the order they are given in, then the application's resources that are in none, then "System". What
// the page is in is open, and a group is not there for a person who may list nothing of it. "System" is z0's own: call none of yours so.
func Menu(label string, names ...string) Option {
	return func(u *UI) { u.said.menus = append(u.said.menus, menuGroup{label, names}) }
}

// Submenu is an entry of a [Menu] that opens: its label, by which the Menu names it, and its resources by name, in this order. It is closed until the person
// opens it or the page is in it, and is not there for a person who may list nothing of it. There is none in another.
func Submenu(label string, resources ...string) Option {
	return func(u *UI) { u.said.submenus = append(u.said.submenus, menuGroup{label, resources}) }
}

// MenuIcon gives the [Submenu] or the [Menu] of this label an icon, by its name in Lucide as [Icon] takes one, or one of agent, cart, chart, document, money,
// people, support and tool. A Menu that has one is an entry that opens, and no section.
func MenuIcon(label, icon string) Option {
	return func(u *UI) { u.said.icons = append(u.said.icons, [2]string{label, icon}) }
}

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
		if r.called != nil {
			if link.Label, link.One = r.called[0], r.called[1]; strings.TrimSpace(link.Label) == "" || strings.TrimSpace(link.One) == "" {
				errs.add(where, "Called: the title of the list and the word for one record are both needed")
			}
			links[r.name] = link
		}
		conf := resourceConfigOf(link)
		conf.Hidden, conf.System = r.hidden, !slices.Contains(u.own, r.name)
		conf.Columns = append(conf.Columns, r.columns...)
		for _, g := range r.groups {
			conf.Groups = append(conf.Groups, groupConfig{Label: g.label, Members: slices.Clone(g.members), Folded: g.folded})
		}
		r.checkColumns(&errs, where, fields[r.name])
		r.checkGroups(&errs, where, fields[r.name])
		conf.Tones = r.checkTones(&errs, where, fields[r.name])
		conf.Create = r.checkCreate(&errs, where)
		r.checkBegins(&errs, where, fields[r.name])
		conf.Begins = r.begins
		u.config.Resources[r.name] = conf
		if r.icon != nil {
			u.icons[r.name] = *r.icon
		}
		if r.hidden {
			u.hidden = append(u.hidden, r.name)
		}
	}

	groups := u.checkMenus(&errs, given, links)
	for _, m := range u.said.menus {
		add := func(name, submenu string) {
			link := links[name]
			link.Icon, link.Submenu, link.SubmenuIcon = u.icons[name], submenu, groups.icons[submenu]
			u.entries = append(u.entries, menuEntry{resource: name, group: m.label, icon: groups.icons[m.label], link: link})
		}
		for _, name := range m.names {
			if sub, is := groups.submenus[name]; is {
				for _, resource := range sub {
					add(resource, name)
				}
				continue
			}
			add(name, "")
		}
	}
	for _, e := range entries {
		if _, in := groups.of[e.resource]; !in && slices.Contains(u.own, e.resource) && !slices.Contains(u.hidden, e.resource) {
			e.link = links[e.resource]
			e.link.Icon = u.icons[e.resource]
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

// checkCreate gives the words for the making of a record; nil when the application says none.
func (r shownResource) checkCreate(errs *faults, where string) *createConfig {
	if len(r.create) == 0 {
		return nil
	}
	if len(r.create) > 1 {
		errs.add(where, "CreateWords is given twice")
	}
	if c := r.create[0]; strings.TrimSpace(c.Button) == "" || strings.TrimSpace(c.Done) == "" {
		errs.add(where, "CreateWords: the button and what is said afterwards both have words")
	}
	return &r.create[0]
}

func (r shownResource) checkBegins(errs *faults, where string, fields []z0.FormField) {
	for _, name := range slices.Sorted(maps.Keys(r.begins)) {
		i := slices.IndexFunc(fields, func(f z0.FormField) bool { return f.Name == name && !f.WriteOnly })
		if i < 0 {
			var names []string
			for _, f := range fields {
				if !f.WriteOnly {
					names = append(names, f.Name)
				}
			}
			errs.add(where, "Begins: it has no member %q that a form shows%s", name, nearest(name, names))
			continue
		}
		if values, is := fields[i].Options.([]any); is && !slices.Contains(values, any(r.begins[name])) {
			errs.add(where, "Begins(%q): it has no value %q", name, r.begins[name])
		}
	}
}

// checkTones gives the tones of the resource as the config has them; nil when it names none.
func (r shownResource) checkTones(errs *faults, where string, fields []z0.FormField) map[string]map[string]string {
	var tones map[string]map[string]string
	words := map[string][]string{} // the values of each Enum
	for _, f := range fields {
		if values, is := f.Options.([]any); is {
			for _, v := range values {
				words[f.Name] = append(words[f.Name], fmt.Sprint(v))
			}
		}
	}
	for _, t := range r.tones {
		in := fmt.Sprintf("Tones(%q)", t.field)
		values, is := words[t.field]
		if !is {
			errs.add(where, "%s: it has no Enum of this name%s", in, nearest(t.field, slices.Sorted(maps.Keys(words))))
			continue
		}
		if _, twice := tones[t.field]; twice {
			errs.add(where, "%s is given twice", in)
		}
		for _, value := range slices.Sorted(maps.Keys(t.of)) {
			if !slices.Contains(values, value) {
				errs.add(where, "%s: it has no value %q%s", in, value, nearest(value, values))
			}
			if tone := t.of[value]; !slices.Contains(toneNames, tone) {
				errs.add(where, "%s: %q is no tone%s", in, tone, nearest(tone, toneNames))
			}
		}
		if tones == nil {
			tones = map[string]map[string]string{}
		}
		tones[t.field] = t.of
	}
	return tones
}

// menuGroups is what the groups of the menu come to: the Menu or the Submenu each resource stands in, the icon of each, and the resources of each Submenu.
type menuGroups struct {
	of, icons map[string]string
	submenus  map[string][]string
}

func (u *UI) checkMenus(errs *faults, given []string, links map[string]linkConfig) menuGroups {
	groups := menuGroups{of: map[string]string{}, icons: map[string]string{}, submenus: map[string][]string{}}
	var menus, submenus []string
	for _, m := range u.said.submenus {
		groups.submenus[m.label] = m.names
		submenus = append(submenus, m.label)
	}
	for _, i := range u.said.icons {
		groups.icons[i[0]] = i[1]
	}
	place := func(where, label, name string, inMenu bool) { // name is said to be a resource that stands in label
		_, listed := links[name]
		group, twice := groups.of[name]
		switch {
		case !slices.Contains(given, name) && inMenu:
			errs.add(where, "%q is no resource New was given, and no Submenu%s", name, nearest(name, slices.Concat(given, submenus)))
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
		groups.of[name] = label
	}
	within := map[string]string{} // the Menu of each Submenu
	for _, m := range u.said.menus {
		where := fmt.Sprintf("Menu(%q)", m.label)
		switch {
		case strings.TrimSpace(m.label) == "":
			errs.add(where, "a group of %q has no label", m.names)
		case slices.Contains(menus, m.label):
			errs.add(where, "two groups are called so")
		case len(m.names) == 0:
			errs.add(where, "it names no resource")
		}
		menus = append(menus, m.label)
		for _, name := range m.names {
			if !slices.Contains(submenus, name) {
				place(where, m.label, name, true)
				continue
			}
			if menu, twice := within[name]; twice {
				errs.add(where, "%q is named twice: it is in %q", name, menu)
			}
			if _, opens := groups.icons[m.label]; opens {
				errs.add(where, "it has a MenuIcon, so it is an entry that opens, and the Submenu %q cannot stand in it: a Menu with none is a section, which holds both", name)
			}
			within[name] = m.label
		}
	}
	for i, m := range u.said.submenus {
		where := fmt.Sprintf("Submenu(%q)", m.label)
		_, named := within[m.label]
		switch {
		case strings.TrimSpace(m.label) == "":
			errs.add(where, "a submenu of %q has no label", m.names)
		case slices.Contains(submenus[:i], m.label):
			errs.add(where, "two submenus are called so")
		case slices.Contains(menus, m.label):
			errs.add(where, "a Menu is called so too")
		case slices.Contains(given, m.label):
			errs.add(where, "a resource is called so, and a Menu could not tell them apart")
		case len(m.names) == 0:
			errs.add(where, "it names no resource")
		case !named && !slices.ContainsFunc(u.said.submenus, func(o menuGroup) bool { return slices.Contains(o.names, m.label) }):
			errs.add(where, "no Menu names it, so it would stand nowhere")
		}
		for _, name := range m.names {
			if slices.Contains(submenus, name) {
				errs.add(where, "%q is a Submenu, and there is none in another: name it in a Menu", name)
				continue
			}
			place(where, m.label, name, false)
		}
	}
	labels := slices.Concat(menus, submenus)
	for i, icon := range u.said.icons {
		where := fmt.Sprintf("MenuIcon(%q, %q)", icon[0], icon[1])
		if !slices.Contains(labels, icon[0]) {
			errs.add(where, "no group of the menu is called so%s", nearest(icon[0], labels))
		}
		if slices.ContainsFunc(u.said.icons[:i], func(before [2]string) bool { return before[0] == icon[0] }) {
			errs.add(where, "the group has an icon already")
		}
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
