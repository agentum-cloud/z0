// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// A Mailbag has the action seal, which a plugin that owns it through Only may serve by a Route (an override).
type Mailbag struct{ Schema }

func (Mailbag) Fields() []Field   { return []Field{String("label").MaxLen(20).Default("")} }
func (Mailbag) Actions() []Action { return []Action{Act("seal")} }

func init() { rowsOf[reflect.TypeOf(Mailbag{})] = "[" + allowRow + "]" }

// A Pinged declares the scope routes:ping, which is the scope of a route behind the token whose ID is ping (rg3a2-3).
type Pinged struct{ Schema }

func (Pinged) Fields() []Field  { return []Field{String("label").MaxLen(20).Default("")} }
func (Pinged) Scopes() []string { return []string{"routes:ping"} }

var sealOnly = []Need{{"mailbag", "seal"}}

// routedPlugin is the plugin "post", which owns the action seal of a mailbag, with the routes rs.
func routedPlugin(rs ...Route) Option {
	_, o := WithPlugin(Plugin{Name: "post", Handler: Handler{Only: sealOnly, Needs: sealOnly}, Routes: rs})
	return o
}

func text(s string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, s+" "+r.Method+" "+r.URL.Path) })
}

// checkOf is the start check of the options over the mailbags, with no store: the error New would refuse with.
func checkOf(opts ...Option) error {
	rs, err := resources([]Interface{Mailbag{}, Key{}, Pinged{}})
	if err != nil {
		return err
	}
	return newConfig(opts).check(rs)
}

func TestMountedRoutesAreTheDeclarations(t *testing.T) {
	t.Parallel()
	var sealed atomic.Int32
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "good": // the scopes of the route echo and of the override seal: a route behind the token needs its own
			p.Scopes = []string{"routes:echo", "mailbags:seal"}
			return p, nil
		case "noscope":
			p.CheckScopes, p.Scopes = true, []string{"mailbags:list"}
			return p, nil
		}
		return Principal{}, ErrInvalidToken
	}
	routes := []Route{
		{Method: "GET", Path: "/hello", ID: "hello", Summary: "say hello", Public: true, Handler: text("hello")},
		{Method: "GET", Path: "/assets/{file...}", ID: "get_asset", Summary: "an asset", Public: true, Handler: text("asset")},
		{Method: "POST", Path: "/echo", ID: "echo", Summary: "echo", Body: Body{String("word").MaxLen(5)}, Answer: Body{String("word")}, Handler: text("echo")},
		{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Summary: "seal it by the post", Status: 200, Answer: Body{Int("sealed")},
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { sealed.Add(1); _, _ = io.WriteString(w, `{"sealed":1}`) })},
	}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), routedPlugin(routes...))
	good := []string{"Authorization", "Bearer good"}
	for _, c := range []struct {
		method, path string
		code         int
		h            []string
		want         string
	}{
		{"GET", "/hello", 200, nil, "hello GET /hello"},
		{"HEAD", "/hello", 200, nil, ""},
		{"POST", "/hello", 405, nil, ""},
		{"GET", "/assets/app.js", 200, nil, "asset GET /assets/app.js"},
		{"GET", "/assets/a/b.js", 200, nil, "asset GET /assets/a/b.js"},
		{"GET", "/assets/", 401, nil, ""},
		{"GET", "/assets/a//b", 401, nil, ""},
		{"GET", "/assets", 401, nil, ""},
		{"POST", "/echo", 401, nil, ""},
		{"POST", "/echo", 200, good, "echo POST /echo"},
		{"GET", "/echo", 405, good, ""},
		{"POST", "/mailbags/p1/seal", 401, nil, ""},
		{"POST", "/mailbags/p1/seal", 403, []string{"Authorization", "Bearer noscope"}, ""},
		{"POST", "/mailbags/p1/seal", 400, append([]string{"Idempotency-Key", "k1"}, good...), ""},
		{"POST", "/mailbags/p1/seal", 200, good, `{"sealed":1}`},
	} {
		code, body := send(t, c.method, ts.URL+c.path, "", "", c.h...)
		if code != c.code || (c.want != "" && body != c.want) {
			t.Errorf("%s %s: %d %q, want %d %q", c.method, c.path, code, body, c.code, c.want)
		}
	}
	if sealed.Load() != 1 {
		t.Errorf("the override handler ran %d times, want once (the 403 and the 400 never reach it)", sealed.Load())
	}
	// the OpenAPI document states every route, under its ID, and the override in place of the action's operation
	code, doc := send(t, "GET", ts.URL+"/openapi.json", "", "", good...)
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(doc), &spec); code != 200 || err != nil {
		t.Fatalf("openapi: %d %v", code, err)
	}
	for _, r := range routes {
		p := strings.Replace(r.Path, "...}", "}", 1)
		var op struct {
			OperationID string `json:"operationId"`
			Summary     string `json:"summary"`
			Security    []any  `json:"security"`
		}
		raw, ok := spec.Paths[p][strings.ToLower(r.Method)]
		if err := json.Unmarshal(raw, &op); !ok || err != nil || op.OperationID != r.ID || op.Summary != r.Summary {
			t.Errorf("%s %s: the document has %+v, want ID %q and summary %q", r.Method, p, op, r.ID, r.Summary)
		}
		if r.Public && len(op.Security) != 0 || r.ID == "echo" && len(op.Security) != 1 {
			t.Errorf("%s: security %v", r.ID, op.Security)
		}
	}
}

// CrossOrigin is the operation's, method and path: a GET marked CrossOrigin opens the GET of its path, never the POST of the same path
// (a cross-origin POST is a 403, and the preflight of a POST is a 405), and the preflight of the GET is core's (204), never the handler's.
func TestCrossOriginIsKeyedByMethodAndPath(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "GET", Path: "/open", ID: "open_get", Public: true, CrossOrigin: true, Handler: text("get")},
		Route{Method: "POST", Path: "/open", ID: "open_post", Public: true, Handler: text("post")},
	))
	site := []string{"Origin", "https://evil.example.com", "Sec-Fetch-Site", "cross-site"}
	preflight := func(method string) []string {
		return append([]string{"Access-Control-Request-Method", method}, site...)
	}
	for _, c := range []struct {
		method string
		h      []string
		code   int
		want   string
	}{
		{"GET", site, 200, "get GET /open"},
		{"POST", site, 403, ""},
		{"POST", nil, 200, "post POST /open"},
		{"OPTIONS", preflight("GET"), 204, ""},
		{"OPTIONS", preflight("POST"), 405, ""},
	} {
		code, body := send(t, c.method, ts.URL+"/open", "", "", c.h...)
		if code != c.code || (c.want != "" && body != c.want) {
			t.Errorf("%s /open %v: %d %q, want %d %q", c.method, c.h, code, body, c.code, c.want)
		}
	}
}

func TestStartRefusesABadRoute(t *testing.T) {
	t.Parallel()
	ok := text("x")
	pub := func(id, p string) Route { return Route{Method: "GET", Path: p, ID: id, Public: true, Handler: ok} }
	cases := map[string]struct {
		routes []Route
		want   string
	}{
		"empty ID":               {[]Route{pub("", "/a")}, "the ID must be a lower case word"},
		"ill-formed ID":          {[]Route{pub("Bad-ID", "/a")}, "the ID must be a lower case word"},
		"ID twice":               {[]Route{pub("a", "/a"), pub("a", "/b")}, `route ID "a" is given twice`},
		"path twice":             {[]Route{pub("a", "/a"), pub("b", "/a")}, "route GET /a is given twice"},
		"core path":              {[]Route{pub("a", "/healthz")}, "not one a module may take"},
		"resource path":          {[]Route{pub("a", "/mailbags/x")}, "not one a module may take"},
		"brace":                  {[]Route{pub("a", "/a/{id}")}, "only an override of an action and a public GET tail"},
		"tail not GET":           {[]Route{{Method: "POST", Path: "/a/{f...}", ID: "a", Public: true, Handler: ok}}, "a public GET route"},
		"tail not public":        {[]Route{{Method: "GET", Path: "/a/{f...}", ID: "a", Handler: ok}}, "a public GET route"},
		"nil handler":            {[]Route{{Method: "GET", Path: "/a", ID: "a", Public: true}}, "the Handler is nil"},
		"bad method":             {[]Route{{Method: "TRACE", Path: "/a", ID: "a", Public: true, Handler: ok}}, "the Method must be"},
		"unknown Calls":          {[]Route{{Method: "POST", Path: "/a", ID: "a", Public: true, Handler: ok, Calls: []string{"nope"}}}, `Calls names "nope"`},
		"bearer Calls":           {[]Route{{Method: "GET", Path: "/a", ID: "a", Handler: ok, Calls: []string{"seal_mailbag"}}}, "overrides no action"},
		"authorization":          {[]Route{{Method: "POST", Path: "/a", ID: "a", Authorization: true, Handler: ok}}, "Authorization needs Public"},
		"bad body":               {[]Route{{Method: "POST", Path: "/a", ID: "a", Handler: ok, Body: Body{JSON("x")}}}, "a value of a bounded type"},
		"bad answer":             {[]Route{{Method: "POST", Path: "/a", ID: "a", Handler: ok, Answer: Body{String("x"), String("x")}}}, "Answer:"},
		"ID of batch":            {[]Route{pub("batch", "/a")}, "is another operation's"},
		"override ID wrong path": {[]Route{{Method: "POST", Path: "/mailbags/{id}/shut", ID: "seal_mailbag", Handler: ok}}, "an override has the method and the path of its row"},
		"override wrong method":  {[]Route{{Method: "PUT", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: ok}}, "an override has the method and the path of its row"},
		"override public":        {[]Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Public: true, Handler: ok}}, "an override is behind the token"},
		"digest move":            {[]Route{{Method: "POST", Path: "/keys/activate", ID: "activate_key", Handler: ok}}, "an override has the method and the path of its row"},
		"tail prefix brace":      {[]Route{pub("a", "/a/{b}/{c...}")}, "only an override of an action and a public GET tail"},
		"public and bearer":      {[]Route{{Method: "POST", Path: "/mix", ID: "mix_post", Public: true, Handler: ok}, {Method: "GET", Path: "/mix", ID: "mix_get", Handler: ok}}, "public or behind the token, never both"},
		"bearer under a tail":    {[]Route{pub("t", "/t/{f...}"), {Method: "GET", Path: "/t/in", ID: "t_in", Handler: ok}}, "public or behind the token, never both"},
		"scope of a resource":    {[]Route{{Method: "GET", Path: "/p", ID: "ping", Handler: ok}}, `the scope "routes:ping" is also the scope of an operation of a resource`},
		"nested tails":           {[]Route{pub("a", "/a/{f...}"), pub("b", "/a/b/{g...}")}, "a path has one owner"},
		"tails of one prefix":    {[]Route{pub("a", "/a/{f...}"), pub("b", "/a/{g...}")}, "a path has one owner"},
	}
	for name, c := range cases {
		err := checkOf(routedPlugin(c.routes...))
		if err == nil || !strings.Contains(err.Error(), c.want) || exitCode(err) != 2 {
			t.Errorf("%s: %v (exit %d), want a setup error with %q", name, err, exitCode(err), c.want)
		}
	}
	// an override of an action the plugin does not own through Only
	_, other := WithPlugin(Plugin{Name: "other", Routes: []Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: ok}}})
	if err := checkOf(other); err == nil || !strings.Contains(err.Error(), "not in the Only of the plugin's Handler") {
		t.Errorf("an override without Only: %v", err)
	}
	// a legacy Public, PublicPaths or CrossOrigin path is a public path too: a bearer route may not share it
	for name, p := range map[string]Plugin{
		"legacy public":     {Name: "old", Public: ok, PublicPaths: []string{"/dup"}, Routes: []Route{{Method: "GET", Path: "/dup", ID: "dup_get", Handler: ok}}},
		"legacy cross":      {Name: "old", CrossOrigin: []string{"/dup"}, Routes: []Route{{Method: "GET", Path: "/dup", ID: "dup_get", Handler: ok}}},
		"public with route": {Name: "old", Public: ok, PublicPaths: []string{"/dup"}, Routes: []Route{{Method: "POST", Path: "/dup", ID: "dup_post", Public: true, Handler: ok}}},
	} {
		_, o := WithPlugin(p)
		err := checkOf(o)
		if want := name != "public with route"; want != (err != nil && strings.Contains(err.Error(), "public or behind the token, never both")) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a route that serves the action's row rightly is no fault
	if err := checkOf(routedPlugin(Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: ok})); err != nil {
		t.Errorf("a right override: %v", err)
	}
}

// MCP refuses the action an override serves (rg3a-10): the document of the record has no control for it, and the handler does not run.
func TestMCPRefusesAnOverriddenAction(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Add(1); _, _ = io.WriteString(w, `{}`) })
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: h}))
	code, body := send(t, "POST", ts.URL+"/mailbags", `{"label":"x"}`, "")
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
		t.Fatalf("create: %d %s", code, body)
	}
	text, isErr := tool(t, mcpSession(t, ts.URL+"/mcp"), "run", map[string]any{"href": "/mailbags/" + rec.ID, "control": "seal"})
	if !isErr || ran.Load() != 0 {
		t.Errorf("the seal by MCP: error %v, handler ran %d times, %s", isErr, ran.Load(), text)
	}
}

// echoAuth answers the label and the Authorization header the handler was given.
func echoAuth(label string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, label+" auth="+r.Header.Get("Authorization"))
	})
}

func tokenVerifier(_ context.Context, tok string) (Principal, error) {
	if tok == "good" {
		return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}, Scopes: []string{"routes:me"}}, nil // a route behind the token needs its scope
	}
	return Principal{}, ErrInvalidToken
}

// Authorization is the operation's, method and path: a POST that sees the header gives it to no other method of its path (rg3a-1).
func TestAuthorizationIsKeyedByMethodAndPath(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", tokenVerifier, "https://idp.example.com"), routedPlugin(
		Route{Method: "POST", Path: "/tok", ID: "tok_post", Public: true, Authorization: true, Handler: echoAuth("post")},
		Route{Method: "GET", Path: "/tok", ID: "tok_get", Public: true, Handler: echoAuth("get")},
	))
	secret := []string{"Authorization", "Bearer secret-of-client"}
	for _, c := range []struct{ method, want string }{
		{"POST", "post auth=Bearer secret-of-client"},
		{"GET", "get auth="},
		{"HEAD", ""},
	} {
		if code, body := send(t, c.method, ts.URL+"/tok", "", "", secret...); code != 200 || body != c.want {
			t.Errorf("%s /tok: %d %q, want %q", c.method, code, body, c.want)
		}
	}
}

// A route behind the token is never served to a visitor of WithAnonymous: a 401 whatever the method, and the handler does not run (rg3a-2).
func TestAVisitorIsAskedForATokenAtABearerRoute(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Add(1); _, _ = io.WriteString(w, "me") })
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", tokenVerifier, "https://idp.example.com"), WithAnonymous(),
		routedPlugin(Route{Method: "GET", Path: "/me", ID: "me", Handler: h}))
	for _, c := range []struct {
		method string
		h      []string
		code   int
	}{
		{"GET", nil, 401}, {"POST", nil, 401}, {"GET", []string{"Authorization", "Bearer good"}, 200}, {"POST", []string{"Authorization", "Bearer good"}, 405},
	} {
		if code, _ := send(t, c.method, ts.URL+"/me", "", "", c.h...); code != c.code {
			t.Errorf("%s /me %v: %d, want %d", c.method, c.h, code, c.code)
		}
	}
	if ran.Load() != 1 {
		t.Errorf("the handler ran %d times, want once (the visitor never reaches it)", ran.Load())
	}
}

// The text of a refusal does not depend on the order of the options or of the routes.
func TestARouteRefusalIsTheSameInAnyOrder(t *testing.T) {
	t.Parallel()
	ok := text("x")
	_, a := WithPlugin(Plugin{Name: "a", Routes: []Route{{Method: "GET", Path: "/x", ID: "dup", Public: true, Handler: ok}, {Method: "GET", Path: "/healthz", ID: "h", Public: true, Handler: ok}}})
	_, b := WithPlugin(Plugin{Name: "b", Routes: []Route{{Method: "GET", Path: "/x", ID: "dup", Public: true, Handler: ok}}})
	e1, e2 := checkOf(a, b), checkOf(b, a)
	if e1 == nil || e2 == nil || e1.Error() != e2.Error() {
		t.Errorf("the order of the options changes the text:\n%v\n%v", e1, e2)
	}
}

// A route whose ID is the operationId of a Digest move (the activate of a key) is no new operation: the start says so.
func TestADigestMoveIDCollidesWithARoute(t *testing.T) {
	t.Parallel()
	err := checkOf(routedPlugin(Route{Method: "POST", Path: "/activate", ID: "activate_key", Public: true, Handler: text("x")}))
	if err == nil || !strings.Contains(err.Error(), `"activate_key"`) && !strings.Contains(err.Error(), "ID activate_key") {
		t.Errorf("a route with the ID of a Digest move: %v", err)
	}
}
