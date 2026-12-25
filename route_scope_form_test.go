// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// A route behind the token that overrides no action needs the scope derived from its ID, "routes:<ID>" (rg3a-12, rg3a2-5): a token without it,
// checked or not ("openid profile" too), is refused as a row's missing scope is (403 insufficient_scope) and the handler does not run; z0.Scopes and the OpenAPI document list it.
func TestABearerRouteNeedsItsDerivedScope(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Add(1); _, _ = io.WriteString(w, "pong") })
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "none":
			p.CheckScopes, p.Scopes = true, []string{"mailbags:list"}
		case "with":
			p.CheckScopes, p.Scopes = true, []string{"routes:ping"}
		case "plain": // no name of the catalogue and no CheckScopes: judged by the rows alone, as any token of an IdP with its own names
		case "openid": // protocol scopes only (rg3a2-5)
			p.Scopes = []string{"openid", "profile"}
		default:
			return Principal{}, ErrInvalidToken
		}
		return p, nil
	}
	plugin := routedPlugin(
		Route{Method: "GET", Path: "/ping", ID: "ping", Summary: "ping", Handler: h},
		Route{Method: "GET", Path: "/hello", ID: "hello", Public: true, Handler: text("hello")},
		Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: h},
	)
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), plugin)
	for _, c := range []struct {
		tok  string
		code int
		want string
	}{{"none", 403, "insufficient_scope"}, {"with", 200, "pong"}, {"plain", 403, "insufficient_scope"}, {"openid", 403, "insufficient_scope"}} {
		code, body := send(t, "GET", ts.URL+"/ping", "", "", "Authorization", "Bearer "+c.tok)
		if code != c.code || !strings.Contains(body, c.want) || c.code == 403 && !strings.Contains(body, "routes:ping") {
			t.Errorf("token %s: %d %q, want %d with %q", c.tok, code, body, c.code, c.want)
		}
	}
	if ran.Load() != 1 {
		t.Errorf("the handler ran %d times, want 1 (a token without the scope, checked or not, never reaches it: a route has no table behind it)", ran.Load())
	}
	got, err := Scopes([]Interface{Mailbag{}}, plugin)
	if err != nil || !slices.Contains(got, "routes:ping") || slices.Contains(got, "routes:hello") || slices.Contains(got, "routes:seal_mailbag") {
		t.Errorf("Scopes lists %v (%v): want routes:ping, no scope of a public route or of an override", got, err)
	}
	code, doc := send(t, "GET", ts.URL+"/openapi.json", "", "", "Authorization", "Bearer with")
	var spec struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			SecuritySchemes map[string]struct {
				Description string `json:"description"`
			} `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(doc), &spec); code != 200 || err != nil {
		t.Fatalf("openapi: %d %v", code, err)
	}
	var op struct {
		Security []map[string][]string `json:"security"`
	}
	if err := json.Unmarshal(spec.Paths["/ping"]["get"], &op); err != nil {
		t.Fatal(err)
	}
	if sec := op.Security; len(sec) != 1 || !slices.Equal(sec[0]["bearer"], []string{"routes:ping"}) {
		t.Errorf("the operation states the security %v, want the bearer scope routes:ping", sec)
	}
	if !strings.Contains(spec.Components.SecuritySchemes["bearer"].Description, "routes:ping") {
		t.Error("the bearer scheme does not list routes:ping")
	}
}

// The scope of a route is a row of Operations, the one source: the row is marked Route, carries "routes:<ID>", and Scopes is the set of the
// Scope column (RT96 L2: no Scope field; the founding rule: one action, one operationId, one scope). A public route and an override have no row.
func TestARouteScopeIsARowOfOperations(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	plugin := routedPlugin(
		Route{Method: "GET", Path: "/ping", ID: "ping", Summary: "ping", Handler: h},
		Route{Method: "GET", Path: "/hello", ID: "hello", Public: true, Handler: h},
		Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: h},
	)
	schemas := []Interface{Mailbag{}}
	ops, err := Operations(schemas, plugin)
	if err != nil {
		t.Fatal(err)
	}
	var routes []Operation
	column := map[string]bool{}
	for _, o := range ops {
		if o.Route {
			routes = append(routes, o)
		}
		if o.Scope != "" {
			column[o.Scope] = true
		}
	}
	if len(routes) != 1 || routes[0].ID != "ping" || routes[0].Scope != "routes:ping" || routes[0].Method != "GET" || routes[0].Path != "/ping" || routes[0].Resource != "" {
		t.Errorf("the route rows are %+v, want one: GET /ping, ID ping, scope routes:ping, no resource", routes)
	}
	plain, err := Operations(schemas)
	if err != nil || slices.ContainsFunc(plain, func(o Operation) bool { return o.Route }) {
		t.Errorf("Operations without the plugin lists a route row (%v)", err)
	}
	scopes, err := Scopes(schemas, plugin)
	if err != nil {
		t.Fatal(err)
	}
	// Operations is of the schemas alone; core's outbox_message (an app has it with its handlers) adds its own scopes, which Scopes lists
	rs, err := newConfig(nil).resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.OnOutbox() {
			for _, s := range r.ScopeNames() {
				column[s] = true
			}
		}
	}
	got := map[string]bool{}
	for _, s := range scopes {
		got[s] = true
	}
	if !maps.Equal(got, column) {
		t.Errorf("Scopes %v is not the set of the Scope column %v", scopes, column)
	}
}

// A Form route's Body.Read decodes the form and runs the Check a JSON body gets (rg3a-8): the same 400 for a bad value, one answer for one
// declaration.
func TestAFormRouteReadsItsBodyAsAForm(t *testing.T) {
	t.Parallel()
	word := Body{String("word").MaxLen(5)}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec, ok := word.Read(w, r)
		if !ok {
			return
		}
		_, _ = io.WriteString(w, "word="+rec["word"].(string))
	})
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "POST", Path: "/form", ID: "form", Public: true, Form: true, Body: word, Handler: h},
		Route{Method: "POST", Path: "/json", ID: "json", Public: true, Body: word, Handler: h},
	))
	const form = "Content-Type"
	post := func(path, body, ct string) (int, string) { return send(t, "POST", ts.URL+path, body, "", form, ct) }
	const urlenc = "application/x-www-form-urlencoded"
	if c, b := post("/form", "word=abc", urlenc); c != 200 || b != "word=abc" {
		t.Errorf("a good form: %d %q", c, b)
	}
	jc, jb := post("/json", `{"word":"toolong"}`, "application/json")
	fc, fb := post("/form", "word=toolong", urlenc)
	if fc != 400 || jc != 400 || !strings.Contains(fb, "invalid_record") || fb != jb {
		t.Errorf("a bad value: form %d %q, JSON %d %q: want the same 400", fc, fb, jc, jb)
	}
	for _, c := range []struct {
		name, path, body, ct string
		code                 int
	}{
		{"a member twice", "/form", "word=a&word=b", urlenc, 400},
		{"a member missing", "/form", "", urlenc, 400},
		{"a member not declared", "/form", "word=a&other=b", urlenc, 400},
		{"JSON to a form route", "/form", `{"word":"abc"}`, "application/json", 415},
		{"a form to a JSON route", "/json", "word=abc", urlenc, 415},
		{"too large", "/form", "word=" + strings.Repeat("a", 10<<10), urlenc, 413},
	} {
		if code, _ := post(c.path, c.body, c.ct); code != c.code {
			t.Errorf("%s: %d, want %d", c.name, code, c.code)
		}
	}
	err := checkOf(routedPlugin(Route{Method: "POST", Path: "/n", ID: "n", Public: true, Form: true, Body: Body{Int("count")}, Handler: h}))
	if err == nil || !strings.Contains(err.Error(), "a form member is text") {
		t.Errorf("a number field of a form: %v", err)
	}
}
