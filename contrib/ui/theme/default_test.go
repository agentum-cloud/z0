// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"reflect"
	"slices"
	"testing"
)

func TestThePresetsAreTheSixOfTheDesignSystem(t *testing.T) {
	want := []string{"amber", "blue", "green", "rose", "slate", "zinc"}
	if got := Presets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Presets() = %v, want %v", got, want)
	}
}

// Every preset holds the same colours in both modes, all of them known, and the radius and the two font stacks.
func TestAPresetIsComplete(t *testing.T) {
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
	d := Default()
	slate, _ := Preset("slate")
	if !reflect.DeepEqual(d, slate) {
		t.Fatalf("Default() is not the preset slate")
	}
	if d.Shared["font-sans"] != "Inter, system-ui, sans-serif" || d.Shared["font-mono"] != `"JetBrains Mono", ui-monospace, monospace` {
		t.Errorf("the fonts of the default are %q and %q", d.Shared["font-sans"], d.Shared["font-mono"])
	}
}

func TestAnUnknownPresetIsNotFound(t *testing.T) {
	if _, ok := Preset("nope"); ok {
		t.Fatal("Preset(nope) found something")
	}
}

// What a caller does to a result must not reach the next one: the shipped data is shared by every request.
func TestAResultIsTheCallersOwn(t *testing.T) {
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
	if got := len(ColourKeys()); got != 39 {
		t.Errorf("%d colour keys, want 39", got)
	}
	for _, k := range SharedKeys() {
		if k == "spacing" {
			t.Error("spacing is not a token: the density is the person's choice")
		}
	}
}
