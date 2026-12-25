// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

// TestAPatternIsAnchoredAndWrongType (RT95): the whole value must match, and a value that does not is the existing wrong_type with the
// pattern in its detail; the schema carries the same anchored pattern.
func TestAPatternIsAnchoredAndWrongType(t *testing.T) {
	t.Parallel()
	f := Field{Name: "code", Type: String, Pattern: `[A-Z]{3}`}
	for v, ok := range map[string]bool{"ABC": true, "ABCD": false, "xABC": false, "abc": false, "": false, "ABC\n": false} {
		code, why := Violation(f, v)
		if ok && code != "" || !ok && (code != CodeWrongType || !strings.Contains(why, f.Pattern)) {
			t.Errorf("%q: %q %q, want ok=%v (wrong_type naming the pattern)", v, code, why, ok)
		}
	}
	if got := JSONSchema(f, false)["pattern"]; got != "^(?:[A-Z]{3})$" {
		t.Errorf("the schema pattern is %v, want the anchored form", got)
	}
	if _, has := JSONSchema(Field{Name: "x", Type: String}, false)["pattern"]; has {
		t.Error("a field with no Pattern has a pattern in its schema")
	}
}

// TestAPatternIsRefusedWhereItCannotHold: only on a text field, only an RE2 expression, never beside what z0 itself makes, and the
// Default and every Enum value must match it.
func TestAPatternIsRefusedWhereItCannotHold(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		f    Field
		want string
	}{
		"fine":            {Field{Name: "c", Type: String, Pattern: `[a-z]+`}, ""},
		"an Int":          {Field{Name: "c", Type: Int, Pattern: `[0-9]+`}, "for text fields"},
		"a bad regexp":    {Field{Name: "c", Type: String, Pattern: `(`}, "not an RE2 expression"},
		"a lookahead":     {Field{Name: "c", Type: String, Pattern: `(?=a)a`}, "not an RE2 expression"},
		"a bad Default":   {Field{Name: "c", Type: String, Pattern: `[a-z]+`, Default: "A1"}, "must match the pattern"},
		"a good Default":  {Field{Name: "c", Type: String, Pattern: `[a-z]+`, Default: "ab"}, ""},
		"a bad Enum":      {Field{Name: "c", Type: String, Pattern: `[a-z]+`, Enum: []string{"ab", "A"}}, "Enum value"},
		"a hint":          {Field{Name: "c", Type: String, Pattern: `[a-z]+`, Hint: "k", MaxLength: 4, Optional: true}, "hint field"},
		"a digest":        {Field{Name: "k", Type: String, Pattern: `[a-z]+`, Digest: true, DigestPrefix: "z0k_", Secret: true, Unique: true, Optional: true, MaxLength: DigestLen}, "Digest field"},
		"the group alone": {Field{Name: "c", Type: String, Pattern: `a|b`}, ""}, // anchored as a whole: ^(?:a|b)$
	} {
		err := c.f.validateRules()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want a fault with %q", name, err, c.want)
		}
	}
	f := Field{Name: "c", Type: String, Pattern: `a|b`}
	for v, ok := range map[string]bool{"a": true, "b": true, "ab": false, "ba": false} {
		if code, _ := Violation(f, v); ok != (code == "") {
			t.Errorf("a|b: %q gives %q", v, code)
		}
	}
}
