// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// shopRow has a field of each kind that the checks tell apart: a plain one, a secret, one the database makes, and an edge.
type shopRow struct{ z0.Schema }

func (shopRow) Fields() []z0.Field {
	return []z0.Field{z0.String("name").MaxLen(10), z0.String("pin").MaxLen(10).Secret(), z0.Int("total").Generated()}
}
func (shopRow) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", ownRow{})} }

// ItRow has a word that people write in capitals, which its Comment says.
type ItRow struct{ z0.Schema }

func (ItRow) Fields() []z0.Field { return ownRow{}.Fields() }
func (ItRow) Comment() string    { return "IT rows" }

var declaring = []z0.Interface{shopRow{}, ownRow{}, moduleRow{}}

func declaration(opts ...Option) (*UI, error) {
	return New(declaring, append([]Option{WithSession(session()), WithSystem(moduleRow{})}, opts...)...)
}

// Every name an application says of its screens is one there is, or New says which is not and which is nearest: all of them in one error.
func TestEveryNameIsCheckedWhenTheInterfaceIsMade(t *testing.T) {
	t.Parallel()
	_, err := declaration(
		WithName(""), // a fault of another kind is said beside them
		Resource("shop_rows", Hidden()),
		Resource("own_row"), Resource("own_row"),
		Resource("shop_row",
			Columns("nam", "created_by", "pin", "customer", "name", "name"),
			Groups(Group("Who", "name", "custmer_id"), Group(" ", "total"), Group("Who", "name"), Group("None"), Group("When", "created_at"))),
		Resource("module_row", Hidden()),
		Menu("Sell", "shoprow", "own_row", "module_row"), Menu("Sell", "own_row"), Menu("", "shop_row"), Menu("Nothing"),
		MenuIcon("Sel", "cart"), MenuIcon("Sell", "card"), MenuIcon("Sell", "box"),
		Page("/desk", "Desk", Need("own_row", z0.OpList), PageIcon("banknot")),
	)
	if err == nil {
		t.Fatal("New took names that are none")
	}
	wants := []string{
		`the name of the application is empty`,
		`Resource("shop_rows"): New was given no such resource; the nearest name is "shop_row"`,
		`Resource("own_row"): it is given twice`,
		`Resource("shop_row"): Columns: it has no member "nam"; the nearest name is "name"`,
		`Resource("shop_row"): Columns: "created_by" is stamped by z0, and is no column`,
		`Resource("shop_row"): Columns: "pin" is a secret, which no document shows`,
		`Resource("shop_row"): Columns: it has no member "customer"; the nearest name is "customer_id"`,
		`Resource("shop_row"): Columns: "name" is named twice`,
		`Resource("shop_row"): Group("Who"): it has no member "custmer_id"; the nearest name is "customer_id"`,
		`Resource("shop_row"): a group of ["total"] has no label`,
		`Resource("shop_row"): two groups are called "Who"`,
		`Resource("shop_row"): Group("Who"): "name" is named twice`,
		`Resource("shop_row"): Group("None") names no member`,
		`Resource("shop_row"): Group("When"): "created_at" is stamped by z0, and every record has it in a section of its own`,
		`Menu("Sell"): "shoprow" is no resource New was given, and no Submenu; the nearest name is "shop_row"`,
		`Menu("Sell"): "module_row" stands in the group of the system`,
		`Menu("Sell"): two groups are called so`,
		`Menu("Sell"): "own_row" is named twice: it is in "Sell"`,
		`Menu(""): a group of ["shop_row"] has no label`,
		`Menu("Nothing"): it names no resource`,
		`MenuIcon("Sel", "cart"): no group of the menu is called so; the nearest name is "Sell"`,
		`MenuIcon("Sell", "box"): the group has an icon already`,
		`MenuIcon("Sell", "card"): there is no such icon; the nearest name is "car"`,
		`Page("/desk"): PageIcon("banknot"): there is no such icon; the nearest name is "banknote"`,
	}
	wants = append(wants, `the page "/desk" has no screen: the embedded bundle has those of z0 alone, so give your own with ui.Bundle`)
	for _, want := range wants {
		if !strings.Contains(err.Error(), "ui.New: "+want+"\n") && !strings.HasSuffix(err.Error(), "ui.New: "+want) {
			t.Errorf("the error does not say %q", want)
		}
	}
	if said := strings.Split(err.Error(), "\n"); len(said) != len(wants) || t.Failed() {
		t.Errorf("the error has %d lines, want %d:\n%s", len(said), len(wants), err)
	}
	if _, err := declaration(Resource("own_row", Hidden()), Menu("Sell", "own_row")); err == nil || !strings.Contains(err.Error(), `Menu("Sell"): "own_row" is Hidden`) {
		t.Errorf("a resource that is hidden and in a group: %v, want it refused", err)
	}
}

// A Submenu stands in a section and in nothing else, and an icon and a tone are ones there are. Each fault is said at its place.
func TestASubmenuAnIconAndAToneAreChecked(t *testing.T) {
	t.Parallel()
	said := func(opts ...Option) string {
		_, err := New([]z0.Interface{shopRow{}, ownRow{}, ItRow{}, statusRow{}}, append([]Option{WithSession(session())}, opts...)...)
		if err == nil {
			return ""
		}
		return strings.ReplaceAll(err.Error(), "ui.New: ", "")
	}
	for want, opts := range map[string][]Option{
		"": {Menu("Sell", "shop_row", "Papers"), Submenu("Papers", "own_row", "it_row"), MenuIcon("Papers", "receipt-text"), Menu("Work", "status_row"), MenuIcon("Work", "cart"),
			Resource("shop_row", Icon("tool"), Begins("name", "Ann"), CreateWords("Open a shop", "{name} is open.")), Resource("status_row", Begins("size", "s"), Groups(Folded("More", "size")), Tones("status", map[string]string{"open": "info", "done": "success"}), Tones("size", nil))},
		`Submenu("Papers"): "Old" is a Submenu, and there is none in another: name it in a Menu`:           {Menu("Sell", "Papers"), Submenu("Papers", "own_row", "Old"), Submenu("Old", "it_row")},
		`Submenu("Papers"): no Menu names it, so it would stand nowhere`:                                   {Submenu("Papers", "own_row")},
		`Menu("Sell"): "Paper" is no resource New was given, and no Submenu; the nearest name is "Papers"`: {Menu("Sell", "shop_row", "Paper"), Menu("Buy", "Papers"), Submenu("Papers", "own_row")},
		`Submenu("Papers"): it names no resource`:                                                          {Menu("Sell", "Papers"), Submenu("Papers")},
		`Submenu("Papers"): New was given no resource "own_rows"; the nearest name is "own_row"`:           {Menu("Sell", "Papers"), Submenu("Papers", "own_rows")},
		`Submenu("Papers"): "own_row" is named twice: it is in "Sell"`:                                     {Menu("Sell", "own_row", "Papers"), Submenu("Papers", "own_row")},
		`Submenu("Papers"): two submenus are called so`:                                                    {Menu("Sell", "Papers"), Submenu("Papers", "own_row"), Submenu("Papers", "it_row")},
		`Submenu("Sell"): a Menu is called so too`:                                                         {Menu("Sell", "own_row", "Sell"), Submenu("Sell", "it_row")},
		`Submenu("shop_row"): a resource is called so, and a Menu could not tell them apart`:               {Menu("Sell", "shop_row"), Submenu("shop_row", "own_row")},
		`Submenu(" "): a submenu of ["own_row"] has no label`:                                              {Menu("Sell", " "), Submenu(" ", "own_row")},
		`Menu("Buy"): "Papers" is named twice: it is in "Sell"`:                                            {Menu("Sell", "Papers"), Menu("Buy", "Papers"), Submenu("Papers", "own_row")},
		`Menu("Sell"): it has a MenuIcon, so it is an entry that opens, and the Submenu "Papers" cannot stand in it: a Menu with none is a section, which holds both`: {Menu("Sell", "Papers"), MenuIcon("Sell", "cart"), Submenu("Papers", "own_row")},
		`Resource("own_row"): Icon("reciept-text"): there is no such icon; the nearest name is "receipt-text"`:                                                        {Resource("own_row", Icon("reciept-text"))},
		`Resource("status_row"): Tones("state"): it has no Enum of this name; the nearest name is "status"`:                                                           {Resource("status_row", Tones("state", nil))},
		`Resource("shop_row"): Tones("name"): it has no Enum of this name`:                                                                                            {Resource("shop_row", Tones("name", nil))},
		`Resource("status_row"): Tones("status"): it has no value "opened"; the nearest name is "open"`:                                                               {Resource("status_row", Tones("status", map[string]string{"opened": "info"}))},
		`Resource("status_row"): Tones("status"): "sucess" is no tone; the nearest name is "success"`:                                                                 {Resource("status_row", Tones("status", map[string]string{"open": "sucess"}))},
		`Resource("own_row"): CreateWords is given twice`:                                                                                                             {Resource("own_row", CreateWords("Write", "Written."), CreateWords("Write", "Written."))},
		`Resource("own_row"): CreateWords: the button and what is said afterwards both have words`:                                                                    {Resource("own_row", CreateWords("Write", " "))},
		`Resource("status_row"): Begins: it has no member "state" that a form shows; the nearest name is "status"`:                                                    {Resource("status_row", Begins("state", "open"))},
		`Resource("shop_row"): Begins: it has no member "pin" that a form shows; the nearest name is "name"`:                                                          {Resource("shop_row", Begins("pin", "1234"))},
		`Resource("status_row"): Begins("size"): it has no value "l"`:                                                                                                 {Resource("status_row", Begins("size", "l"))},
		`Resource("status_row"): Tones("status") is given twice`:                                                                                                      {Resource("status_row", Tones("status", nil), Tones("status", nil))},
	} {
		if got := said(opts...); got != want {
			t.Errorf("New says\n%q\nwant\n%q", got, want)
		}
	}
}

// statusRow has two fields whose values are words of a closed list.
type statusRow struct{ z0.Schema }

func (statusRow) Fields() []z0.Field {
	return []z0.Field{z0.String("name").MaxLen(10), z0.Enum("status").Values("open", "done").Default("open"), z0.Enum("size").Values("s", "m")}
}

// Every drawing of Lucide is a text of path commands and numbers, whatever a release of it brings: no element, script or address reaches a page with one. The
// names of v0.7.0 are all there.
func TestADrawingIsAPathAndNothingElse(t *testing.T) {
	t.Parallel()
	_, all := drawings([]string{"bot"})
	found, _ := drawings(all)
	if len(all) < 2000 || len(found) != len(all) {
		t.Fatalf("%d names have %d drawings", len(all), len(found))
	}
	path := regexp.MustCompile(`^M[MmLlHhVvCcSsQqTtAaZz0-9 .,-]+$`)
	for name, d := range found {
		if !path.MatchString(d) || !regexp.MustCompile(`^[a-z0-9-]+$`).MatchString(name) {
			t.Errorf("the icon %q is drawn by %q", name, d)
		}
	}
	for _, name := range []string{"agent", "box", "building", "calendar", "cart", "chart", "document", "money", "people", "support", "tool", "truck"} {
		if found[name] == "" {
			t.Errorf("the icon %q is gone", name)
		}
	}
	if found["cart"] != found["shopping-cart"] {
		t.Error("the cart is not Lucide's shopping-cart")
	}
	if found, names := drawings(nil); len(found)+len(names) != 0 {
		t.Error("an application that names no icon reads the set")
	}
}

func TestWhatTheApplicationSaysOfAResourceIsInTheConfig(t *testing.T) {
	t.Parallel()
	who := []string{"customer_id", "name"}
	u, err := declaration(
		Resource("shop_row", Columns("customer_id", "updated_at", "name"), Groups(Group("Who", who...), Group("Secret", "pin")), Hidden()),
		Resource("module_row", Columns("name")),
		Resource("own_row", Icon("bot")),
		Menu("Sell", "Papers"), Submenu("Papers", "own_row"), MenuIcon("Papers", "cart"),
	)
	if err != nil {
		t.Fatal(err)
	}
	who[1] = "nobody checked this"
	own := linkConfig{Path: "/own_rows", Label: "Own rows", One: "own row"}
	shop := resourceConfigOf(linkConfig{Path: "/shop_rows", Label: "Shop rows", One: "shop row"})
	shop.Columns, shop.Hidden = []string{"customer_id", "updated_at", "name"}, true
	shop.Groups = []groupConfig{{Label: "Who", Members: []string{"customer_id", "name"}}, {Label: "Secret", Members: []string{"pin"}}} // (a form asks for a secret)
	module := resourceConfigOf(linkConfig{Path: "/module_rows", Label: "Module rows", One: "module row"})
	module.Columns, module.System = []string{"name"}, true
	if want := map[string]resourceConfig{"shop_row": shop, "own_row": resourceConfigOf(own), "module_row": module}; !reflect.DeepEqual(u.config.Resources, want) {
		t.Errorf("the resources are %+v; want %+v", u.config.Resources, want)
	}
	if want := []menuEntry{{resource: "own_row", group: "Sell", link: linkConfig{Path: own.Path, Label: own.Label, One: own.One, Icon: "bot", Submenu: "Papers", SubmenuIcon: "cart"}}}; !reflect.DeepEqual(u.entries, want) {
		t.Errorf("the entries of the menu are %+v; want %+v", u.entries, want)
	}
}

// The word a title has in capitals is in capitals for one record too: nobody makes a "New it ticket".
func TestOneRecordIsCalledAsTheTitleOfItsListWritesItsWords(t *testing.T) {
	t.Parallel()
	u, err := New([]z0.Interface{ItRow{}}, WithSession(session()))
	if err != nil {
		t.Fatal(err)
	}
	if want := (linkConfig{Path: "/it_rows", Label: "IT rows", One: "IT row"}); u.entries[0].link != want {
		t.Errorf("the entry is %+v; want %+v", u.entries[0].link, want)
	}
	if got := oneOf("a_b_order", "A list of B orders"); got != "a b order" {
		t.Errorf("a word of one letter is not one in capitals: %q", got)
	}
}

// The pages of the application come first. They are one with its resources that are in no group only where no group that this person has stands between them.
func TestThePagesStandBeforeTheGroupsOfTheMenu(t *testing.T) {
	t.Parallel()
	entry := func(resource, group string) menuEntry {
		return menuEntry{resource: resource, group: group, link: linkConfig{Path: "/" + resource}}
	}
	entries := []menuEntry{{needs: []need{{"stock", z0.OpList}}, link: linkConfig{Path: "/board"}}, entry("order", "Sell"), entry("quote", "Sell"), entry("note", ""), {resource: "user", system: true, link: linkConfig{Path: "/user"}}}
	menus := func(refused string) (lines []string) {
		for _, m := range menusOf(shownTo(entries, func(n need) bool { return n.resource != refused }, nil)) {
			line := m.Group + ":"
			for _, l := range m.Links {
				line += " " + l.Path
			}
			lines = append(lines, line)
		}
		return lines
	}
	for refused, want := range map[string][]string{
		"":      {": /board", "Sell: /order /quote", ": /note", ": /user"},
		"stock": {"Sell: /order /quote", ": /note", ": /user"},
	} {
		if got := menus(refused); !reflect.DeepEqual(got, want) {
			t.Errorf("without %q the menu is %q; want %q", refused, got, want)
		}
	}
	entries = append(entries[:1], entries[3:]...)
	if got, want := menus(""), []string{": /board /note", ": /user"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with no group the menu is %q; want %q", got, want)
	}
}
