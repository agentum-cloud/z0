// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestAnAppWithNoPolicyIsRefusedAtStart: the text names the resources, gives the safe fix before the escape hatch, and the escape
// hatch says what it opens; exit 2 under run for serve and mcp, an error from New; ddl and migrate serve nothing and run.
func TestAnAppWithNoPolicyIsRefusedAtStart(t *testing.T) {
	_, err := New([]Interface{Bare{}, Bare2{}}, InMemory())
	if err == nil || exitCode(err) != 2 {
		t.Fatalf("New: %v", err)
	}
	text := err.Error()
	fix, hatch := strings.Index(text, "fix: give each resource a rule"), strings.Index(text, "only for a local experiment or a test: z0.WithUnsafeOpenAccess() opens EVERY record to EVERY caller; never deploy it")
	if !strings.Contains(text, "resources: bares, bare2s") || fix < 0 || hatch < 0 || fix > hatch || !strings.Contains(text, "docs/policy.md") || !strings.Contains(text, "else copy it from docs/policy.md") {
		t.Errorf("the text of the refusal: %q", text)
	}
	for _, cmd := range []string{"serve", "mcp"} {
		var o, e syncBuffer
		args := []string{cmd}
		if cmd == "serve" {
			args = nil
		}
		code := run(context.Background(), args, envOf("Z0_STORE", "memory"), strings.NewReader(""), &o, &e, []Interface{Bare{}})
		if code != 2 || !strings.Contains(e.String(), "no resource has a Policy") {
			t.Errorf("%s: exit %d: %q", cmd, code, e.String())
		}
	}
	if code, _, e := do(t, envOf("Z0_STORE", "memory"), []Interface{Bare{}}, "ddl"); code != 0 {
		t.Errorf("ddl: exit %d: %s", code, e)
	}
	if code, _, e := do(t, envOf("Z0_STORE", "memory"), []Interface{Bare{}}, "migrate"); strings.Contains(e, "no resource has a Policy") {
		t.Errorf("migrate refused (exit %d): %s", code, e)
	}
}

// TestWithUnsafeOpenAccessOpensAndWarnsOnce: the old open behaviour, the warning once, and a record made with no actor has no owner.
func TestWithUnsafeOpenAccessOpensAndWarnsOnce(t *testing.T) {
	var e syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, Bare{}), envOf("Z0_STORE", "memory"), &e, newConfig([]Option{InMemory(), WithUnsafeOpenAccess()}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if got := strings.Count(e.String(), "z0: warning: WithUnsafeOpenAccess: every record is open to every caller; never deploy it"); got != 1 {
		t.Errorf("the warning %d times: %q", got, e.String())
	}
	_, ts := memoryApp(t, []Interface{Bare{}}, WithUnsafeOpenAccess())
	if code, _, body := hdo(t, "POST", ts.URL+"/bares", `{"n":"a"}`); code != 201 || strings.Contains(body, `"created_by":"`) {
		t.Fatalf("create with no actor: %d %s", code, body)
	}
	if code, _, body := hdo(t, "GET", ts.URL+"/bares", ""); code != 200 || !strings.Contains(body, `"n":"a"`) {
		t.Errorf("list: %d %s", code, body)
	}
}

// TestWithUnsafeOpenAccessIsRefusedWithARuleOrWithAuth: with a Policy it names the resources with and without a rule (so nobody
// deletes the rules that exist); with WithAuth it names the fix.
func TestWithUnsafeOpenAccessIsRefusedWithARuleOrWithAuth(t *testing.T) {
	_, err := New([]Interface{Order{}, Bare{}}, InMemory(), WithUnsafeOpenAccess())
	if err == nil || exitCode(err) != 2 {
		t.Fatalf("with a rule: %v", err)
	}
	for _, want := range []string{"resources with a rule: orders", "resources without one: bares", "do not remove the others' rules"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("with a rule: no %q in %q", want, err)
		}
	}
	ok := func(context.Context, string) (Principal, error) { return Principal{}, nil }
	_, err = New([]Interface{Bare{}}, InMemory(), WithUnsafeOpenAccess(), WithAuth(authRes, ok, "https://idp.example.com"))
	if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), "z0.WithUnsafeOpenAccess() with WithAuth") || !strings.Contains(err.Error(), "resources: bares") {
		t.Errorf("with WithAuth: %v", err)
	}
}

// TestAResourceWithoutARuleStaysClosedInAnAppWithOne: the runtime rule is unchanged: a resource with no rule answers 403.
func TestAResourceWithoutARuleStaysClosedInAnAppWithOne(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Order{}, Bare{}})
	if code, _, body := hdo(t, "GET", ts.URL+"/bares", ""); code != 403 || !strings.Contains(body, "forbidden") {
		t.Errorf("a resource with no rule: %d %s", code, body)
	}
	if code, _, _ := hdo(t, "GET", ts.URL+"/orders", ""); code != 200 {
		t.Errorf("a resource with a rule: %d", code)
	}
}

// TestTheStartNamesTheClosedResources: an app with a rule on some resources prints one line naming those with none, once; nothing when
// every resource has a rule, and nothing from the switch on an app with no rule at all (its own warning is the line there).
func TestTheStartNamesTheClosedResources(t *testing.T) {
	start := func(opts []Option, schemas ...Interface) string {
		t.Helper()
		var e syncBuffer
		a, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf("Z0_STORE", "memory"), &e, newConfig(append([]Option{InMemory()}, opts...)))
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
		return e.String()
	}
	if got := start(nil, Order{}, Bare{}, Bare2{}); strings.Count(got, "z0: closed, no Policy: bares, bare2s\n") != 1 || strings.Count(got, "closed") != 1 {
		t.Errorf("some without a rule: %q", got)
	}
	if got := start(nil, Order{}, Voucher{}); strings.Contains(got, "closed") {
		t.Errorf("every resource has a rule: %q", got)
	}
	if got := start([]Option{WithUnsafeOpenAccess()}, Bare{}); strings.Contains(got, "closed") {
		t.Errorf("the switch on an app with no rule: %q", got)
	}
}

// TestThePolicyPageQuotesTheStartTexts: the texts docs/policy.md shows are the ones the start prints (the resource is the page's
// example), so a change of the text fails here until the page follows.
func TestThePolicyPageQuotesTheStartTexts(t *testing.T) {
	page, err := os.ReadFile("docs/policy.md")
	if err != nil {
		t.Fatal(err)
	}
	stderr := func(schemas []Interface, opts ...Option) string {
		t.Helper()
		var e syncBuffer
		a, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf("Z0_STORE", "memory"), &e, newConfig(append([]Option{InMemory()}, opts...)))
		if err != nil {
			return "z0: " + err.Error()
		}
		a.Close()
		return e.String()
	}
	for _, c := range []struct{ text, plural string }{
		{stderr([]Interface{Bare{}}), "invoices"},
		{stderr([]Interface{Bare{}}, WithUnsafeOpenAccess()), ""},
		{stderr([]Interface{Order{}, Bare{}}), "customers"},
	} {
		text := strings.TrimSpace(c.text)
		if c.plural != "" {
			text = strings.ReplaceAll(text, "bares", c.plural)
		}
		if !strings.Contains(string(page), text) {
			t.Errorf("docs/policy.md lacks %q", text)
		}
	}
}

// nilRule has a Policy that returns no rule: refused at start (it counts as no rule, never as an open one).
type nilRule struct{ Schema }

func (nilRule) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (nilRule) Policy() Rule    { return nil }

func TestAPolicyThatReturnsNoRuleIsRefused(t *testing.T) {
	if _, err := New([]Interface{nilRule{}}, InMemory()); err == nil || !strings.Contains(err.Error(), "Policy() returned no rule") {
		t.Errorf("%v", err)
	}
}
