// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"reflect"
	"slices"
	"testing"
)

func TestThePresetsAreTheSixOfTheDesignSystem(t *testing.T) {
	t.Parallel()
	want := []string{"amber", "blue", "green", "rose", "slate", "zinc"}
	if got := Presets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Presets() = %v, want %v", got, want)
	}
}

// Every preset holds the same colours in both modes, all of them known, and the radius and the two font stacks.
func TestAPresetIsComplete(t *testing.T) {
	t.Parallel()
	known := ColourKeys()
	for _, name := range Presets() {
		p, ok := Preset(name)
		if !ok {
			t.Fatalf("Preset(%q) is unknown", name)
		}
		for _, m := range []Mode{Light, Dark} {
			got := p.Of(m)
			for k := range got {
				if !slices.Contains(known, k) {
					t.Errorf("%s %s: %q is not a colour of the closed set", name, m, k)
				}
			}
			// shadow-color is the one colour the Design System does not set: a shadow is drawn in the default of the engine
			if len(got) != len(known)-1 {
				t.Errorf("%s %s: %d colours, want %d", name, m, len(got), len(known)-1)
			}
		}
		for _, k := range []string{"radius", "font-sans", "font-mono"} {
			if p.Shared[k] == "" {
				t.Errorf("%s: no %s", name, k)
			}
		}
	}
}

func TestTheDefaultIsAPreset(t *testing.T) {
	t.Parallel()
	d := Default()
	slate, _ := Preset("slate")
	if !reflect.DeepEqual(d, slate) {
		t.Fatalf("Default() is not the preset slate")
	}
	const sans = `Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, "Noto Sans", "Helvetica Neue", Arial, sans-serif`
	const mono = `"JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace`
	if d.Shared["font-sans"] != sans || d.Shared["font-mono"] != mono {
		t.Errorf("the fonts of the default are %q and %q", d.Shared["font-sans"], d.Shared["font-mono"])
	}
	// the default is a theme like any other: the grammar takes both stacks, as they are
	for k, v := range map[string]string{"font-sans": sans, "font-mono": mono} {
		if got, err := CheckToken("shared", k, v); err != nil || got != v {
			t.Errorf("the grammar on the default %s: %q, %v", k, got, err)
		}
	}
}

// The six presets and the default of the Design System, pinned by value: the radius and the primary and the background of both modes.
func TestThePresetsAreThoseOfTheDesignSystem(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, radius                                       string
		lightPrimary, lightBackground, darkPrimary, darkBg string
	}{
		{"slate", "0.5rem", "#1f2e44", "#f7f9fb", "#dce6f2", "#080f17"},
		{"zinc", "0.375rem", "#212127", "#f8f8f9", "#e7e7eb", "#0e0e10"},
		{"blue", "0.5rem", "#1957d2", "#f7f8fa", "#5fa7ff", "#090f16"},
		{"green", "0.625rem", "#0a6d37", "#f7f9f8", "#55d180", "#0a100d"},
		{"rose", "0.75rem", "#b8196f", "#f9f8f8", "#f37fb0", "#110d0e"},
		{"amber", "0.375rem", "#b87300", "#f9f8f7", "#fab72a", "#110e0a"},
	} {
		p, ok := Preset(c.name)
		if !ok {
			t.Fatalf("no preset %s", c.name)
		}
		for _, w := range []struct{ got, want, what string }{
			{p.Shared["radius"], c.radius, "radius"},
			{p.Light["primary"], c.lightPrimary, "light primary"},
			{p.Light["background"], c.lightBackground, "light background"},
			{p.Dark["primary"], c.darkPrimary, "dark primary"},
			{p.Dark["background"], c.darkBg, "dark background"},
		} {
			if w.got != w.want {
				t.Errorf("%s %s = %q, want %q", c.name, w.what, w.got, w.want)
			}
		}
		// the sidebar mark follows the primary in every preset
		if p.Light["sidebar-primary"] != p.Light["primary"] || p.Dark["sidebar-primary"] != p.Dark["primary"] {
			t.Errorf("%s: sidebar-primary differs from primary", c.name)
		}
	}
	// the default of the Design System is slate: navy #1f2e44 on #f7f9fb
	if d := Default(); d.Light["primary"] != "#1f2e44" || d.Light["background"] != "#f7f9fb" || d.Dark["primary"] != "#dce6f2" || d.Dark["background"] != "#080f17" {
		t.Errorf("the default is not the slate of the Design System: %q on %q, %q on %q", d.Light["primary"], d.Light["background"], d.Dark["primary"], d.Dark["background"])
	}
}

// A theme z0 ships obeys what z0 asks of a stored one: the grammar accepts it whole, and its contrast has no finding.
func TestEveryShippedPresetPassesTheValidatorAndTheFloor(t *testing.T) {
	t.Parallel()
	for _, name := range Presets() {
		p, _ := Preset(name)
		clean, problems := Check(p)
		if len(problems) != 0 {
			t.Errorf("%s: %+v", name, problems)
		}
		if !reflect.DeepEqual(clean, p) {
			t.Errorf("%s: the grammar changed a shipped value", name)
		}
		for _, f := range Contrast(Merge(Theme{}, Theme{}, p)) {
			t.Errorf("%s %s: %s on %s is %.2f:1 (level %d)", name, f.Mode, f.Token, f.On, f.Ratio, f.Level)
		}
	}
}

// The Design System lists 38 colours; the closed set has 39. The 39th, shadow-color, is the colour of a shadow: no preset sets it (a
// shadow is drawn in the engine's default), and a theme may set it, so a complete theme has either 38 colours or 39.
func TestTheShadowColourIsOptional(t *testing.T) {
	t.Parallel()
	p := Default()
	if _, set := p.Light["shadow-color"]; set {
		t.Fatal("the default sets shadow-color")
	}
	if _, problems := Check(p); len(problems) != 0 {
		t.Errorf("a theme without shadow-color: %+v", problems)
	}
	p.Light["shadow-color"], p.Dark["shadow-color"] = "#000000", "#000000"
	if _, problems := Check(p); len(problems) != 0 {
		t.Errorf("a theme with shadow-color: %+v", problems)
	}
	if got := len(ColourKeys()) - 1; got != 38 {
		t.Errorf("the colours without shadow-color are %d, the Design System lists 38", got)
	}
}

func TestAnUnknownPresetIsNotFound(t *testing.T) {
	t.Parallel()
	if _, ok := Preset("nope"); ok {
		t.Fatal("Preset(nope) found something")
	}
}

// What a caller does to a result must not reach the next one: the shipped data is shared by every request.
func TestAResultIsTheCallersOwn(t *testing.T) {
	t.Parallel()
	a := Default()
	a.Light["primary"] = "#000000"
	a.Shared["radius"] = "9rem"
	p, _ := Preset("blue")
	p.Dark["background"] = "#ffffff"
	if b := Default(); b.Light["primary"] == "#000000" || b.Shared["radius"] == "9rem" {
		t.Error("a change to Default() reached the next call")
	}
	if q, _ := Preset("blue"); q.Dark["background"] == "#ffffff" {
		t.Error("a change to Preset() reached the next call")
	}
}

func TestTheKeysAreTheClosedSet(t *testing.T) {
	t.Parallel()
	if got := len(ColourKeys()); got != 39 {
		t.Errorf("%d colour keys, want 39", got)
	}
	for _, k := range SharedKeys() {
		if k == "spacing" {
			t.Error("spacing is not a token: the density is the person's choice")
		}
	}
}
