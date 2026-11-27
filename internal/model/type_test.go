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
	}
	if len(Types) != int(TypeCount) {
		t.Errorf("%d entries in types for %d constants", len(Types), TypeCount)
	}
	for ty := Type(0); ty < TypeCount; ty++ {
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
