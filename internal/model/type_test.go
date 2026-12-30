// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestEveryTypeAcceptsASample catches a Type constant that has no entry in
// types, and an entry whose check rejects a valid value.
func TestEveryTypeAcceptsASample(t *testing.T) {
	t.Parallel()
	samples := map[Type]any{
		String:  "a",
		Int:     json.Number("1"),
		Bool:    true,
		Time:    "2026-11-27T08:00:00Z",
		Email:   "a@example.com",
		Phone:   "+84901234567",
		URL:     "https://example.com",
		Domain:  "example.com",
		Ref:     "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c",
		File:    "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c",
		Text:    "a\nb",
		Date:    "2026-11-28",
		Decimal: "12.50",
		IP:      "10.0.0.1",
		CIDR:    "10.0.0.0/8",
		JSON:    map[string]any{"a": []any{json.Number("1")}},
		Strings: []any{"a", "b\nc"},
	}
	if len(Types) != int(TypeCount) {
		t.Errorf("%d entries in types for %d constants", len(Types), TypeCount)
	}
	for ty := range TypeCount {
		info, ok := Types[ty]
		v, hasSample := samples[ty]
		switch {
		case !ok:
			t.Errorf("type %d has no entry in types", ty)
		case info.Schema == nil || info.Check == nil || info.SqlType == "":
			t.Errorf("type %d has an incomplete entry", ty)
		case !hasSample:
			t.Errorf("type %d has no sample here", ty)
		case !info.Check(v):
			t.Errorf("type %d rejects its own sample", ty)
		}
	}
}

// TestStringsIsAListOfTextsAndStoredNowhere: Strings takes an array of texts and nothing else, and a stored resource that has one is
// refused (an Unstored one, which no table holds, may: it is the shape of a route's Answer).
func TestStringsIsAListOfTextsAndStoredNowhere(t *testing.T) {
	t.Parallel()
	check := Types[Strings].Check
	for name, v := range map[string]any{"a list": []any{"a", "b"}, "an empty list": []any{}, "a text": "a", "a number in it": []any{json.Number("1")}, "a null in it": []any{nil}, "a NUL": []any{"a\x00"}, "an object": map[string]any{}} {
		if got := check(v); got != (name == "a list" || name == "an empty list") {
			t.Errorf("%s: Check says %v", name, got)
		}
	}
	if Types[Strings].Schema["type"] != "array" {
		t.Errorf("the schema is %v, want an array", Types[Strings].Schema)
	}
	f := Field{Name: "codes", Type: Strings}
	r := Resource{Name: "codeset", Plural: "codesets", Fields: []Field{f}}
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "for a route's Answer") {
		t.Errorf("a stored resource with a Strings field: %v, want it refused, naming the Answer", err)
	}
	r.Unstored = true
	if err := r.Validate(); err != nil {
		t.Errorf("an unstored resource with a Strings field: %v", err)
	}
	f.MaxLength = 5
	if err := (Resource{Name: "codeset", Plural: "codesets", Unstored: true, Fields: []Field{f}}).Validate(); err == nil {
		t.Errorf("a Strings field with a MaxLength is refused: it is no text")
	}
}

// TestTheLimitsOfTheTextTypes: the schema and the check give the same longest value.
func TestTheLimitsOfTheTextTypes(t *testing.T) {
	t.Parallel()
	for ty, limit := range map[Type]int{Email: MaxEmail, URL: MaxURL, Domain: MaxDomain} {
		info := Types[ty]
		if info.Schema["maxLength"] != limit {
			t.Errorf("%v: the schema says %v, the limit is %d", ty, info.Schema["maxLength"], limit)
		}
		long := map[Type]func(n int) string{
			Email: func(n int) string { return strings.Repeat("a", n-len("@example.com")) + "@example.com" },
			URL:   func(n int) string { return "https://example.com/" + strings.Repeat("a", n-len("https://example.com/")) },
			Domain: func(n int) string {
				tail := "com"
				if (n-len(tail))%2 == 1 {
					tail = "xcom"
				}
				return strings.Repeat("a.", (n-len(tail))/2) + tail
			},
		}[ty]
		if v := long(limit); len(v) != limit || !info.Check(v) {
			t.Errorf("%v: a value of %d bytes should be valid", ty, limit)
		}
		if v := long(limit + 1); len(v) != limit+1 || info.Check(v) {
			t.Errorf("%v: a value of %d bytes should be refused", ty, limit+1)
		}
	}
}

// TestAnIdIsTheCanonicalForm: the path /orders/{id} takes 8-4-4-4-12 hex digits and nothing the uuid package also reads.
func TestAnIdIsTheCanonicalForm(t *testing.T) {
	t.Parallel()
	const id = "0190a1b2-c3d4-4e5f-8a6b-7c8d9e0f1a2b"
	for _, s := range []string{id, strings.ToUpper(id)} {
		if CanonicalID(s) != id {
			t.Errorf("CanonicalID(%q) = %q", s, CanonicalID(s))
		}
	}
	for _, s := range []string{"{" + id + "}", "urn:uuid:" + id, strings.ReplaceAll(id, "-", ""), id + " ", ""} {
		if CanonicalID(s) != "" {
			t.Errorf("CanonicalID(%q) accepted it", s)
		}
	}
	if got := NewID(); CanonicalID(got) != got || got[14] != '4' {
		t.Errorf("NewID() = %q, want a canonical version 4 id", got)
	}
}

// TestATypeIsOneRow: the name, and the refusal of a bidirectional override, come from the row of Types, so a new
// Type needs no other list: every type has its own name, and every text type (a string whose row is not Strict) refuses U+202E.
func TestATypeIsOneRow(t *testing.T) {
	t.Parallel()
	names := map[string]Type{}
	for ty := range TypeCount {
		name := Types[ty].Name
		if name == "" || ty.String() != name {
			t.Errorf("type %d: name %q, String %q", ty, name, ty.String())
		}
		if other, dup := names[name]; dup {
			t.Errorf("types %d and %d are both called %q", other, ty, name)
		}
		names[name] = ty
		isText := Types[ty].Schema["type"] == "string" && !Types[ty].Strict
		if got := Forbidden(ty, "a\u202eb"); isText != (got != "") {
			t.Errorf("%v: Forbidden says %q for U+202E, text is %v", ty, got, isText)
		}
	}
}

// TestADecimalIsExact: a Decimal is held to its precision and scale and compared as a number, not as text or a float.
func TestADecimalIsExact(t *testing.T) {
	t.Parallel()
	f := Field{Name: "p", Type: Decimal, Precision: 10, Scale: 2}
	for _, c := range []struct {
		in, canonical string
		ok            bool
	}{
		{"12.5", "12.50", true}, {"12.500", "12.50", true}, {"12", "12.00", true}, {"-0", "0.00", true},
		{"99999999.99", "99999999.99", true}, {"100000000.00", "100000000.00", false},
		{"12.505", "12.505", false}, {"0.01", "0.01", true}, {"-1.5", "-1.50", true},
	} {
		got := NormalizeValue(f, c.in)
		code, _ := Violation(f, got)
		if got != c.canonical || (code == "") != c.ok {
			t.Errorf("%q: canonical %q (want %q), fault %q (ok %v)", c.in, got, c.canonical, code, c.ok)
		}
	}
	for _, s := range []string{"", "1e2", ".5", "5.", "+1", "01", "1,5", " 1", "NaN", strings.Repeat("1", MaxDecimalText+1)} {
		if Types[Decimal].Check(s) {
			t.Errorf("%q is no decimal", s)
		}
	}
	// the longest value of the widest field: numeric(1000,1000) holds "-0." and 1,000 fraction digits
	wide := Field{Name: "w", Type: Decimal, Precision: MaxDecimalDigits, Scale: MaxDecimalDigits}
	long := "-0." + strings.Repeat("9", MaxDecimalDigits)
	if code, _ := Violation(wide, NormalizeValue(wide, long)); len(long) != MaxDecimalText || code != "" {
		t.Errorf("a %d-character decimal of numeric(1000,1000): fault %q, limit %d", len(long), code, MaxDecimalText)
	}
	// 0.1 + 0.2 and the like: a float64 cannot tell these apart; a Rat does
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.3", "0.30", 0}, {"9007199254740993", "9007199254740992", 1}, {"0.1000000000000000055511151231257827", "0.1", 1}, {"-1", "1", -1},
	} {
		if got := Compare(Decimal, c.a, c.b); got != c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestTheNetworkTypesAndDatesAreStrict(t *testing.T) {
	t.Parallel()
	for ty, c := range map[Type]struct{ good, bad []string }{
		IP:   {[]string{"10.0.0.1", "::1", "::ffff:1.2.3.4", "2001:DB8::1"}, []string{"10.0.0.1/8", "fe80::1%eth0", "1.2.3", "", "10.0.0.1 "}},
		CIDR: {[]string{"10.0.0.0/8", "2001:db8::/32", "0.0.0.0/0"}, []string{"10.0.0.1/8", "10.0.0.0", "10.0.0.0/33", "2001:db8::1/32"}},
		Date: {[]string{"2026-02-28", "2024-02-29", "0001-01-01", "9999-12-31"}, []string{"2026-02-29", "2026-2-28", "0000-01-01", "2026-02-28T00:00:00Z", "2026-02-28 ", "20260228"}},
	} {
		for _, s := range c.good {
			if !Types[ty].Check(s) {
				t.Errorf("%v: %q should be valid", ty, s)
			}
		}
		for _, s := range c.bad {
			if Types[ty].Check(s) {
				t.Errorf("%v: %q should be refused", ty, s)
			}
		}
	}
}

func TestDecisionParamValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		typ  string
		v    any
		want bool
	}{
		{"int", json.Number("-9223372036854775808"), true},
		{"int", json.Number("9223372036854775807"), true},
		{"int", json.Number("-9223372036854775809"), false},
		{"int", json.Number("9223372036854775808"), false},
		{"int", json.Number("1.0"), false},
		{"int", json.Number("+1"), false},
		{"int", json.Number("01"), false},
		{"decimal", json.Number("2.5"), true},
		{"decimal", json.Number("1e3"), true},
		{"decimal", json.Number("1e9999999"), false},
		{"decimal", json.Number(strings.Repeat("9", MaxDecimalText)), true},
		{"decimal", json.Number(strings.Repeat("9", MaxDecimalText+1)), false},
		{"decimal", json.Number("NaN"), false},
		{"decimal", "1", false}, {"decimal", true, false},
		{"bool", true, true}, {"bool", "true", false}, {"bool", json.Number("1"), false},
		{"string", "", true}, {"string", nil, false},
		{"date", "2024-02-29", true}, {"date", "2026-02-29", false},
		{"time", "2026-12-09T20:00:00Z", true}, {"time", "2026-12-09", false},
		{"id", "7c9e6679-7425-40de-944b-e07fc1f90ae7", true}, {"id", "", false},
		{"unrecognised", "x", false},
	} {
		if got := FitsParam(tc.typ, tc.v); got != tc.want {
			t.Errorf("FitsParam(%s, %.50v)=%t", tc.typ, tc.v, got)
		}
	}
}
