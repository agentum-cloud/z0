// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

// Unruled has a named move and no Policy: the case of a move on a resource nothing rules.
type Unruled struct{ Schema }

func (Unruled) Fields() []Field {
	return []Field{Enum("status").Values("new", "done").Default("new"), String("n").MaxLen(10).Optional()}
}
func (Unruled) Actions() []Action { return []Action{Act("finish").Sets("status", "done").From("new")} }

// withOpenRules opens core's two decision resources to every request: an allow-all table each, put beside the seeds the options before it
// gave (WithSeed concatenates) (S32: it was a Go rule that allowed every request of every resource; the app's own resources are opened by allowAllSeed).
func withOpenRules() Option {
	return func(c *config) {
		var ts []map[string]any
		for _, r := range []string{"decision", "decision_version"} {
			ts = append(ts, map[string]any{"name": "allow-" + r, "resource": r, "table": tableOf("[" + allowRow + "]")})
		}
		b, _ := json.Marshal(ts)
		WithSeed(b)(c)
	}
}

// coreClosed names core's own resources, which every app has and which are closed until a table of theirs is in force: the two decision
// resources and the seven flow resources.
const coreClosed = "decisions, decision_versions, flows, flow_versions, flow_runs, flow_steps, flow_waits, flow_scans, flow_tasks, approval_requests, approvals"

// coreNote is the start line of an app without WithRules whose own resources all have a rule: core's resources are closed
// until a table of theirs is in force.
const coreNote = "z0: closed, no rule: " + coreClosed + "\n  every request to them is refused; to open them write " +
	"a permission table for each (docs/policy.md, \"Closed by default\"; `<app> init --owner OWNER` puts the first tables in force)\n"

// serveNote is coreNote of a served app: serve runs the flow engine, a handler, so core's outbox_message resource is listed first of core's.
const serveNote = "z0: closed, no rule: outbox_messages, " + coreClosed + "\n  every request to them is refused; to open them write " +
	"a permission table for each (docs/policy.md, \"Closed by default\"; `<app> init --owner OWNER` puts the first tables in force)\n"

// TestAnAppWithNoRuleStartsClosedAndSaysHowToOpenIt: it starts (serve and mcp too), says on stderr which resources are closed and how
// to give them a rule, and nothing is refused at start any more.
func TestAnAppWithNoRuleStartsClosedAndSaysHowToOpenIt(t *testing.T) {
	t.Parallel()
	var e syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, Bare{}, Bare2{}), envOf(), &e, newConfig([]Option{pgStore(t, []Interface{Bare{}, Bare2{}})}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, want := range []string{"z0: closed, no rule: bares, bare2s, " + coreClosed + "\n", "permission table", "init --owner", "docs/policy.md"} {
		if got := e.String(); strings.Count(got, want) != 1 {
			t.Errorf("the start line lacks %q once: %q", want, got)
		}
	}
	if code, _, e := do(t, pgEnv(t, []Interface{Bare{}}), []Interface{Bare{}}, "ddl"); code != 0 {
		t.Errorf("ddl: exit %d: %s", code, e)
	}
}

// TestTheClosedNoteNamesWhatNoTableRules: an app is told at start, after the seed, every resource with no table in force; with no seed (no
// owner, no WithSeed) that is all of them, whatever their Go Policy.
func TestTheClosedNoteNamesWhatNoTableRules(t *testing.T) {
	t.Parallel()
	var e syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, Alpha{}, Bare{}), envOf(), &e, newConfig([]Option{pgStore(t, []Interface{Alpha{}, Bare{}})}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if want := "z0: closed, no rule: alphas, bares, " + coreClosed + "\n"; strings.Count(e.String(), want) != 1 {
		t.Errorf("the start line is not %q once: %q", want, e.String())
	}
}

// TestAnAppWithNoRuleOpensNothing: every road to a resource that nothing rules refuses, whatever the resource: REST (all operations), the
// batch (dry run or not), the named move, MCP and the explorer's data. A record cannot be made, so none is read either.
func TestAnAppWithNoRuleOpensNothing(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Bare{}, Unruled{}})
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	refused := func(what string, code int, body string) {
		t.Helper()
		if code != 403 && code != 404 || strings.Contains(body, `"id":"`) {
			t.Errorf("%s: %d %s, want a refusal", what, code, body)
		}
	}
	for _, plural := range []string{"bares", "unruleds"} {
		base := ts.URL + "/" + plural
		for _, c := range []struct{ method, path, body string }{
			{"GET", base, ""}, {"GET", base + "/" + id, ""}, {"POST", base, `{"n":"a"}`}, {"PUT", base + "/" + id, `{"n":"a"}`},
			{"PATCH", base + "/" + id, `{"n":"a"}`}, {"DELETE", base + "/" + id, ""}, {"POST", base + "/" + id + "/restore", ""},
		} {
			code, _, body := hdo(t, c.method, c.path, c.body, "If-Match", `"1"`)
			refused(c.method+" "+c.path, code, body)
		}
	}
	code, _, body := hdo(t, "PATCH", ts.URL+"/unruleds/"+id, `{"status":"done"}`, "If-Match", `"1"`)
	refused("the move finish", code, body)
	for _, dry := range []string{"true", "false"} {
		ops := `{"dry_run":` + dry + `,"operations":[{"resource":"bares","op":"create","body":{"n":"a"}},{"resource":"unruleds","op":"list"}]}`
		code, _, body = hdo(t, "POST", ts.URL+"/batch", ops)
		if code/100 == 2 && strings.Contains(body, `"status":20`) {
			t.Errorf("batch dry_run %s: %d %s", dry, code, body)
		}
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	for _, href := range []string{"/bares", "/unruleds", "/bares/" + id} {
		if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); !isErr && !strings.Contains(text, "forbidden") && strings.Contains(text, `"id":"`) {
			t.Errorf("mcp open %s: %s", href, text)
		}
	}
	text, isErr := tool(t, cs, "run", map[string]any{"href": "", "control": "batch", "input": map[string]any{"operations": []any{
		map[string]any{"resource": "bares", "op": "create", "body": map[string]any{"n": "a"}}}}})
	if !isErr && strings.Contains(text, `"status":201`) {
		t.Errorf("mcp batch: %s", text)
	}
	if text, isErr = tool(t, cs, "run", map[string]any{"href": "/bares", "control": "create", "input": map[string]any{"n": "a"}}); !isErr && strings.Contains(text, `"status":201`) {
		t.Errorf("mcp create: %s", text)
	}
	code, _, body = hdo(t, "GET", ts.URL+"/", "", "Accept", "application/vnd.z0+json")
	if code == 200 && strings.Contains(body, `"_controls":{"create"`) {
		t.Errorf("the entry offers a create on a closed app: %s", body)
	}
	if code, _, _ = hdo(t, "GET", ts.URL+"/bares", ""); code != 403 {
		t.Errorf("the list answers %d, want 403", code)
	}
}

// TestNoPublicRoadReachesAResourceWithNoRule: a resource with no table in force is closed, whichever way the app is built through the
// public API: the options that touch the auth and the public paths, alone and together. Each refuses a list, a create and a delete.
func TestNoPublicRoadReachesAResourceWithNoRule(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: tok, Kind: KindPerson, Audience: []string{"http://localhost"}, Scopes: []string{"bares:read", "bares:create", "bares:delete"}}, nil
	}
	roads := map[string][]Option{
		"no option":           nil,
		"auth":                {WithAuth("http://localhost", verify, "https://idp.test")},
		"a public path":       {plugPublic(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), "/ping")},
		"no explorer, no MCP": {WithoutExplorer(), WithoutMCP()},
	}
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	for name, opts := range roads {
		t.Run(name, func(t *testing.T) {
			_, ts := postgresApp(t, []Interface{Bare{}}, opts...)
			for _, c := range []struct{ method, path, body string }{
				{"GET", "/bares", ""}, {"POST", "/bares", `{"n":"a"}`}, {"DELETE", "/bares/" + id, ""},
			} {
				code, _, body := hdo(t, c.method, ts.URL+c.path, c.body, "Authorization", "Bearer ann", "If-Match", `"1"`)
				if code != 403 && code != 401 && code != 404 || strings.Contains(body, `"id":"`) {
					t.Errorf("%s %s: %d %s, want a refusal", c.method, c.path, code, body)
				}
			}
		})
	}
}

// TestAResourceWithoutARuleStaysClosedInAnAppWithOne: the runtime rule is unchanged: a resource with no rule answers 403.
func TestAResourceWithoutARuleStaysClosedInAnAppWithOne(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}, Bare{}}, allowTables(Order{})...)
	if code, _, body := hdo(t, "GET", ts.URL+"/bares", ""); code != 403 || !strings.Contains(body, "forbidden") {
		t.Errorf("a resource with no rule: %d %s", code, body)
	}
	if code, _, _ := hdo(t, "GET", ts.URL+"/orders", ""); code != 200 {
		t.Errorf("a resource with a rule: %d", code)
	}
}

// TestTheStartNamesTheClosedResources: an app with a rule on some resources prints one line naming those with none, once; nothing when
// every resource has a rule.
func TestTheStartNamesTheClosedResources(t *testing.T) {
	t.Parallel()
	start := func(opts []Option, schemas ...Interface) string {
		t.Helper()
		var e syncBuffer
		a, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), &e, newConfig(append(append([]Option(nil), opts...), pgStore(t, schemas, opts...))))
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
		return e.String()
	}
	if got := start(allowTables(Order{}), Order{}, Bare{}, Bare2{}); strings.Count(got, "z0: closed, no rule: bares, bare2s, "+coreClosed+"\n") != 1 || strings.Count(got, "closed") != 1 {
		t.Errorf("some without a rule: %q", got)
	}
	if got := start(allowTables(Order{}, Voucher{}), Order{}, Voucher{}); strings.Count(got, "z0: closed, no rule: "+coreClosed+"\n") != 1 || strings.Count(got, "closed") != 1 {
		t.Errorf("every resource has a rule: %q", got)
	}
}

// TestThePolicyPageQuotesTheStartTexts: the texts docs/policy-reference.md shows are the ones the start prints (the resource is the
// page's example), so a change of the text fails here until the page follows.
func TestThePolicyPageQuotesTheStartTexts(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("docs/policy-reference.md")
	if err != nil {
		t.Fatal(err)
	}
	stderr := func(schemas []Interface, opts ...Option) string {
		t.Helper()
		var e syncBuffer
		a, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), &e, newConfig(append(append([]Option(nil), opts...), pgStore(t, schemas, opts...))))
		if err != nil {
			return "z0: " + err.Error()
		}
		a.Close()
		return e.String()
	}
	for _, c := range []struct{ text, plural string }{
		{stderr([]Interface{Bare{}}), "invoices"},
		{stderr([]Interface{Order{}, Bare{}}, allowTables(Order{})...), "customers"},
	} {
		text := strings.TrimSpace(c.text)
		if c.plural != "" {
			text = strings.ReplaceAll(text, "bares", c.plural)
		}
		if !strings.Contains(string(page), text) {
			t.Errorf("docs/policy-reference.md lacks %q", text)
		}
	}
}

// A schema with a method of the Go rule surface (S32: the table of a resource is its one judge) does not start, and the fault names the
// resource and says to write a permission table.
type GoPolicy struct{ Schema }

func (GoPolicy) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (GoPolicy) Policy() func()  { return nil }

type GoPublic struct{ Schema }

func (GoPublic) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (GoPublic) Public() []Op    { return []Op{OpGet} }

type GoGuard struct{ Schema }

func (GoGuard) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (GoGuard) ReadGuard() bool { return true }

func TestASchemaWithAGoRuleMethodDoesNotStart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		schema           Interface
		resource, method string
	}{{GoPolicy{}, "go_policy", "Policy"}, {GoPublic{}, "go_public", "Public"}, {GoGuard{}, "go_guard", "ReadGuard"}} {
		_, err := pgNew(t, []Interface{c.schema})
		if err == nil || !strings.Contains(err.Error(), `resource "`+c.resource+`": `+c.method+`()`) || !strings.Contains(err.Error(), "write a permission table for "+c.resource) {
			t.Errorf("%s: %v", c.method, err)
		}
	}
}
