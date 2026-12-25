// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package theme holds the design tokens of the z0 interface as data: the default theme and its presets (default.json, embedded), the
// closed grammar a stored value must match (Check), the contrast floor (Contrast) and the order in which stored, application and
// default values merge (Merge). Everything here is a pure function: no I/O, no SQL, no clock, and no value is ever copied into a
// stylesheet, because Check parses a value and returns it built again from what it parsed.
package theme

import "slices"

// Mode is a colour mode of the interface. A value never crosses from one mode to the other.
type Mode string

// The two modes.
const (
	Light Mode = "light"
	Dark  Mode = "dark"
)

// Tokens maps the name of a token to its value (`primary` to `#1f2e44`).
type Tokens map[string]string

// Theme is a partial or complete set of tokens: the colours of each mode and the tokens that both modes share (the radius, the fonts, the
// shadow numbers). A stored theme holds only what it changes; the default holds every colour.
type Theme struct {
	Light  Tokens `json:"light,omitempty"`
	Dark   Tokens `json:"dark,omitempty"`
	Shared Tokens `json:"shared,omitempty"`
}

// Resolved is what a page uses: for each mode, every token with its effective value (the colours of the mode and the shared tokens), after
// Merge. The contrast of a theme is checked on this, never on the stored part alone.
type Resolved struct {
	Light Tokens
	Dark  Tokens
}

// Of returns the tokens of the mode m (nil for a mode that is not Light or Dark).
func (r Resolved) Of(m Mode) Tokens {
	switch m {
	case Light:
		return r.Light
	case Dark:
		return r.Dark
	}
	return nil
}

// Of returns the colours of the mode m (nil for a mode that is not Light or Dark).
func (t Theme) Of(m Mode) Tokens {
	switch m {
	case Light:
		return t.Light
	case Dark:
		return t.Dark
	}
	return nil
}

// kind is the type of the value a token holds, and so the grammar that checks it.
type kind int

const (
	kindColour kind = iota + 1
	kindLength
	kindNumber
	kindFont
)

// colourKeys are the colours of a mode, in the order the Design System lists them: the semantic pairs, the chart, the sidebar and the
// shadow colour. The set is closed: any other key is refused.
var colourKeys = []string{
	"background", "foreground", "card", "card-foreground", "popover", "popover-foreground",
	"primary", "primary-foreground", "secondary", "secondary-foreground", "muted", "muted-foreground",
	"accent", "accent-foreground", "destructive", "destructive-foreground",
	"success", "success-foreground", "warning", "warning-foreground", "info", "info-foreground",
	"border", "input", "ring",
	"chart-1", "chart-2", "chart-3", "chart-4", "chart-5",
	"sidebar", "sidebar-foreground", "sidebar-primary", "sidebar-primary-foreground",
	"sidebar-accent", "sidebar-accent-foreground", "sidebar-border", "sidebar-ring",
	"shadow-color",
}

// sharedKinds are the tokens both modes share. There is no spacing: the density is a choice of the person, not of the theme.
var sharedKinds = map[string]kind{
	"radius":          kindLength,
	"letter-spacing":  kindLength,
	"shadow-offset-x": kindLength, "shadow-offset-y": kindLength, "shadow-blur": kindLength, "shadow-spread": kindLength,
	"shadow-opacity": kindNumber,
	"font-sans":      kindFont, "font-serif": kindFont, "font-mono": kindFont,
}

// ColourKeys returns the names of the colours of a mode (39 of them), in the order of the Design System.
func ColourKeys() []string { return slices.Clone(colourKeys) }

// SharedKeys returns the names of the tokens both modes share, sorted.
func SharedKeys() []string {
	keys := make([]string, 0, len(sharedKinds))
	for k := range sharedKinds {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// kindOf is the kind of the token key in the group (a mode or shared), or false when the group does not take it.
func kindOf(group string, key string) (kind, bool) {
	if group == "shared" {
		k, ok := sharedKinds[key]
		return k, ok
	}
	if slices.Contains(colourKeys, key) {
		return kindColour, true
	}
	return 0, false
}
