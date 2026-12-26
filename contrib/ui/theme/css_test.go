// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"strings"
	"testing"
)

func defaultCSS() string { return CSS(Merge(Theme{}, Theme{}, Default())) }

// block is the text of the rule that starts with open (`:root {` or `.dark {`), up to its closing brace.
func block(t *testing.T, css, open string) string {
	t.Helper()
	_, rest, ok := strings.Cut(css, open)
	if !ok {
		t.Fatalf("no %q in\n%s", open, css)
	}
	body, _, _ := strings.Cut(rest, "}")
	return body
}

// Every colour of the default is written in its mode, in the form the grammar built; the shared tokens are in `:root` only.
func TestTheDefaultCSSHoldsEveryTokenOfTheDefault(t *testing.T) {
	t.Parallel()
	css := defaultCSS()
	root, dark := block(t, css, ":root {"), block(t, css, ".dark {")
	d := Default()
	for _, m := range []struct {
		name string
		body string
		toks Tokens
	}{{"root", root, d.Light}, {"dark", dark, d.Dark}} {
		for k, v := range m.toks {
			if want := "  --" + k + ": " + v + ";\n"; !strings.Contains(m.body, want) {
				t.Errorf("%s has no %q", m.name, want)
			}
		}
	}
	for _, want := range []string{"  --radius: 0.5rem;\n", "  --font-sans-family: Inter, ui-sans-serif,", "  --font-mono-family: \"JetBrains Mono\", ui-monospace,"} {
		if !strings.Contains(root, want) {
			t.Errorf(":root has no %q", want)
		}
		if strings.Contains(dark, strings.TrimSpace(strings.SplitN(want, ":", 2)[0])+":") {
			t.Errorf(".dark repeats the shared token %q", want)
		}
	}
	for _, size := range []string{"2xs", "xs", "sm", "md", "lg", "xl", "2xl"} {
		for name, body := range map[string]string{"root": root, "dark": dark} {
			if !strings.Contains(body, "  --shadow-"+size+"-value: ") {
				t.Errorf("%s has no shadow %s", name, size)
			}
		}
	}
}

// The base numbers draw the shadows of Tailwind and the Design System: `sm` is `0 1px 3px 0 / 0.1` over `0 1px 2px -1px / 0.1`, `xs` is
// `0 1px 2px 0 / 0.05`; a shadow colour of the mode and other numbers move every layer.
func TestTheShadowsFollowTheNumbersAndTheColourOfTheMode(t *testing.T) {
	t.Parallel()
	const black = "color-mix(in srgb, #000000 "
	root := block(t, defaultCSS(), ":root {")
	for _, want := range []string{
		"  --shadow-xs-value: 0px 1px 2px 0px " + black + "5%, transparent);\n",
		"  --shadow-sm-value: 0px 1px 3px 0px " + black + "10%, transparent), 0px 1px 2px -1px " + black + "10%, transparent);\n",
		"  --shadow-2xl-value: 0px 25px 50px -12px " + black + "25%, transparent);\n",
	} {
		if !strings.Contains(root, want) {
			t.Errorf(":root has no %q in\n%s", want, root)
		}
	}
	th := Default()
	th.Dark["shadow-color"] = "#112233"
	th.Shared["shadow-offset-x"], th.Shared["shadow-opacity"] = "2px", "0.2"
	css := CSS(Merge(Theme{}, Theme{}, th))
	if want := "  --shadow-xs-value: 2px 1px 2px 0px color-mix(in srgb, #112233 10%, transparent);\n"; !strings.Contains(block(t, css, ".dark {"), want) {
		t.Errorf(".dark has no %q in\n%s", want, css)
	}
	if want := "  --shadow-xs-value: 2px 1px 2px 0px " + black + "10%, transparent);\n"; !strings.Contains(block(t, css, ":root {"), want) {
		t.Errorf(":root has no %q: a shadow colour of the dark mode reached the light one", want)
	}
}

// A value the grammar refuses, a key outside the closed set and a colour in the wrong group never reach the stylesheet, whatever the
// Resolved holds: this is the line between a stored theme and a stylesheet.
func TestCSSWritesNothingTheGrammarRefuses(t *testing.T) {
	t.Parallel()
	r := Merge(Theme{}, Theme{}, Default())
	r.Light["primary"] = "red; } body { display: none } /*"
	r.Light["ring"] = "url(https://example.com/x)"
	r.Light["sidebar"] = "@import 'https://example.com/x.css'"
	r.Light["evil"] = "#000000"
	r.Light["radius"] = "1rem; } .x { color: red"
	r.Dark["background"] = "#080f17"
	r.Dark["font-sans"] = "Comic Sans MS"
	r.Light["font-sans"] = `Inter, url("https://example.com/f")`
	css := CSS(r)
	for _, bad := range []string{"display", "url(", "@import", "example.com", "evil", "Comic", "1rem", "} .x"} {
		if strings.Contains(css, bad) {
			t.Errorf("the stylesheet holds %q:\n%s", bad, css)
		}
	}
	if !strings.Contains(css, "--background: #080f17;") || strings.Contains(css, "--primary: red") {
		t.Errorf("the good values are not kept, or the bad one is:\n%s", css)
	}
	if got := strings.Count(css, "{"); got != 3 || strings.Count(css, "}") != 3 || !strings.Contains(css, "}\n\n@media not print {\n.dark {\n") {
		t.Errorf("%d rules, want 3 (:root, and .dark where the page is not printed)", got)
	}
}

// A font the application hosts is accepted when the caller names it, as Check does.
func TestCSSTakesTheFontsTheApplicationHosts(t *testing.T) {
	t.Parallel()
	r := Merge(Theme{Shared: Tokens{"font-sans": "Source Sans 3, sans-serif"}}, Theme{}, Default())
	if strings.Contains(CSS(r), "Source Sans 3") {
		t.Error("a font nobody hosts reached the stylesheet")
	}
	if !strings.Contains(CSS(r, "Source Sans 3"), "--font-sans-family: \"Source Sans 3\", sans-serif;") {
		t.Error("a hosted font did not")
	}
}
