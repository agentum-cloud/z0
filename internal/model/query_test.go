// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"testing"
)

// A cursor is valid only for the same filters, and its digest is made of text, not of the Go values behind it: the
// digests below are pinned, so a digest that began to hash the number of a Type (a new type before another would then
// kill the cursors in flight), a Go field name or any other text that moves with the code changes one of them.
func TestFilterDigestIsStableText(t *testing.T) {
	json1 := []Filter{{Field: "status", Type: String, Op: Eq, Value: "open"}}
	two := []Filter{{Field: "total", Type: Int, Op: Gte, Value: json.Number("10")}, {Field: "owner_id", Type: Ref, Op: In, Value: []any{"a", "b"}}}
	for name, c := range map[string]struct {
		fs   []Filter
		want string
	}{
		"none":     {nil, ""},
		"one":      {json1, "xwIRQDhoXecWCdtG"},
		"two":      {two, "R_cFZdsrggommwZB"},
		"reversed": {[]Filter{two[1], two[0]}, "5UPRCaESDKd8L_nW"},
	} {
		if got := FilterDigest(c.fs); got != c.want {
			t.Errorf("%s: FilterDigest = %q, want %q", name, got, c.want)
		}
	}
	if FilterDigest(json1) == FilterDigest([]Filter{{Field: "status", Type: String, Op: Eq, Value: "closed"}}) {
		t.Error("another value has the same digest")
	}
	seen := map[string]Type{}
	for ty, info := range Types {
		if o, dup := seen[info.Name]; dup {
			t.Errorf("types %d and %d are both called %q: the digest cannot tell them apart", o, ty, info.Name)
		}
		seen[info.Name] = ty
	}
}

// A cursor of one list is refused by another filter, and is the same cursor wherever the Type constants stand.
func TestCursorRefusesAnotherFilter(t *testing.T) {
	fs := []Filter{{Field: "status", Type: String, Op: Eq, Value: "open"}}
	last := Record{"n": json.Number("5"), "id": "11111111-1111-4111-8111-111111111111"}
	c := EncodeCursor("n", false, fs, last)
	if _, err := DecodeCursor(c, "n", Int, false, fs); err != nil {
		t.Fatalf("same filters: %v", err)
	}
	other := []Filter{{Field: "status", Type: String, Op: Eq, Value: "closed"}}
	if _, err := DecodeCursor(c, "n", Int, false, other); err == nil {
		t.Error("a cursor of another filter was accepted")
	}
}

// ?n=-0 and ?n=0 are one filter, so one cursor digest.
func TestParamValueWritesAnIntAsItsNumber(t *testing.T) {
	a, okA := ParamValue(Int, "-0")
	b, okB := ParamValue(Int, "0")
	if !okA || !okB || a != b {
		t.Fatalf("ParamValue(-0) = %v %v, ParamValue(0) = %v %v", a, okA, b, okB)
	}
	if FilterDigest([]Filter{{Field: "n", Type: Int, Op: Eq, Value: a}}) != FilterDigest([]Filter{{Field: "n", Type: Int, Op: Eq, Value: b}}) {
		t.Error("-0 and 0 have two digests")
	}
	if _, ok := ParamValue(Int, "1e0"); ok {
		t.Error("1e0 is no Int")
	}
}
