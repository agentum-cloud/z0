// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math/big"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Compare orders two Record values of type t: negative, zero or positive. A type with no Compare of its own
// compares its strings.
func Compare(t Type, a, b any) int {
	if c := Types[t].Compare; c != nil {
		return c(a, b)
	}
	return strings.Compare(a.(string), b.(string))
}

func compareInt(a, b any) int {
	x, _ := a.(json.Number).Int64()
	y, _ := b.(json.Number).Int64()
	return cmp.Compare(x, y)
}

func compareTime(a, b any) int {
	x, _ := time.Parse(time.RFC3339, a.(string))
	y, _ := time.Parse(time.RFC3339, b.(string))
	return x.Compare(y)
}

func compareBool(a, b any) int {
	x, y := a.(bool), b.(bool)
	switch {
	case x == y:
		return 0
	case !x:
		return -1
	}
	return 1
}

// Date: a calendar day, YYYY-MM-DD, years 0001 to 9999 (what PostgreSQL's date and Go both hold).

const dateLayout = time.DateOnly

func validDate(s string) bool {
	t, err := time.Parse(dateLayout, s)
	return err == nil && len(s) == len(dateLayout) && t.Year() >= 1 // year 0000 is no PostgreSQL date
}

var dateCodec = codec{ // the Record holds the day as text, the column a date
	enc: func(v any) any { t, _ := time.Parse(dateLayout, v.(string)); return t },
	dec: func(v any) any {
		if t, ok := v.(time.Time); ok {
			return t.Format(dateLayout)
		}
		return nil
	},
}

// Decimal: an exact number kept as text, numeric(Precision, Scale) in the column and compared by math/big, never as a float.

// MaxDecimalText is the longest decimal the type takes, in characters: a numeric holds 1,000 digits, and a sign, a "0" and a point
// ("-0." and 1,000 fraction digits).
const MaxDecimalText = 1003

// MaxDecimalDigits is the most digits of a Decimal, what PostgreSQL's numeric takes as its precision.
const MaxDecimalDigits = 1000

var decimalSyntax = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

func validDecimal(s string) bool { return len(s) <= MaxDecimalText && decimalSyntax.MatchString(s) }

// decimalParts splits a valid decimal into its sign, whole digits and fraction digits; the fraction has no
// trailing zeros ("12.50" and "12.5" are one value) and the sign is false for a zero.
func decimalParts(s string) (neg bool, whole, frac string) {
	neg = strings.HasPrefix(s, "-")
	whole, frac, _ = strings.Cut(strings.TrimPrefix(s, "-"), ".")
	frac = strings.TrimRight(frac, "0")
	return neg && (whole != "0" || frac != ""), whole, frac
}

// decimalCodec: the column hands a numeric over as a pgx Numeric, which is a driver.Valuer that gives its text,
// with the scale of the column ("12.50").
var decimalCodec = codec{
	enc: plain.enc,
	dec: func(v any) any {
		if vl, ok := v.(driver.Valuer); ok {
			v, _ = vl.Value()
		}
		s, _ := v.(string)
		if s == "" {
			return nil
		}
		return s
	},
}

func compareDecimal(a, b any) int {
	x, _ := new(big.Rat).SetString(a.(string))
	y, _ := new(big.Rat).SetString(b.(string))
	return x.Cmp(y)
}

func decimalColumn(f Field) string { return fmt.Sprintf("numeric(%d,%d)", f.Precision, f.Scale) }

// decimalFit writes s with exactly Scale digits after the point, the form the column gives back; a value
// with more digits than the field takes is left as it is for decimalRule to refuse.
func decimalFit(f Field, s string) string {
	if !validDecimal(s) {
		return s
	}
	neg, whole, frac := decimalParts(s)
	if len(frac) > f.Scale {
		return s
	}
	out := whole
	if f.Scale > 0 {
		out += "." + frac + strings.Repeat("0", f.Scale-len(frac))
	}
	if neg {
		out = "-" + out
	}
	return out
}

func decimalRule(f Field, s string) (code, why string) {
	_, whole, frac := decimalParts(s)
	if whole == "0" {
		whole = ""
	}
	switch {
	case len(frac) > f.Scale:
		return CodeWrongType, "have at most " + strconv.Itoa(f.Scale) + " digits after the point"
	case len(whole) > f.Precision-f.Scale:
		return CodeWrongType, "have at most " + strconv.Itoa(f.Precision-f.Scale) + " digits before the point"
	}
	x, _ := new(big.Rat).SetString(s) // exact: never a float
	switch {
	case f.Min != nil && x.Cmp(new(big.Rat).SetInt64(*f.Min)) < 0:
		return CodeTooSmall, fmt.Sprintf("be at least %d", *f.Min)
	case f.Max != nil && x.Cmp(new(big.Rat).SetInt64(*f.Max)) > 0:
		return CodeTooLarge, fmt.Sprintf("be at most %d", *f.Max)
	}
	return "", ""
}

func decimalShape(f Field) map[string]any {
	pat := "^-?(0|[1-9][0-9]{0," + strconv.Itoa(max(f.Precision-f.Scale-1, 0)) + "})"
	if f.Precision == f.Scale { // only a zero before the point
		pat = "^-?0"
	}
	if f.Scale > 0 {
		pat += `(\.[0-9]{1,` + strconv.Itoa(f.Scale) + `})?`
	}
	return map[string]any{"pattern": pat + "$", "x-z0-precision": f.Precision, "x-z0-scale": f.Scale,
		"description": fmt.Sprintf("a decimal with at most %d digits, %d after the point; written with exactly %d", f.Precision, f.Scale, f.Scale)}
}

// IP and CIDR: net/netip. A value with a zone is no IP, and a CIDR with host bits set is refused the way
// PostgreSQL's cidr refuses it.

func validIP(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Zone() == ""
}

func normalizeIP(s string) string {
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return a.String()
	}
	return s
}

func validCIDR(s string) bool {
	p, err := netip.ParsePrefix(s)
	return err == nil && p == p.Masked() && p.Addr().Zone() == ""
}

func normalizeCIDR(s string) string {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.String()
	}
	return s
}

// pgx hands an inet or a cidr column over as a netip.Prefix, and takes one.
var (
	ipCodec = codec{
		enc: func(v any) any { a, _ := netip.ParseAddr(v.(string)); return netip.PrefixFrom(a, a.BitLen()) },
		dec: func(v any) any {
			if p, ok := v.(netip.Prefix); ok {
				return p.Addr().String()
			}
			return nil
		},
	}
	cidrCodec = codec{
		enc: func(v any) any { p, _ := netip.ParsePrefix(v.(string)); return p },
		dec: func(v any) any {
			if p, ok := v.(netip.Prefix); ok {
				return p.String()
			}
			return nil
		},
	}
)
