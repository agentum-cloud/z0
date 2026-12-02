// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// ownerRule is the shape of the rule `z0 init` writes: a type with a Policy method that resources embed.
type ownerRule struct{}

func (ownerRule) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "" {
			return Deny(), nil
		}
		return Allow(Eq("created_by", req.Actor)), nil
	}
}

// Mine embeds the rule; MineOwn embeds it and declares its own, which must win by Go's method set.
type Mine struct {
	Schema
	ownerRule
}

func (Mine) Fields() []Field { return []Field{String("n").MaxLen(10)} }

type MineOwn struct {
	Schema
	ownerRule
}

func (MineOwn) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (MineOwn) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Deny(), nil }
}

// TestAPromotedPolicyIsTheRuleAndAnOwnMethodWins: an app of embedded-rule resources starts without the open switch and enforces the
// embedded rule (owner only: another user's record answers 404), and a resource's own Policy wins over the embedded one.
func TestAPromotedPolicyIsTheRuleAndAnOwnMethodWins(t *testing.T) {
	actor := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a := r.Header.Get("X-Actor"); a != "" {
				r = r.WithContext(WithActor(r.Context(), a))
			}
			next.ServeHTTP(w, r)
		})
	}
	_, ts := memoryApp(t, []Interface{Mine{}, MineOwn{ownerRule: ownerRule{}}}, WithMiddleware(actor))
	alice, bob := []string{"X-Actor", "alice"}, []string{"X-Actor", "bob"}
	code, _, body := hdo(t, "POST", ts.URL+"/mines", `{"n":"a"}`, alice...)
	var made struct{ ID string }
	if err := json.Unmarshal([]byte(body), &made); code != 201 || err != nil || made.ID == "" {
		t.Fatalf("alice creates: %d %s", code, body)
	}
	for _, c := range []struct {
		who  []string
		want int
	}{{alice, 200}, {bob, 404}} {
		if got, _, b := hdo(t, "GET", ts.URL+"/mines/"+made.ID, "", c.who...); got != c.want {
			t.Errorf("%v reads: %d %s, want %d", c.who, got, b, c.want)
		}
	}
	if code, _, body := hdo(t, "GET", ts.URL+"/mines", "", bob...); code != 200 || strings.Contains(body, made.ID) {
		t.Errorf("bob lists: %d %s", code, body)
	}
	if code, _, _ := hdo(t, "GET", ts.URL+"/mines", ""); code != 403 {
		t.Errorf("no user: %d, want the embedded rule's deny", code)
	}
	if code, _, body := hdo(t, "GET", ts.URL+"/mine_owns", "", alice...); code != 403 {
		t.Errorf("an own Policy must win over the embedded one: %d %s", code, body)
	}
}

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
