// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"strings"
)

// defaultShadowColour is the colour of a shadow when no theme sets shadow-color: the engine's default.
const defaultShadowColour = "#000000"

// shadowLayer is one layer of a shadow at the base numbers (an offset of 1px, a blur of 3px, an opacity of 0.1): the offset down and the blur
// in px, the spread in px, and the opacity as a multiple of the theme's. The seven sizes are those of Tailwind, so that the base numbers
// draw `shadow-sm` exactly as Tailwind and the Design System do.
type shadowLayer struct{ y, blur, spread, alpha float64 }

var shadowSizes = []struct {
	name   string
	layers []shadowLayer
}{
	{"2xs", []shadowLayer{{1, 0, 0, 0.5}}},
	{"xs", []shadowLayer{{1, 2, 0, 0.5}}},
	{"sm", []shadowLayer{{1, 3, 0, 1}, {1, 2, -1, 1}}},
	{"md", []shadowLayer{{4, 6, -1, 1}, {2, 4, -2, 1}}},
	{"lg", []shadowLayer{{10, 15, -3, 1}, {4, 6, -4, 1}}},
	{"xl", []shadowLayer{{20, 25, -5, 1}, {8, 10, -6, 1}}},
	{"2xl", []shadowLayer{{25, 50, -12, 2.5}}},
}

// CSS writes r as the stylesheet a page links: the tokens of the light mode in `:root` and those of the dark mode in `.dark` (but on paper, which is light in either mode), as CSS
// variables the bundle's `theme.css` maps to Tailwind's names. Only the closed set is written, each value after CheckToken (fonts are the
// families the application hosts besides the two z0 ships) and in the form the grammar built, so that a value that is not valid is left out
// and no value of r, whatever it holds, reaches the stylesheet as written. The shared tokens are written once, in `:root`; the shadows are
// written in both modes, because the shadow colour is the one of the mode. A Resolved with no shadow numbers (Merge with Default always has
// them) has no shadows.
func CSS(r Resolved, fonts ...string) string {
	var b strings.Builder
	b.WriteString(":root {\n")
	writeMode(&b, "light", r.Light, true, fonts)
	b.WriteString("}\n\n@media not print {\n.dark {\n")
	writeMode(&b, "dark", r.Dark, false, fonts)
	b.WriteString("}\n}\n")
	return b.String()
}

func writeMode(b *strings.Builder, group string, toks Tokens, shared bool, fonts []string) {
	line := func(name, value string) { b.WriteString("  --" + name + ": " + value + ";\n") }
	checked := func(g, key string) (string, bool) {
		raw, ok := toks[key]
		if !ok {
			return "", false
		}
		v, err := CheckToken(g, key, raw, fonts...)
		return v, err == nil
	}
	for _, k := range colourKeys {
		if v, ok := checked(group, k); ok && k != "shadow-color" {
			line(k, v)
		}
	}
	if shared {
		for _, k := range []string{"radius", "letter-spacing"} {
			if v, ok := checked("shared", k); ok {
				line(k, v)
			}
		}
		for _, k := range []string{"font-sans", "font-serif", "font-mono"} {
			if v, ok := checked("shared", k); ok {
				line(k+"-family", v)
			}
		}
	}
	writeShadows(b, group, checked)
}

// writeShadows writes the seven shadows of the mode from the five shared numbers and the shadow colour. The offset down, the blur and the
// opacity scale the layers of shadowSizes (the base numbers are 1px, 3px and 0.1), the spread is added to theirs and the offset across is
// added to every layer; an opacity above 1 is 1.
func writeShadows(b *strings.Builder, group string, checked func(group, key string) (string, bool)) {
	var n [5]float64
	for i, k := range []string{"shadow-offset-x", "shadow-offset-y", "shadow-blur", "shadow-spread", "shadow-opacity"} {
		v, ok := checked("shared", k)
		if !ok {
			return
		}
		x, unit, err := number(v, "rem", "px", "em")
		if err != nil {
			return
		}
		if unit == "rem" || unit == "em" {
			x *= 16
		}
		n[i] = x
	}
	x, y, blur, spread, opacity := n[0], n[1], n[2], n[3], n[4]
	colour, ok := checked(group, "shadow-color")
	if !ok {
		colour = defaultShadowColour
	}
	for _, s := range shadowSizes {
		layers := make([]string, len(s.layers))
		for i, l := range s.layers {
			alpha := min(l.alpha*opacity, 1)
			layers[i] = fnum(x) + "px " + fnum(l.y*y) + "px " + fnum(l.blur*blur/3) + "px " + fnum(l.spread+spread) + "px color-mix(in srgb, " + colour + " " + fnum(alpha*100) + "%, transparent)"
		}
		b.WriteString("  --shadow-" + s.name + "-value: " + strings.Join(layers, ", ") + ";\n")
	}
}
