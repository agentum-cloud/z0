// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"
)

// Every fault comes back, one resource's after another's, each saying where it is.
func TestValidateAllReturnsEveryProblem(t *testing.T) {
	t.Parallel()
	bigMin := int64(5)
	rs := []Resource{
		{Name: "a", Plural: "as", Fields: []Field{{Name: "x", Type: String, Min: &bigMin}, {Name: "x", Type: String}, {Name: "id", Type: String}}},
		{Name: "b", Plural: "bs", Fields: []Field{{Name: "Y", Type: String}}},
	}
	ps := Problems(ValidateAll(rs))
	want := [][2]string{{"a", "x"}, {"a", "x"}, {"a", "id"}, {"b", "Y"}}
	if len(ps) != len(want) {
		t.Fatalf("%d problems: %v", len(ps), ValidateAll(rs))
	}
	for i, w := range want {
		if ps[i].Resource != w[0] || ps[i].Field != w[1] {
			t.Errorf("problem %d: %q %q, want %v", i, ps[i].Resource, ps[i].Field, w)
		}
	}
	if len(Problems(rs[0].Validate())) != 3 || Problems(nil) != nil {
		t.Errorf("Validate: %v", rs[0].Validate())
	}
}

// A fault wrapped with %w is still found.
func TestProblemsFindsAWrappedProblem(t *testing.T) {
	t.Parallel()
	p := bad("a", "x", "boom")
	if ps := Problems(fmt.Errorf("while checking: %w", p)); len(ps) != 1 || ps[0] != p {
		t.Errorf("Problems of a wrapped problem: %v", ps)
	}
}
