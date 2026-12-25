// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import (
	"math"
	"strings"
	"testing"
)

func TestRatio(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, fg, bg string
		want, tol    float64
	}{
		{"black on white", "#000000", "#ffffff", 21, 1e-9},
		{"the same colour", "#336699", "#336699", 1, 1e-9},
		{"white on white in oklch and hsl", "oklch(1 0 0)", "hsl(0 0% 100%)", 1, 0.01},
		{"the order does not matter", "#ffffff", "#000000", 21, 1e-9},
		{"grey 777 on white", "#777777", "#ffffff", 4.48, 0.005},
		{"rgb", "rgb(0 0 0)", "rgb(100% 100% 100%)", 21, 1e-9},
		// the default dark destructive of the shadcn kind of theme on its foreground: 2.77 by the formula of the other tools, which clip; the
		// colour is a little outside the sRGB gamut and the unclipped reading, the worse one, is 2.75
		{"destructive of tweakcn on its foreground", "oklch(0.704 0.191 22.216)", "oklch(0.985 0 0)", 2.75, 0.01},
		// a green danger button with white text: 6.78 by the formula of the other tools
		{"green with white text", "oklch(0.45 0.15 150)", "oklch(1 0 0)", 6.78, 0.05},
		{"half transparent black over white", "#00000080", "#ffffff", 1.909, 0.05},
		{"hex without hash", "000", "fff", 21, 1e-9},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := Ratio(c.fg, c.bg)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(got-c.want) > c.tol {
				t.Fatalf("Ratio(%s, %s) = %.4f, want %.4f", c.fg, c.bg, got, c.want)
			}
		})
	}
	// out of gamut: the clip and a browser's chroma reduction disagree by a factor of 2.5 in the worst case, so there is no ratio to give
	for _, bad := range [][2]string{{"red", "#fff"}, {"#fff", "var(--x)"}, {"", "#fff"}, {"oklch(0.9 0.4 30)", "#ffffff"}, {"#fff", "oklch(0.85 0.4 330)"}} {
		if _, err := Ratio(bad[0], bad[1]); err == nil {
			t.Errorf("Ratio(%q, %q) did not fail", bad[0], bad[1])
		}
	}
}

// pairs of the default theme, every other token left at the default of the preset slate.
func slate(t *testing.T) Resolved {
	t.Helper()
	p, _ := Preset("slate")
	return Resolved{Light: p.Light, Dark: p.Dark}
}

func find(fs []Finding, m Mode, token, on string) (Finding, bool) {
	for _, f := range fs {
		if f.Mode == m && f.Token == token && f.On == on {
			return f, true
		}
	}
	return Finding{}, false
}

func TestTheFloorRefusesWhatCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, key, value string
		token, on        string
		level            Level
	}{
		// text the colour of its background, a destructive button and a focus ring that vanish
		{"white on white", "foreground", "#f7f9fb", "foreground", "background", Refuse},
		{"a destructive button that is the background", "destructive", "#f7f9fb", "destructive", "background", Refuse},
		{"a ring that is the background", "ring", "#f7f9fb", "ring", "background", Refuse},
		{"a primary that is the background", "primary", "#f7f9fb", "primary", "background", Refuse},
		{"text of 2.3 to 1", "muted-foreground", "#9a9ea3", "muted-foreground", "muted", Refuse},
		// between the floor and AA: a warning, never a refusal
		{"a ring of 2.7 to 1 is a warning", "ring", "#8e9aa8", "ring", "background", Warn},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := slate(t)
			light := Tokens{}
			for k, v := range r.Light {
				light[k] = v
			}
			light[c.key] = c.value
			fs := Contrast(Resolved{Light: light, Dark: r.Dark})
			f, ok := find(fs, Light, c.token, c.on)
			if !ok {
				t.Fatalf("no finding for %s on %s in %+v", c.token, c.on, fs)
			}
			if f.Level != c.level {
				t.Errorf("%s on %s: level %d at %.2f:1, want %d", c.token, c.on, f.Level, f.Ratio, c.level)
			}
			if f.Ratio < 1 || f.Ratio > 21 {
				t.Errorf("ratio %.2f out of range", f.Ratio)
			}
		})
	}
}

// The bounds: text is refused below 3:1 and warned below 4.5:1; the three non-text tokens are refused below 2:1 and warned below 3:1.
func TestTheBoundsOfTheFloor(t *testing.T) {
	t.Parallel()
	grey := func(v string) Resolved {
		return Resolved{Light: Tokens{"background": "#ffffff", "foreground": v, "ring": v, "input": v, "border": v}}
	}
	text := func(v string) (Finding, bool) { return find(Contrast(grey(v)), Light, "foreground", "background") }
	nontext := func(v string, token string) (Finding, bool) {
		return find(Contrast(grey(v)), Light, token, "background")
	}
	if _, ok := text("#000000"); ok {
		t.Error("black text on white has a finding")
	}
	if f, ok := text("#777777"); !ok || f.Level != Warn { // 4.48
		t.Errorf("4.48 text: %+v", f)
	}
	if f, ok := text("#949494"); !ok || f.Level != Warn { // 3.03
		t.Errorf("3.03 text: %+v", f)
	}
	if f, ok := text("#999999"); !ok || f.Level != Refuse { // 2.85
		t.Errorf("2.85 text: %+v", f)
	}
	if f, ok := nontext("#949494", "ring"); ok { // 3.03: no finding
		t.Errorf("3.03 ring: %+v", f)
	}
	if f, ok := nontext("#aaaaaa", "ring"); !ok || f.Level != Warn { // 2.32
		t.Errorf("2.32 ring: %+v", f)
	}
	if f, ok := nontext("#bbbbbb", "ring"); !ok || f.Level != Refuse { // 1.92
		t.Errorf("1.92 ring: %+v", f)
	}
	if f, ok := nontext("#bbbbbb", "input"); !ok || f.Level != Warn { // input has no floor, only the AA warning
		t.Errorf("1.92 input: %+v", f)
	}
	if f, ok := nontext("#bbbbbb", "border"); ok { // border is not a pair
		t.Errorf("border: %+v", f)
	}
}

// A colour a little outside the sRGB gamut (the grammar lets up to gamutEps through) is drawn by a screen either clipped or with its
// chroma lowered, and a wide-gamut screen shows it unclipped: the floor takes the worst of what these show. This colour is 3.02:1 on white
// clipped and 2.99:1 unclipped, so it is below the floor of text.
func TestAColourOutsideTheGamutIsMeasuredAtItsWorst(t *testing.T) {
	t.Parallel()
	const out = "oklch(0.692 0.21 42)"
	if x, err := Ratio(out, "#ffffff"); err != nil || x >= textFloor {
		t.Fatalf("Ratio(%s, white) = %.4f (%v), want below %v", out, x, err, textFloor)
	}
	// the same pair the other way round, and with the colour as the ground
	if x, err := Ratio("#ffffff", out); err != nil || x >= textFloor {
		t.Fatalf("Ratio(white, %s) = %.4f (%v), want below %v", out, x, err, textFloor)
	}
	r := Resolved{Light: Tokens{"background": "#ffffff", "foreground": out}}
	f, ok := find(Contrast(r), Light, "foreground", "background")
	if !ok || f.Level != Refuse {
		t.Errorf("%s on white: %+v, want a refusal", out, f)
	}
	// a colour inside the gamut is measured as before
	inside := Resolved{Light: Tokens{"background": "#ffffff", "foreground": "oklch(0.45 0.1 42)"}}
	if f, ok := find(Contrast(inside), Light, "foreground", "background"); ok {
		t.Errorf("a colour inside the gamut has a finding: %+v", f)
	}
}

func TestAPairWithATokenMissingIsSkipped(t *testing.T) {
	t.Parallel()
	if fs := Contrast(Resolved{Light: Tokens{"foreground": "#ffffff"}, Dark: Tokens{"background": "#ffffff", "foreground": "not a colour"}}); len(fs) != 0 {
		t.Errorf("findings for pairs that cannot be computed: %+v", fs)
	}
}

// A valid theme that deceives (a dangerous button in green) passes the contrast check. This is why a button never
// relies on its colour alone, and it is the limit of this check.
func TestContrastDoesNotSeeTheHue(t *testing.T) {
	t.Parallel()
	r := Resolved{Light: Tokens{"background": "#ffffff", "destructive": "oklch(0.45 0.15 150)", "destructive-foreground": "#ffffff"}}
	if fs := Contrast(r); len(fs) != 0 {
		t.Errorf("findings for a green destructive: %+v", fs)
	}
}

func TestFindingsAreInAFixedOrder(t *testing.T) {
	t.Parallel()
	bad := Tokens{"background": "#ffffff", "foreground": "#ffffff", "card": "#ffffff", "card-foreground": "#ffffff", "ring": "#ffffff"}
	a, b := Contrast(Resolved{Light: bad, Dark: bad}), Contrast(Resolved{Dark: bad, Light: bad})
	if len(a) != 6 || len(a) != len(b) {
		t.Fatalf("%d and %d findings, want 6", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("finding %d differs: %+v and %+v", i, a[i], b[i])
		}
	}
	if a[0].Mode != Light || a[len(a)-1].Mode != Dark {
		t.Errorf("light is not first: %+v", a)
	}
}

// What the Design System claims of its own presets: every text pair at AA, and the input and the ring at 3:1 on the background, the card,
// the popover and the muted surface, in the six presets and both modes. The test fails where the claim does not hold.
//
// No shipped preset is below the floor: a theme z0 ships must pass the rule it imposes on a stored one. (The amber light primary was a
// yellow fill, #f5af20, 1.79:1 on the background; the Design System's #b87300 is 3.6:1 and keeps its dark text at 4.5:1.)
func TestThePresetsKeepTheirClaimsOfContrast(t *testing.T) {
	t.Parallel()
	for _, name := range Presets() {
		p, _ := Preset(name)
		for _, m := range []Mode{Light, Dark} {
			tok := p.Of(m)
			for _, f := range Contrast(Resolved{Light: tok}) {
				id := name + " " + string(m) + " " + f.Token + " on " + f.On
				switch {
				// a refusal or a text pair, the input or the ring below AA breaks the claim; primary and destructive between 2:1 and 3:1 are not claimed
				case f.Level == Refuse || strings.HasSuffix(f.Token, "foreground") || f.Token == "input" || f.Token == "ring":
					t.Errorf("%s is %.2f:1 (level %d)", id, f.Ratio, f.Level)
				default:
					t.Logf("%s is %.2f:1, not claimed by the Design System", id, f.Ratio)
				}
			}
			for _, key := range []string{"input", "ring"} {
				for _, on := range []string{"background", "card", "popover", "muted"} {
					r, err := Ratio(tok[key], tok[on])
					if err != nil {
						t.Fatal(err)
					}
					if r < 3 {
						t.Errorf("%s %s: %s on %s is %.2f:1, the Design System claims 3:1", name, m, key, on, r)
					}
				}
			}
		}
	}
}

// A finding says the ratio it had to reach: the floor of a refusal, WCAG AA of a warning, and for a pair that is no pair of the rule, 0.
func TestFindingNeed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		f    Finding
		want float64
	}{
		{Finding{Token: "foreground", On: "background", Level: Refuse}, 3},
		{Finding{Token: "foreground", On: "background", Level: Warn}, 4.5},
		{Finding{Token: "ring", On: "background", Level: Refuse}, 2},
		{Finding{Token: "ring", On: "background", Level: Warn}, 3},
		{Finding{Token: "input", On: "background", Level: Warn}, 3},
		{Finding{Token: "primary", On: "card", Level: Warn}, 0},
	} {
		if got := c.f.Need(); got != c.want {
			t.Errorf("%+v: Need %v, want %v", c.f, got, c.want)
		}
	}
}
