// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Problem is one refusal: the token and why. Path is where the token sits in a theme (`/light/primary`).
type Problem struct {
	Path   string
	Token  string
	Reason string
}

// Error makes a Problem an error: the path and the reason.
func (p Problem) Error() string { return p.Path + ": " + p.Reason }

// forbidden are the strings no value holds, whatever its kind: what ends a declaration or a rule, starts a comment, an at-rule, a function
// that fetches or computes, or a tag. The grammar would refuse them anyway (a value must match one pattern as a whole); the list only lets the
// refusal say why.
var forbidden = []string{";", "{", "}", "<", ">", "\\", "/*", "*/", "@", "!", "url(", "var(", "calc(", "expression(", "image(", "env("}

// The families a stack may name: the two every z0 build hosts (the files are served by the application), the system fonts the Design
// System stacks fall back to (a local family makes no network request, so the font-src of the CSP does not apply to it), and the generic
// families a browser always has. The three lists are closed.
var (
	hostedFonts = []string{"Inter", "JetBrains Mono"}
	localFonts  = []string{
		"Segoe UI", "Roboto", "Noto Sans", "Helvetica Neue", "Arial", "SFMono-Regular", "Menlo", "Consolas", "Liberation Mono", "BlinkMacSystemFont",
	}
	genericFonts = []string{"sans-serif", "serif", "monospace", "system-ui", "ui-sans-serif", "ui-serif", "ui-monospace", "ui-rounded", "-apple-system"}
)

// fontNameRe is the name of a family: letters, digits, spaces and hyphens, at most 40 characters.
var fontNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 -]{0,39}$`)

// bound is the range of a length, in rem (a px is 1/16 rem, an em is a rem).
type bound struct{ lo, hi float64 }

var lengthBounds = map[string]bound{
	"radius":          {0, 1.5},
	"letter-spacing":  {-0.025, 0.05},
	"shadow-offset-x": {-1, 1},
	"shadow-offset-y": {-1, 1},
	"shadow-blur":     {0, 2},
	"shadow-spread":   {-0.5, 0.5},
}

const maxShadowOpacity = 0.5

// Check validates t against the closed grammar. It returns t built again from what was parsed (only the tokens that passed) and one Problem
// for each token that did not, sorted by path. fonts are the families the application hosts besides the two z0 ships.
func Check(t Theme, fonts ...string) (Theme, []Problem) {
	var out Theme
	var probs []Problem
	for _, g := range []struct {
		name string
		in   Tokens
		out  *Tokens
	}{{"light", t.Light, &out.Light}, {"dark", t.Dark, &out.Dark}, {"shared", t.Shared, &out.Shared}} {
		for k, raw := range g.in {
			v, err := CheckToken(g.name, k, raw, fonts...)
			if err != nil {
				probs = append(probs, Problem{Path: "/" + g.name + "/" + k, Token: k, Reason: reasonOf(err)})
				continue
			}
			if *g.out == nil {
				*g.out = Tokens{}
			}
			(*g.out)[k] = v
		}
	}
	sort.Slice(probs, func(i, j int) bool { return probs[i].Path < probs[j].Path })
	return out, probs
}

// reasonOf is the text of err without the prefix of the token (CheckToken already names the token in its error; the Problem carries it).
func reasonOf(err error) string {
	var te tokenError
	if errors.As(err, &te) {
		return te.reason
	}
	return err.Error()
}

type tokenError struct{ token, reason string }

func (e tokenError) Error() string { return e.token + ": " + e.reason }

// CheckToken validates one value of the token key in group (`light`, `dark` or `shared`) and returns it normalised: built again from what
// the grammar parsed, not a copy of the input. A refusal is an error that names the token and the reason.
func CheckToken(group, key, raw string, fonts ...string) (string, error) {
	refuse := func(format string, a ...any) (string, error) {
		return "", tokenError{token: key, reason: fmt.Sprintf(format, a...)}
	}
	if group != "light" && group != "dark" && group != "shared" {
		return refuse("%q is not a group of a theme: light, dark or shared", group)
	}
	k, ok := kindOf(group, key)
	if !ok {
		switch {
		case group == "shared" && slices.Contains(colourKeys, key):
			return refuse("a colour belongs in light or dark, not in shared")
		case group != "shared" && sharedKinds[key] != 0:
			return refuse("this token is shared by both modes: put it in shared")
		}
		return refuse("not a token of the closed set")
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; (c < 0x20 && c != '\n' && c != '\t') || c >= 0x7f { // the edges are trimmed below; a line break inside matches no pattern
			return refuse("a value holds printable ASCII only")
		}
	}
	low := strings.ToLower(raw)
	for _, f := range forbidden {
		if strings.Contains(low, f) {
			return refuse("a value never holds %q", f)
		}
	}
	switch k {
	case kindColour:
		c, err := parseColour(raw)
		if err != nil {
			return refuse("%v", err)
		}
		if grounds[key] && c.a < 1 {
			return refuse("a surface takes no alpha below 1: the contrast floor cannot read what shows through it")
		}
		return c.String(), nil
	case kindLength:
		v, err := parseLength(key, raw)
		if err != nil {
			return refuse("%v", err)
		}
		return v, nil
	case kindNumber:
		v, err := parseOpacity(raw)
		if err != nil {
			return refuse("%v", err)
		}
		return v, nil
	}
	v, err := parseFonts(raw, fonts)
	if err != nil {
		return refuse("%v", err)
	}
	return v, nil
}

// parseLength reads `0` or a number with the unit rem, px or em, inside the bound of the token.
func parseLength(key, raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) > 64 {
		return "", errors.New("longer than 64 characters")
	}
	b := lengthBounds[key]
	if s == "0" {
		return "0", nil
	}
	x, unit, err := number(s, "rem", "px", "em")
	if err != nil {
		return "", errors.New("a length is 0 or a number with the unit rem, px or em")
	}
	if unit == "" {
		if x != 0 {
			return "", errors.New("a length needs the unit rem, px or em")
		}
		return "0", nil
	}
	rem := x
	if unit == "px" {
		rem = x / 16
	}
	const eps = 1e-9
	if rem < b.lo-eps || rem > b.hi+eps {
		return "", fmt.Errorf("outside %s to %s rem", fnum(b.lo), fnum(b.hi))
	}
	if x == 0 {
		return "0", nil
	}
	return fnum(x) + unit, nil
}

// parseOpacity reads a number from 0 to the bound of the shadow opacity.
func parseOpacity(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) > 64 {
		return "", errors.New("longer than 64 characters")
	}
	x, _, err := number(s)
	if err != nil {
		return "", errors.New("a number")
	}
	if x < 0 || x > maxShadowOpacity {
		return "", fmt.Errorf("outside 0 to %s", fnum(maxShadowOpacity))
	}
	return fnum(x), nil
}

// parseFonts reads a font stack as a list of families and checks each against the closed lists: the hosted families, the local system ones,
// the generic ones and the application's own. The stack has no length cap; what comes out is rebuilt from the families, the ones with a
// space in double quotes.
func parseFonts(raw string, extra []string) (string, error) {
	hosted := slices.Concat(hostedFonts, localFonts, genericFonts)
	for _, f := range extra {
		if fontNameRe.MatchString(f) {
			hosted = append(hosted, f)
		}
	}
	families, err := splitFamilies(raw)
	if err != nil {
		return "", err
	}
	out := make([]string, 0, len(families))
	for _, f := range families {
		name := strings.Join(strings.Fields(f.name), " ")
		i := slices.IndexFunc(hosted, func(h string) bool { return strings.EqualFold(h, name) })
		if i < 0 {
			if !fontNameRe.MatchString(name) {
				return "", errors.New("a font family is 1 to 40 ASCII letters, digits, spaces and hyphens")
			}
			return "", fmt.Errorf("the font family %q is not one the theme may name", name)
		}
		if f.quoted && slices.Contains(genericFonts, hosted[i]) {
			return "", fmt.Errorf("%q is a generic family: write it without quotes", name)
		}
		out = append(out, cssFamily(hosted[i]))
	}
	return strings.Join(out, ", "), nil
}

// cssFamily writes a family the way a stylesheet needs it: in double quotes when it holds a space or starts with a digit (neither is a CSS
// identifier, and a browser drops the whole declaration for it), bare otherwise.
func cssFamily(name string) string {
	if strings.Contains(name, " ") || (name[0] >= '0' && name[0] <= '9') {
		return `"` + name + `"`
	}
	return name
}

// CheckFont says why name cannot be a family the application hosts (UITheme.Fonts): 1 to 40 ASCII letters, digits, single spaces and hyphens,
// starting with a letter or a digit. A name that fails it is an error, never dropped.
func CheckFont(name string) error {
	if !fontNameRe.MatchString(name) || name != strings.Join(strings.Fields(name), " ") {
		return fmt.Errorf("%q is not a font family: 1 to 40 ASCII letters, digits, single spaces and hyphens, starting with a letter or a digit", name)
	}
	return nil
}

type family struct {
	name   string
	quoted bool
}

// splitFamilies splits a stack at its commas outside quotes; a family is a quoted name or a run of words.
func splitFamilies(raw string) ([]family, error) {
	var out []family
	rest := strings.TrimSpace(raw)
	if rest == "" {
		return nil, errors.New("empty font stack")
	}
	for {
		rest = strings.TrimLeft(rest, " ")
		var f family
		if rest != "" && (rest[0] == '"' || rest[0] == '\'') {
			end := strings.IndexByte(rest[1:], rest[0])
			if end < 0 {
				return nil, errors.New("a quote is not closed")
			}
			f = family{name: rest[1 : 1+end], quoted: true}
			rest = strings.TrimLeft(rest[end+2:], " ")
			if rest != "" && rest[0] != ',' {
				return nil, errors.New("a quoted family is followed by a comma or the end")
			}
		} else {
			end := strings.IndexByte(rest, ',')
			if end < 0 {
				end = len(rest)
			}
			f = family{name: strings.TrimSpace(rest[:end])}
			rest = rest[end:]
		}
		if strings.ContainsAny(f.name, `"'`) {
			return nil, errors.New("a quote inside a family name")
		}
		if strings.TrimSpace(f.name) == "" {
			return nil, errors.New("an empty font family")
		}
		out = append(out, f)
		if rest == "" {
			return out, nil
		}
		rest = rest[1:] // the comma
		if strings.TrimSpace(rest) == "" {
			return nil, errors.New("an empty font family after the last comma")
		}
	}
}
