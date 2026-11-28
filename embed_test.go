// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"
)

func denyAll(context.Context, Reader, Request) (Decision, error) { return Deny(), nil }

type mixA struct{}

func (mixA) Policy() Rule   { return denyAll }
func (mixA) Edges() []Edge  { return nil }
func (mixA) Plural() string { return "as" }

type mixB struct{}

func (mixB) Policy() Rule   { return denyAll }
func (mixB) Edges() []Edge  { return nil }
func (mixB) Plural() string { return "bs" }

type twoMixins struct {
	Schema
	mixA
	mixB
}

func (twoMixins) Fields() []Field { return []Field{String("a")} }

type holder struct {
	mixA
	mixB
}

type nestedMixins struct {
	Schema
	holder
}

func (nestedMixins) Fields() []Field { return []Field{String("a")} }

type oneMixin struct {
	Schema
	mixA
}

func (oneMixin) Fields() []Field { return []Field{String("a")} }

type ownOverTwoMixins struct {
	Schema
	mixA
	mixB
}

func (ownOverTwoMixins) Fields() []Field { return []Field{String("a")} }
func (ownOverTwoMixins) Policy() Rule    { return denyAll }
func (ownOverTwoMixins) Edges() []Edge   { return nil }
func (ownOverTwoMixins) Plural() string  { return "owns" }

// Two embedded types that both have Policy, Edges or Plural leave the resource with none (Go selects neither): that is
// refused, not opened. One embedded type alone, or a method of the resource itself, still works.
func TestAnAmbiguousEmbeddedMethodIsRefused(t *testing.T) {
	for _, s := range []Interface{twoMixins{}, nestedMixins{}} {
		_, err := resources([]Interface{s})
		if err == nil {
			t.Fatalf("%T: no error", s)
		}
		for _, m := range []string{"Policy", "Edges", "Plural"} {
			if want := m + " is hidden or ambiguous, embedded z0.mixA and z0.mixB have it and Go selects none: define func ("; !strings.Contains(err.Error(), want) {
				t.Errorf("%T %s: %v", s, m, err)
			}
		}
	}
	for _, s := range []Interface{oneMixin{}, ownOverTwoMixins{}} {
		if _, err := resources([]Interface{s}); err != nil {
			t.Errorf("%T: %v", s, err)
		}
	}
	rs, _ := resources([]Interface{oneMixin{}})
	if rs[0].Policy == nil || rs[0].Plural != "as" {
		t.Errorf("a single embedded mixin is found: %+v", rs[0])
	}
	rs, _ = resources([]Interface{ownOverTwoMixins{}})
	if rs[0].Plural != "owns" {
		t.Errorf("the resource's own method wins: %+v", rs[0])
	}
}

// A field of the resource with the name of a method hides the embedded one: refused with the same words, not opened.
type hiddenPolicy struct {
	Schema
	mixA
	Policy int
}

func (hiddenPolicy) Fields() []Field { return []Field{String("a")} }

func TestAFieldThatHidesAnEmbeddedMethodIsRefused(t *testing.T) {
	_, err := resources([]Interface{hiddenPolicy{}})
	if err == nil || !strings.Contains(err.Error(), "Policy is hidden or ambiguous, embedded z0.mixA have it") {
		t.Errorf("%v", err)
	}
}

// The embedded fields are read only through reflection; this reads them once so that the linter sees them used.
var _ = []any{twoMixins{}.mixA, twoMixins{}.mixB, nestedMixins{}.holder, holder{}.mixA, holder{}.mixB, oneMixin{}.mixA, hiddenPolicy{}.mixA, ownOverTwoMixins{}.mixA, ownOverTwoMixins{}.mixB}
