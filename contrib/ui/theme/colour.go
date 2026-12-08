// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// numberRe is a number as a token holds it: an optional sign, digits, an optional fraction. No exponent, no `inf`, no hexadecimal form
// (what strconv.ParseFloat would also take).
var numberRe = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)$`)

// colour is a colour as the grammar parsed it: the space it was written in and its numbers. The text that comes out of it (String) is built
// from these numbers, never from the bytes that went in.
type colour struct {
	space string     // "hex", "rgb" (both 0 to 255), "hsl" (degrees, percent, percent) or "oklch" (lightness 0 to 1, chroma, degrees)
	v     [3]float64 // the three components
	a     float64    // alpha, 0 to 1
	hasA  bool       // an alpha was written
}

// fnum formats a number the shortest way that reads back the same, rounded to six decimals so that a percent turned into a fraction is exact.
func fnum(x float64) string {
	x = math.Round(x*1e6) / 1e6
	if x == 0 {
		return "0" // no "-0"
	}
	return strconv.FormatFloat(x, 'f', -1, 64)
}

// String is the normal form of the colour: lower case, one space between numbers, `#rrggbb[aa]`, `hsl(h s% l% [/ a])`, `rgb(r g b [/ a])` or
// `oklch(l c h [/ a])`.
func (c colour) String() string {
	alpha := ""
	if c.hasA {
		alpha = " / " + fnum(c.a)
	}
	switch c.space {
	case "hex":
		s := fmt.Sprintf("#%02x%02x%02x", int(c.v[0]), int(c.v[1]), int(c.v[2]))
		if c.hasA {
			s += fmt.Sprintf("%02x", int(math.Round(c.a*255)))
		}
		return s
	case "rgb":
		return "rgb(" + fnum(c.v[0]) + " " + fnum(c.v[1]) + " " + fnum(c.v[2]) + alpha + ")"
	case "hsl":
		return "hsl(" + fnum(c.v[0]) + " " + fnum(c.v[1]) + "% " + fnum(c.v[2]) + "%" + alpha + ")"
	}
	return "oklch(" + fnum(c.v[0]) + " " + fnum(c.v[1]) + " " + fnum(c.v[2]) + alpha + ")"
}

// parseColour parses a colour the closed grammar knows: hex with or without `#` (3, 4, 6 or 8 digits), a bare HSL triple, and
// `oklch()`, `hsl()`, `hsla()`, `rgb()` and `rgba()` holding numbers only. Everything else, a name, `var()`, `calc()`, `url()`, is refused.
func parseColour(raw string) (colour, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return colour{}, errors.New("empty")
	}
	if len(s) > 64 {
		return colour{}, errors.New("longer than 64 characters")
	}
	if s == "transparent" { // the colour `#00000000`: the same rule as any other alpha, so it is refused where an alpha is
		return colour{space: "hex", a: 0, hasA: true}, nil
	}
	if c, ok := parseHex(strings.TrimPrefix(s, "#")); ok {
		return c, nil
	}
	if strings.HasPrefix(s, "#") {
		return colour{}, errors.New("a hex colour has 3, 4, 6 or 8 hexadecimal digits")
	}
	open := strings.IndexByte(s, '(')
	if open < 0 {
		return parseBareHSL(s)
	}
	if !strings.HasSuffix(s, ")") || strings.Count(s, "(") != 1 || strings.Count(s, ")") != 1 {
		return colour{}, errors.New("unbalanced parentheses")
	}
	name, inner := s[:open], s[open+1:len(s)-1]
	switch name {
	case "oklch", "hsl", "hsla", "rgb", "rgba":
	default:
		return colour{}, errors.New("only hex, oklch(), hsl() and rgb() colours are accepted")
	}
	fields, alpha, hasAlpha, err := splitArgs(inner)
	if err != nil {
		return colour{}, err
	}
	c := colour{space: strings.TrimSuffix(name, "a")}
	if len(fields) != 3 {
		return colour{}, errors.New("a colour has three components")
	}
	if hasAlpha {
		if c.a, err = parseAlpha(alpha); err != nil {
			return colour{}, err
		}
		c.hasA = true
	}
	switch c.space {
	case "oklch":
		err = c.oklchOf(fields)
	case "hsl":
		err = c.hslOf(fields)
	default:
		err = c.rgbOf(fields)
	}
	if err != nil {
		return colour{}, err
	}
	return c, nil
}

// parseHex reads 3, 4, 6 or 8 hexadecimal digits, in either case.
func parseHex(h string) (colour, bool) {
	switch len(h) {
	case 3, 4:
		var e strings.Builder
		for _, r := range h {
			e.WriteRune(r)
			e.WriteRune(r)
		}
		h = e.String()
	case 6, 8:
	default:
		return colour{}, false
	}
	var b [4]float64
	for i := 0; i < len(h); i += 2 {
		n, err := strconv.ParseUint(h[i:i+2], 16, 8)
		if err != nil || strings.ContainsAny(h[i:i+2], "+-_x") {
			return colour{}, false
		}
		b[i/2] = float64(n)
	}
	c := colour{space: "hex", v: [3]float64{b[0], b[1], b[2]}, a: 1}
	if len(h) == 8 {
		c.hasA, c.a = true, b[3]/255
	}
	return c, true
}

// parseBareHSL reads the form shadcn used to write, `220 14% 96%` or `0, 0%, 0%`, as an HSL colour.
func parseBareHSL(s string) (colour, error) {
	fields, _, hasAlpha, err := splitArgs(s)
	if err != nil || hasAlpha || len(fields) != 3 {
		return colour{}, errors.New("not a colour: use hex, oklch(), hsl() or rgb()")
	}
	c := colour{space: "hsl", a: 1}
	if err := c.hslOf(fields); err != nil {
		return colour{}, err
	}
	return c, nil
}

// splitArgs splits the inside of a colour function into its components and its alpha: separated by spaces or commas, the alpha after a
// slash (or as a fourth component in the comma form).
func splitArgs(inner string) (fields []string, alpha string, hasAlpha bool, err error) {
	parts := strings.Split(inner, "/")
	if len(parts) > 2 {
		return nil, "", false, errors.New("more than one slash")
	}
	fields = strings.FieldsFunc(parts[0], func(r rune) bool { return r == ' ' || r == ',' })
	if len(parts) == 2 {
		a := strings.TrimSpace(parts[1])
		if a == "" || strings.ContainsAny(a, " ,\t\n") {
			return nil, "", false, errors.New("the alpha after the slash is one number")
		}
		return fields, a, true, nil
	}
	if len(fields) == 4 {
		return fields[:3], fields[3], true, nil
	}
	return fields, "", false, nil
}

// number reads a number with the unit one of `units` ("" for none) and returns the number and the unit it had.
func number(tok string, units ...string) (float64, string, error) {
	for _, u := range units {
		if u == "" {
			continue
		}
		if n, ok := strings.CutSuffix(tok, u); ok && numberRe.MatchString(n) {
			x, err := strconv.ParseFloat(n, 64)
			return x, u, err
		}
	}
	if numberRe.MatchString(tok) {
		x, err := strconv.ParseFloat(tok, 64)
		return x, "", err
	}
	return 0, "", errors.New("not a number")
}

func between(name string, x, lo, hi float64) error {
	if x < lo || x > hi || math.IsNaN(x) {
		return fmt.Errorf("%s is outside %s to %s", name, fnum(lo), fnum(hi))
	}
	return nil
}

func parseAlpha(tok string) (float64, error) {
	x, unit, err := number(tok, "%")
	if err != nil {
		return 0, fmt.Errorf("alpha: %w", err)
	}
	if unit == "%" {
		x /= 100
	}
	if err := between("alpha", x, 0, 1); err != nil {
		return 0, err
	}
	return x, nil
}

func (c *colour) oklchOf(f []string) error {
	l, unit, err := number(f[0], "%")
	if err != nil {
		return fmt.Errorf("lightness: %w", err)
	}
	if unit == "%" {
		l /= 100
	}
	ch, _, err := number(f[1])
	if err != nil {
		return fmt.Errorf("chroma: %w", err)
	}
	h, _, err := number(f[2], "deg")
	if err != nil {
		return fmt.Errorf("hue: %w", err)
	}
	for _, b := range []error{between("lightness", l, 0, 1), between("chroma", ch, 0, 0.5), between("hue", h, -360, 360)} {
		if b != nil {
			return b
		}
	}
	for _, x := range oklchRaw(l, ch, h) {
		if x < -gamutEps || x > 1+gamutEps {
			return errors.New("the colour is outside the sRGB gamut: a screen draws it with less chroma than measured, lower the chroma")
		}
	}
	c.v = [3]float64{l, ch, h}
	c.fillAlpha()
	return nil
}

// gamutEps is how far a linear sRGB channel of an oklch colour may lie outside 0 to 1 before the colour is refused. A screen clips a channel
// to the gamut, lowers the chroma instead, or (wide gamut) shows it as it is; the contrast floor takes the worse of the clipped and the
// unclipped reading (ratio), and these readings differ by this much at most: measured on 40 community themes of the shadcn kind, no oklch
// value is over it, while 24 of their 292 (the default destructive of shadcn among them) lie outside the gamut by 0.0001 or more.
const gamutEps = 0.02

func (c *colour) hslOf(f []string) error {
	h, _, err := number(f[0], "deg")
	if err != nil {
		return fmt.Errorf("hue: %w", err)
	}
	s, _, err := number(f[1], "%")
	if err != nil {
		return fmt.Errorf("saturation: %w", err)
	}
	l, _, err := number(f[2], "%")
	if err != nil {
		return fmt.Errorf("lightness: %w", err)
	}
	for _, b := range []error{between("hue", h, -360, 360), between("saturation", s, 0, 100), between("lightness", l, 0, 100)} {
		if b != nil {
			return b
		}
	}
	c.v = [3]float64{h, s, l}
	c.fillAlpha()
	return nil
}

func (c *colour) rgbOf(f []string) error {
	var pct int
	for i, tok := range f {
		x, unit, err := number(tok, "%")
		if err != nil {
			return fmt.Errorf("component %d: %w", i+1, err)
		}
		if unit == "%" {
			pct++
			x = x * 255 / 100
		}
		if err := between("a component", x, 0, 255); err != nil {
			return err
		}
		c.v[i] = x
	}
	if pct != 0 && pct != 3 {
		return errors.New("components are all percentages or all numbers")
	}
	c.fillAlpha()
	return nil
}

// fillAlpha makes an absent alpha opaque.
func (c *colour) fillAlpha() {
	if !c.hasA {
		c.a = 1
	}
}
