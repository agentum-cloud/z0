// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"maps"
	"reflect"
	"testing"
)

var (
	defTheme = Theme{
		Light:  Tokens{"primary": "#010101", "ring": "#010102", "background": "#010103"},
		Dark:   Tokens{"primary": "#020201", "ring": "#020202", "background": "#020203"},
		Shared: Tokens{"radius": "0.5rem", "font-sans": "Inter"},
	}
	appTheme = Theme{
		Light:  Tokens{"primary": "#030301", "background": "#030303"},
		Dark:   Tokens{"ring": "#040402"},
		Shared: Tokens{"radius": "1rem"},
	}
)

func TestTheOrderOfTheLayers(t *testing.T) {
	t.Parallel()
	stored := Theme{
		Light:  Tokens{"primary": "#050501"},
		Shared: Tokens{"primary": "#060601", "ring": "#060602", "radius": "0.25rem"},
	}
	got := Merge(stored, appTheme, defTheme)
	for _, c := range []struct {
		name      string
		mode      Mode
		key, want string
	}{
		{"stored mode wins over stored shared", Light, "primary", "#050501"},
		{"stored shared wins over the application's mode", Light, "ring", "#060602"},
		{"stored shared wins in the other mode too: it is shared", Dark, "ring", "#060602"},
		{"stored shared wins over the application's shared", Light, "radius", "0.25rem"},
		{"stored shared wins in dark when stored dark has none", Dark, "primary", "#060601"},
		{"the application's mode wins over the default's", Light, "background", "#030303"},
		{"the default fills what nothing else has", Dark, "background", "#020203"},
		{"the default's shared", Light, "font-sans", "Inter"},
	} {
		if v := got.Of(c.mode)[c.key]; v != c.want {
			t.Errorf("%s: %s %s = %q, want %q", c.name, c.mode, c.key, v, c.want)
		}
	}
}

// A value of the light mode is never used in the dark mode, and the other way: a dark mode with no primary of its own gets the primary of the
// default's dark mode, not the stored light one.
func TestAValueNeverCrossesFromOneModeToTheOther(t *testing.T) {
	t.Parallel()
	stored := Theme{Light: Tokens{"primary": "#aa0000", "background": "#bb0000"}}
	got := Merge(stored, Theme{}, defTheme)
	if got.Light["primary"] != "#aa0000" || got.Light["background"] != "#bb0000" {
		t.Errorf("light = %v", got.Light)
	}
	if got.Dark["primary"] != "#020201" || got.Dark["background"] != "#020203" {
		t.Errorf("dark took a light value: %v", got.Dark)
	}
	stored = Theme{Dark: Tokens{"ring": "#00aa00"}}
	got = Merge(stored, appTheme, defTheme)
	if got.Light["ring"] != "#010102" || got.Dark["ring"] != "#00aa00" {
		t.Errorf("ring: light %q dark %q", got.Light["ring"], got.Dark["ring"])
	}
	// the application's dark ring does not reach its light mode either
	got = Merge(Theme{}, appTheme, defTheme)
	if got.Light["ring"] != "#010102" || got.Dark["ring"] != "#040402" {
		t.Errorf("app ring: light %q dark %q", got.Light["ring"], got.Dark["ring"])
	}
}

func TestMergingNothingGivesTheDefault(t *testing.T) {
	t.Parallel()
	d := Default()
	got := Merge(Theme{}, Theme{}, d)
	for _, m := range []Mode{Light, Dark} {
		want := Tokens{}
		maps.Copy(want, d.Of(m))
		maps.Copy(want, d.Shared)
		if !reflect.DeepEqual(got.Of(m), want) {
			t.Errorf("%s: %d tokens, want %d (the colours of the default and its shared tokens)", m, len(got.Of(m)), len(want))
		}
	}
	if len(got.Light) != 38+len(d.Shared) {
		t.Errorf("%d light tokens, want %d", len(got.Light), 38+len(d.Shared))
	}
}

func TestMergeDropsKeysOutsideTheClosedSet(t *testing.T) {
	t.Parallel()
	stored := Theme{Light: Tokens{"evil": "x", "--primary": "y", "spacing": "0rem"}, Shared: Tokens{"spacing": "0rem"}}
	got := Merge(stored, Theme{}, defTheme)
	for _, k := range []string{"evil", "--primary", "spacing"} {
		if _, ok := got.Light[k]; ok {
			t.Errorf("light has %q", k)
		}
	}
	if len(got.Light) != 5 { // primary, ring, background of the default, radius and font-sans
		t.Errorf("light = %v", got.Light)
	}
}

func TestMergeSharesNothingWithItsArguments(t *testing.T) {
	t.Parallel()
	stored := Theme{Light: Tokens{"primary": "#050501"}}
	app, def := Theme{Dark: Tokens{"ring": "#040402"}}, defTheme
	keep := [3]Theme{{Light: maps.Clone(stored.Light)}, {Dark: maps.Clone(app.Dark)}, Theme{
		Light: maps.Clone(def.Light), Dark: maps.Clone(def.Dark), Shared: maps.Clone(def.Shared)}}
	got := Merge(stored, app, def)
	got.Light["primary"], got.Dark["ring"], got.Light["radius"] = "#ffffff", "#ffffff", "9rem"
	if !reflect.DeepEqual(stored, keep[0]) || !reflect.DeepEqual(app, keep[1]) || !reflect.DeepEqual(def, keep[2]) {
		t.Errorf("an argument changed:\n%+v\n%+v\n%+v", stored, app, def)
	}
	if again := Merge(stored, app, def); again.Light["primary"] != "#050501" || again.Dark["ring"] != "#040402" {
		t.Errorf("a change to a result reached the next one: %v", again.Light)
	}
}

// What a person sees is the merged result, so the contrast of a stored change is checked on it: a stored background alone leaves the
// default's foreground, and the pair can become unreadable though the stored theme holds no text colour.
func TestTheContrastOfAStoredChangeIsCheckedOnTheMergedResult(t *testing.T) {
	t.Parallel()
	d := Default()
	stored := Theme{Light: Tokens{"background": d.Light["foreground"]}} // the background becomes the colour of the text
	fs := Contrast(Merge(stored, Theme{}, d))
	if f, ok := find(fs, Light, "foreground", "background"); !ok || f.Level != Refuse {
		t.Errorf("the merged theme has no refusal for foreground on background: %+v", fs)
	}
	if fs := Contrast(Resolved{Light: stored.Light}); len(fs) != 0 {
		t.Errorf("the stored part alone has findings: %+v", fs)
	}
	if fs := Contrast(Merge(Theme{}, Theme{}, d)); len(fs) != 0 {
		t.Errorf("the default has findings: %+v", fs)
	}
}
