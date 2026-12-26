// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	_ "embed" // the drawings
	"fmt"
	"maps"
	"slices"
	"strings"
)

// lucideFile holds the drawing of every icon of Lucide (web/scripts/icons.mjs writes it, lucide/LICENSE is its licence): a line for each, with its names, a tab,
// and the `d` of one path. A drawing is that text and nothing else, so none can bring an element, a script or an address into a page.
//
//go:embed lucide/icons.txt.gz
var lucideFile []byte

// plainNames are the names of [MenuIcon] that Lucide has not, and what it calls them.
var plainNames = map[string]string{
	"agent": "bot", "cart": "shopping-cart", "chart": "chart-column", "document": "file-text", "money": "banknote", "people": "users", "support": "headset", "tool": "wrench",
}

// drawings finds the drawings of these names, and gives every name there is beside them. It reads the set through and keeps nothing of it: the program holds the
// drawings it uses, and an application that names no icon reads nothing.
func drawings(wanted []string) (found map[string]string, names []string) {
	found = map[string]string{}
	if len(wanted) == 0 {
		return found, nil
	}
	asked := map[string][]string{} // the wanted names of each of Lucide's
	for _, name := range wanted {
		theirs := cmp.Or(plainNames[name], name)
		asked[theirs] = append(asked[theirs], name)
	}
	file, err := gzip.NewReader(bytes.NewReader(lucideFile))
	if err != nil {
		panic(err) // a fault of the build: the file is in the module
	}
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		of, d, _ := strings.Cut(lines.Text(), "\t")
		for theirs := range strings.FieldsSeq(of) {
			names = append(names, theirs)
			for _, name := range asked[theirs] {
				found[name] = d
			}
		}
	}
	if err := lines.Err(); err != nil {
		panic(err) // as above
	}
	return found, append(names, slices.Sorted(maps.Keys(plainNames))...)
}

// picture is an icon the application names, and where it names it, as an error says it.
type picture struct{ where, name string }

// pictures are all the icons the application names.
func (u *UI) pictures() (all []picture) {
	for _, r := range u.said.resources {
		if r.icon != nil {
			all = append(all, picture{fmt.Sprintf("Resource(%q): Icon(%q)", r.name, *r.icon), *r.icon})
		}
	}
	for _, i := range u.said.icons {
		all = append(all, picture{fmt.Sprintf("MenuIcon(%q, %q)", i[0], i[1]), i[1]})
	}
	for _, p := range u.added {
		if p.icon != nil {
			all = append(all, picture{fmt.Sprintf("Page(%q): PageIcon(%q)", p.path, *p.icon), *p.icon})
		}
	}
	return all
}

// draw finds the drawing of each icon the application names, and says which there is none of.
func (u *UI) draw() (errs faults) {
	all := u.pictures()
	wanted := make([]string, 0, len(all))
	for _, p := range all {
		wanted = append(wanted, p.name)
	}
	found, names := drawings(wanted)
	for _, p := range all {
		if _, ok := found[p.name]; !ok {
			errs.add(p.where, "there is no such icon%s", nearest(p.name, names))
		}
	}
	u.drawn = found
	return errs
}

// iconsOf are the drawings of what is in these menus, and of nothing else: a person is not told the icon of what they may not list.
func (u *UI) iconsOf(menus []menuConfig) map[string]string {
	icons := map[string]string{}
	use := func(name string) {
		if name != "" {
			icons[name] = u.drawn[name]
		}
	}
	for _, m := range menus {
		use(m.Icon)
		for _, l := range m.Links {
			use(l.Icon)
			use(l.SubmenuIcon)
		}
	}
	return icons
}
