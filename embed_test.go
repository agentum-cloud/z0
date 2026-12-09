// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"strings"
	"testing"
)

// ownerRule is the shape of the rule `z0 init` used to write: a type with a Policy method that resources embed.
type ownerRule struct{}

func (ownerRule) Policy() func() { return nil }

// Mine embeds the rule; MineOwn embeds it and declares its own.
type Mine struct {
	Schema
	ownerRule //nolint:unused // embedded for the Policy method it promotes
}

func (Mine) Fields() []Field { return []Field{String("n").MaxLen(10)} }

type MineOwn struct {
	Schema
	ownerRule //nolint:unused // embedded for the Policy method it promotes
}

func (MineOwn) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (MineOwn) Policy() func()  { return nil }

// TestAPromotedPolicyDoesNotStartEither: the start fault of a Policy method (S32) holds for one a resource embeds as for its own: the
// resource is named and told to write a permission table.
func TestAPromotedPolicyDoesNotStartEither(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{Mine{}, MineOwn{}} {
		_, err := resources([]Interface{s})
		name := snake(strings.TrimPrefix(fmt.Sprintf("%T", s), "z0."))
		if err == nil || !strings.Contains(err.Error(), `resource "`+name+`": Policy()`) || !strings.Contains(err.Error(), "write a permission table for "+name) {
			t.Errorf("%T: %v", s, err)
		}
	}
}

type mixA struct{}

func (mixA) Edges() []Edge  { return nil }
func (mixA) Plural() string { return "as" }

type mixB struct{}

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
func (ownOverTwoMixins) Edges() []Edge   { return nil }
func (ownOverTwoMixins) Plural() string  { return "owns" }

// Two embedded types that both have Edges or Plural leave the resource with none (Go selects neither): that is
// refused, not opened. One embedded type alone, or a method of the resource itself, still works.
func TestAnAmbiguousEmbeddedMethodIsRefused(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{twoMixins{}, nestedMixins{}} {
		_, err := resources([]Interface{s})
		if err == nil {
			t.Fatalf("%T: no error", s)
		}
		for _, m := range []string{"Edges", "Plural"} {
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
	if rs[0].Plural != "as" {
		t.Errorf("a single embedded mixin is found: %+v", rs[0])
	}
	rs, _ = resources([]Interface{ownOverTwoMixins{}})
	if rs[0].Plural != "owns" {
		t.Errorf("the resource's own method wins: %+v", rs[0])
	}
}

// A field of the resource with the name of a method hides the embedded one: refused with the same words, not opened.
type hiddenPlural struct {
	Schema
	mixA
	Plural int
}

func (hiddenPlural) Fields() []Field { return []Field{String("a")} }

func TestAFieldThatHidesAnEmbeddedMethodIsRefused(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{hiddenPlural{}})
	if err == nil || !strings.Contains(err.Error(), "Plural is hidden or ambiguous, embedded z0.mixA have it") {
		t.Errorf("%v", err)
	}
}

// The embedded fields are read only through reflection; this reads them once so that the linter sees them used.
var _ = []any{twoMixins{}.mixA, twoMixins{}.mixB, nestedMixins{}.holder, holder{}.mixA, holder{}.mixB, oneMixin{}.mixA, hiddenPlural{}.mixA, ownOverTwoMixins{}.mixA, ownOverTwoMixins{}.mixB}
