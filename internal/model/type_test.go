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
	samples := map[Type]any{
		String: "a",
		Int:    json.Number("1"),
		Bool:   true,
		Time:   "2026-11-27T08:00:00Z",
		Email:  "a@example.com",
		Phone:  "+84901234567",
		URL:    "https://example.com",
		Domain: "example.com",
		Ref:    "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c",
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

// TestTheLimitsOfTheTextTypes: the schema and the check give the same longest value.
func TestTheLimitsOfTheTextTypes(t *testing.T) {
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
	if got := newID(); CanonicalID(got) != got || got[14] != '4' {
		t.Errorf("newID() = %q, want a canonical version 4 id", got)
	}
}

// TestATypeIsOneRow: the name, and the refusal of a bidirectional override, come from the row of Types, so a new
// Type needs no other list: every type has its own name, and every text type (a string that is not a Time) refuses U+202E.
func TestATypeIsOneRow(t *testing.T) {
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
		isText := Types[ty].Schema["type"] == "string" && ty != Time
		if got := Forbidden(ty, "a\u202eb"); isText != (got != "") {
			t.Errorf("%v: Forbidden says %q for U+202E, text is %v", ty, got, isText)
		}
	}
}
