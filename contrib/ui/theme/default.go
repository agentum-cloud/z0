// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	_ "embed" // default.json
	"encoding/json"
	"maps"
	"slices"
	"sync"
)

// defaultJSON is the one source of the default theme: the presets of the Design System as data, with the fonts every preset shares.
//
//go:embed default.json
var defaultJSON []byte

type shipped struct {
	Default string           `json:"default"`
	Shared  Tokens           `json:"shared"`
	Presets map[string]Theme `json:"presets"`
}

// load decodes default.json once. The file is part of the program, so a file that does not decode is a bug found by every test.
var load = sync.OnceValue(func() shipped {
	var s shipped
	if err := json.Unmarshal(defaultJSON, &s); err != nil {
		panic("theme: default.json: " + err.Error())
	}
	return s
})

// clone returns a theme of its own: the shipped maps are shared by every caller and never handed out.
func clone(t Theme) Theme {
	return Theme{Light: maps.Clone(t.Light), Dark: maps.Clone(t.Dark), Shared: maps.Clone(t.Shared)}
}

// Default returns the theme z0 ships: every colour of both modes, the radius and the font stacks. It is a preset (the one default.json names).
func Default() Theme {
	p, _ := Preset(load().Default)
	return p
}

// Presets returns the names of the shipped presets, sorted.
func Presets() []string {
	return slices.Sorted(maps.Keys(load().Presets))
}

// Preset returns the shipped preset of that name as a complete theme (the fonts every preset shares are in it), or false for an unknown
// name. The result is the caller's own: changing it changes no later result.
func Preset(name string) (Theme, bool) {
	s := load()
	p, ok := s.Presets[name]
	if !ok {
		return Theme{}, false
	}
	p = clone(p)
	if p.Shared == nil {
		p.Shared = Tokens{}
	}
	for k, v := range s.Shared {
		if _, set := p.Shared[k]; !set {
			p.Shared[k] = v
		}
	}
	return p, true
}
