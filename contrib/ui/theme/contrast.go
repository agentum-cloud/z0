// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import "math"

// Level is how serious a contrast finding is.
type Level int

// The two levels: a Warn is below WCAG AA and is written to the record; a Refuse is below the floor and a theme is not saved.
const (
	Warn Level = iota + 1
	Refuse
)

// The ratios of the contrast rule. Text is refused below 3:1 and warned below 4.5:1 (WCAG AA); the tokens that mark a state against the
// background (the primary, the destructive and the ring) are refused below 2:1 and warned below 3:1 (WCAG AA for a graphic); the input is
// only warned below 3:1. The floor is under what the default of every common design system passes, so that a refusal means unreadable.
const (
	textFloor, textAA       = 3.0, 4.5
	surfaceFloor, surfaceAA = 2.0, 3.0
)

// Finding is one pair of tokens whose contrast is below what it should be.
type Finding struct {
	Mode  Mode
	Token string  // the foreground token (`primary-foreground`) or the token against the background (`ring`)
	On    string  // the token it sits on
	Ratio float64 // the WCAG contrast ratio, 1 to 21
	Level Level
}

// Need is the ratio the pair has to reach at the level of the finding: the floor of a Refuse, WCAG AA of a Warn.
func (f Finding) Need() float64 {
	for _, p := range pairs {
		if p.fg == f.Token && p.bg == f.On {
			if f.Level == Refuse {
				return p.floor
			}
			return p.aa
		}
	}
	return 0
}

type pair struct {
	fg, bg    string
	floor, aa float64 // floor 0: only a warning
}

// pairs are the pairs checked, in the order the findings come out: the text on each surface, then the tokens that mark a state on the
// background.
var pairs = []pair{
	{"foreground", "background", textFloor, textAA},
	{"card-foreground", "card", textFloor, textAA},
	{"popover-foreground", "popover", textFloor, textAA},
	{"primary-foreground", "primary", textFloor, textAA},
	{"secondary-foreground", "secondary", textFloor, textAA},
	{"muted-foreground", "muted", textFloor, textAA},
	{"accent-foreground", "accent", textFloor, textAA},
	{"destructive-foreground", "destructive", textFloor, textAA},
	{"success-foreground", "success", textFloor, textAA},
	{"warning-foreground", "warning", textFloor, textAA},
	{"info-foreground", "info", textFloor, textAA},
	{"sidebar-foreground", "sidebar", textFloor, textAA},
	{"sidebar-primary-foreground", "sidebar-primary", textFloor, textAA},
	{"sidebar-accent-foreground", "sidebar-accent", textFloor, textAA},
	{"destructive", "background", surfaceFloor, surfaceAA},
	{"primary", "background", surfaceFloor, surfaceAA},
	{"ring", "background", surfaceFloor, surfaceAA},
	{"input", "background", 0, surfaceAA},
}

// grounds are the tokens that are the `On` of a pair: what text, or a state, is drawn on. The grammar refuses an alpha below 1 on each of
// them (CheckToken), because the floor lays a translucent foreground over its ground and cannot know what shows through a translucent ground.
// The set is read from the pair table, so a new pair brings its ground. A token that is only a foreground (border, input, ring, the charts, the
// shadow colour) keeps its alpha.
var grounds = func() map[string]bool {
	g := map[string]bool{}
	for _, p := range pairs {
		g[p.bg] = true
	}
	return g
}()

// Ratio returns the WCAG contrast ratio of the colours fg and bg, 1 to 21. A translucent fg is laid over bg; the alpha of bg is ignored (the
// grammar lets no ground be translucent, see grounds).
func Ratio(fg, bg string) (float64, error) {
	f, err := parseColour(fg)
	if err != nil {
		return 0, err
	}
	b, err := parseColour(bg)
	if err != nil {
		return 0, err
	}
	return ratio(f, b), nil
}

// ratio is the contrast of fg on bg: the worst of the readings of a colour a little outside the sRGB gamut (the grammar lets up to gamutEps
// through). A screen draws such a colour clipped, or with its chroma lowered (within about 0.015 of the clip), or, on a wide-gamut display,
// as it is; the unclipped reading is the farthest, and the floor holds for it. Inside the gamut the four readings are one.
func ratio(fg, bg colour) float64 {
	worst := math.Inf(1)
	for _, clipFg := range []bool{true, false} {
		for _, clipBg := range []bool{true, false} {
			worst = math.Min(worst, ratioAs(fg, bg, clipFg, clipBg))
		}
	}
	return worst
}

// ratioAs is the contrast of fg on bg with each oklch colour clipped to the gamut or not.
func ratioAs(fg, bg colour, clipFg, clipBg bool) float64 {
	back := linear(bg, clipBg)
	front := linear(fg, clipFg)
	if fg.hasA {
		for i := range front {
			front[i] = fg.a*front[i] + (1-fg.a)*back[i]
		}
	}
	l1, l2 := luminance(front), luminance(back)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

// Contrast checks the pairs of r, mode by mode (light first), and returns the findings in a fixed order. A pair with a token missing or not
// a colour is skipped: check the grammar first, and check a stored theme on its merge with the default, not alone.
func Contrast(r Resolved) []Finding {
	var out []Finding
	for _, m := range []Mode{Light, Dark} {
		tok := r.Of(m)
		for _, p := range pairs {
			fg, err1 := parseColour(tok[p.fg])
			bg, err2 := parseColour(tok[p.bg])
			if err1 != nil || err2 != nil {
				continue
			}
			x := ratio(fg, bg)
			switch {
			case p.floor > 0 && x < p.floor:
				out = append(out, Finding{Mode: m, Token: p.fg, On: p.bg, Ratio: x, Level: Refuse})
			case x < p.aa:
				out = append(out, Finding{Mode: m, Token: p.fg, On: p.bg, Ratio: x, Level: Warn})
			}
		}
	}
	return out
}

// linear returns the colour as linear sRGB (alpha ignored), each channel 0 to 1; an oklch colour outside the sRGB gamut is clipped when clip
// is set and left as it is when not.
func linear(c colour, clip bool) [3]float64 {
	switch c.space {
	case "hex", "rgb":
		return [3]float64{lin(c.v[0] / 255), lin(c.v[1] / 255), lin(c.v[2] / 255)}
	case "hsl":
		r, g, b := hslToRGB(c.v[0], c.v[1]/100, c.v[2]/100)
		return [3]float64{lin(r), lin(g), lin(b)}
	}
	if !clip {
		return oklchRaw(c.v[0], c.v[1], c.v[2])
	}
	return oklchToLinear(c.v[0], c.v[1], c.v[2])
}

// lin is the sRGB transfer function undone: the channel 0 to 1 as light.
func lin(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func hslToRGB(h, s, l float64) (r, g, b float64) {
	h = math.Mod(math.Mod(h, 360)+360, 360)
	a := s * math.Min(l, 1-l)
	f := func(n float64) float64 {
		k := math.Mod(n+h/30, 12)
		return l - a*math.Max(-1, math.Min(math.Min(k-3, 9-k), 1))
	}
	return f(0), f(8), f(4)
}

// oklchRaw converts OKLCH to linear sRGB (Björn Ottosson's matrices) without clipping: a channel outside 0 to 1 means the colour is outside
// the sRGB gamut.
func oklchRaw(l, c, h float64) [3]float64 {
	hr := h * math.Pi / 180
	a, b := c*math.Cos(hr), c*math.Sin(hr)
	cube := func(x float64) float64 { return x * x * x }
	l_ := cube(l + 0.3963377774*a + 0.2158037573*b)
	m_ := cube(l - 0.1055613458*a - 0.0638541728*b)
	s_ := cube(l - 0.0894841775*a - 1.2914855480*b)
	return [3]float64{
		4.0767416621*l_ - 3.3077115913*m_ + 0.2309699292*s_,
		-1.2684380046*l_ + 2.6097574011*m_ - 0.3413193965*s_,
		-0.0041960863*l_ - 0.7034186147*m_ + 1.7076147010*s_,
	}
}

// oklchToLinear is oklchRaw clipped to the gamut; the grammar lets no colour through that the clip would change by more than gamutEps.
func oklchToLinear(l, c, h float64) [3]float64 {
	out := oklchRaw(l, c, h)
	for i, x := range out {
		out[i] = math.Max(0, math.Min(1, x))
	}
	return out
}

// luminance is the relative luminance of WCAG 2.
func luminance(c [3]float64) float64 { return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2] }
