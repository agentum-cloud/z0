// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import "encoding/json"

// protocol is the version of the page config this module writes and the bundle reads (PROTOCOL in web/src/config.ts): a bundle refuses a page
// of another version. An application builds its own bundle ([Bundle]) with a release of the npm package that may not be this module's: the number goes up when
// a bundle that is published already could not read the config any more, or would misread it. A member that is only new does not raise it, and is optional for
// the bundle until the next number.
const protocol = 1

// config is the one document the pages handler writes into the page, in `<script type="application/json" id="z0-ui">`, and the bundle reads
// once at boot (web/src/config.ts). Its shape is pinned on both sides by testdata/config.golden.json: this side marshals the file back to
// itself, and the TypeScript side checks the same file `satisfies UIConfig`. Every list and map is never nil, so the document never holds a
// null (the bundle reads an array or an object there).
type config struct {
	Server     *serverConfig             `json:"server,omitempty"`
	Version    int                       `json:"version"`
	Name       string                    `json:"name"`              // what the application is called
	Release    string                    `json:"release,omitempty"` // the release of z0 that runs, as its repository names it ("v0.9.0"), for the links to its documents; absent for one that has no name there
	User       userConfig                `json:"user"`              // the person of the session
	Breakpoint int                       `json:"breakpoint"`        // narrower than this many CSS pixels the menu is a sheet
	Prefix     string                    `json:"prefix"`
	API        string                    `json:"api"`
	Login      string                    `json:"login,omitempty"`   // the login of the session: Login?return=<a page> comes back to that page; absent when it is no clean path
	Logout     string                    `json:"logout,omitempty"`  // a path of the app that a form is posted to, to sign out; absent when the app gave none
	Account    string                    `json:"account,omitempty"` // a path of the app with the person's own account; absent when the app gave none
	Assets     []string                  `json:"assets"`
	Empty      bool                      `json:"empty"`            // the application gave no resource of its own
	Resources  map[string]resourceConfig `json:"resources"`        // by name, those the person may list (see [UI.resourcesFor])
	Closed     map[string]linkConfig     `json:"closed,omitempty"` // by name, those with no rule in force, for whoever may write one: their entries are in the menu, and nobody may list them yet (see [UI.closedFor])
	Shut       map[string]linkConfig     `json:"shut,omitempty"`   // by name, those with a rule in force that does not let this person list them, for whoever may write one: they are in no menu
	Menus      []menuConfig              `json:"menus"`
	Lists      []linkConfig              `json:"lists,omitempty"` // the lists of the system that the person may open and that their menu does not have (see [InEveryMenu])
	Icons      map[string]string         `json:"icons"`           // the drawing of each icon that the menus name, the `d` of one path (see drawings)
	Pages      []pageConfig              `json:"pages"`
	Refused    bool                      `json:"refused,omitempty"` // the address that was asked for is a page this person does not have (see Page): it is answered 403, and not named
	Slots      []slotConfig              `json:"slots"`
	Labels     map[string]string         `json:"labels"`
}

// userConfig is who is signed in, in words for that person: the name, and the address when the name is not the address. Mark is whom the page was
// given to, which every call of the page sends back (see markOf). ID is their id, as created_by and the authors of a request hold it: the page then says
// "you" for it, and knows a vote of theirs that would not count.
// Kind is there because a rule that asks for a person lets nobody in where a sign-in does not say who is one.
type userConfig struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
	Mark   string `json:"mark"`
	Kind   string `json:"kind,omitempty"` // what the sign-in says they are: person, agent, service, or unknown where it does not say
}

type resourceConfig struct {
	Link    linkConfig                   `json:"link"` // its list, which the menu may not have (Hidden)
	Columns []string                     `json:"columns"`
	Groups  []groupConfig                `json:"groups"`
	Lines   []linesConfig                `json:"lines"`
	Widgets map[string]string            `json:"widgets"`
	Hidden  bool                         `json:"hidden"`
	System  bool                         `json:"system"`           // it is not one of the application's own (WithSystem)
	Tones   map[string]map[string]string `json:"tones,omitempty"`  // of the values of an Enum, by the field and the value (see [Tones])
	Begins  map[string]string            `json:"begins,omitempty"` // what the form of a new record holds at first, by the field (see [Begins])
	Create  *createConfig                `json:"create,omitempty"` // what the application calls the making of one (see [CreateWords])
}

type createConfig struct {
	Button string `json:"button"`
	Done   string `json:"done"`
}

type groupConfig struct {
	Label   string   `json:"label"`
	Members []string `json:"members"`
	Folded  bool     `json:"folded,omitempty"` // a form shows it closed (see [Folded])
}

type linesConfig struct {
	Edge    string   `json:"edge"`
	Columns []string `json:"columns"`
}

type linkConfig struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	One   string `json:"one"` // what one record of the list is called in a sentence, by the name of its resource: "purchase order"; "" for a page, which is no list
	// The next three are of a link of the menu alone, and absent where there is none. The links of a [Submenu] stand one after the other among those of their
	// group, so that a bundle that knows no submenu still has them all.
	Icon        string `json:"icon,omitempty"`
	Submenu     string `json:"submenu,omitempty"` // the label of the submenu it stands in
	SubmenuIcon string `json:"submenuIcon,omitempty"`
	// Of a resource alone: it is of the module that signs people in (its clients, its invitations), so an edge of it to a person makes it no list of people.
	SignIn bool `json:"signIn,omitempty"`
	// Of a list of the group of the system: the resource it is of, so that the page of its rule calls it as the menu does. (Those of the application's own have it
	// from the member they stand under.)
	Resource string `json:"resource,omitempty"`
}

// menuConfig is a group of the menu: with an icon an entry that opens, and with none a section under a heading, or, with no label either, links that stand by
// themselves. System marks the group of what is not the application's own: the bundle draws it last, closed, under its own word for it.
type menuConfig struct {
	Group  string       `json:"group"`
	Icon   string       `json:"icon"`
	System bool         `json:"system"`
	Links  []linkConfig `json:"links"`
}

// pageConfig is a page of the application that this person has (see [Page]); its screen is the component the bundle was started with under this path.
type pageConfig struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

type slotConfig struct {
	Name       string   `json:"name"`
	Components []string `json:"components"`
}

// marshalConfig writes the config as the page carries it, inside a script element: encoding/json writes <, > and & as \u00XX and U+2028 and
// U+2029 as   and  , so no value, whatever the application declared, closes the element or opens a comment in it.
func marshalConfig(c config) ([]byte, error) { return json.Marshal(c) }

// newConfig is the config of an application before anything is said of it: no list of it is nil.
func newConfig(prefix string) config {
	return config{
		Version:   protocol,
		Prefix:    prefix,
		API:       prefix + "/api",
		Assets:    []string{},
		Resources: map[string]resourceConfig{},
		Menus:     []menuConfig{},
		Icons:     map[string]string{},
		Pages:     []pageConfig{},
		Slots:     []slotConfig{},
		Labels:    map[string]string{},
	}
}

// resourceConfigOf is what the config says of a resource of which the application says nothing: the bundle draws it from the documents of the API.
func resourceConfigOf(link linkConfig) resourceConfig {
	return resourceConfig{Link: link, Columns: []string{}, Groups: []groupConfig{}, Lines: []linesConfig{}, Widgets: map[string]string{}}
}
