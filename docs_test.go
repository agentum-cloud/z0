// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// authFragment is what a module with a login and a token route would describe.
const authFragment = `{
 "tags": [{"name": "auth", "description": "get a token"}],
 "paths": {
  "/auth/login": {"post": {"operationId": "login", "tags": ["auth"],
    "requestBody": {"required": true, "content": {"application/json": {"schema": {"$ref": "#/components/schemas/login_request"}}}},
    "responses": {"200": {"description": "a token", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/token"}}}},
                  "default": {"description": "an error", "content": {"application/problem+json": {"schema": {"$ref": "#/components/schemas/problem"}}}}}}},
  "/auth/token": {"post": {"operationId": "token", "security": [], "responses": {"200": {"description": "a token"}}}}
 },
 "components": {"schemas": {
  "login_request": {"type": "object", "required": ["email"], "properties": {"email": {"type": "string"}}},
  "token": {"type": "object", "properties": {"access_token": {"type": "string"}}}}}
}`

func docsOf(t *testing.T, opts ...Option) map[string]any {
	t.Helper()
	_, ts := memoryApp(t, []Interface{Order{}}, opts...)
	code, body := send(t, "GET", ts.URL+"/openapi.json", "", "", "Authorization", "Bearer x")
	if code != 200 {
		t.Fatalf("/openapi.json: %d %s", code, body)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func verifyAny(context.Context, string) (Principal, error) {
	return Principal{Actor: "u", Audience: []string{"http://127.0.0.1"}}, nil
}

// The document holds the public routes, each saying it needs no token even though the document says every operation does; every $ref
// resolves; the other paths are as they were.
func TestWithDocsMergesTheRoutes(t *testing.T) {
	t.Parallel()
	h := http.NotFoundHandler()
	doc := docsOf(t, WithAuth("http://127.0.0.1", verifyAny, "https://idp.example.com"), WithPublic(h, "/auth/login", "/auth/token"), WithDocs([]byte(authFragment)))
	paths := doc["paths"].(map[string]any)
	if _, ok := paths["/orders"]; !ok {
		t.Fatal("the resource path is gone")
	}
	if g, w := len(doc["security"].([]any)), 1; g != w {
		t.Errorf("the global requirement: %d entries", g)
	}
	for p, m := range map[string]string{"/auth/login": "post", "/auth/token": "post"} {
		op, ok := paths[p].(map[string]any)[m].(map[string]any)
		if !ok {
			t.Fatalf("%s %s is not in the document", m, p)
		}
		if sec, ok := op["security"].([]any); !ok || len(sec) != 0 {
			t.Errorf("%s %s: security %v, want [] (the route must not inherit the bearer requirement)", m, p, op["security"])
		}
		if _, ok := op["responses"]; !ok {
			t.Errorf("%s %s has no responses", m, p)
		}
	}
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	for _, n := range []string{"login_request", "token", "problem", "order", "order_create"} {
		if _, ok := schemas[n]; !ok {
			t.Errorf("schema %s is missing", n)
		}
	}
	if tags := doc["tags"].([]any); len(tags) != 1 || tags[0].(map[string]any)["name"] != "auth" {
		t.Errorf("tags %v", tags)
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				if s, ok := e.(string); ok && k == "$ref" {
					var at any = doc
					for _, seg := range strings.Split(strings.TrimPrefix(s, "#/"), "/") {
						at, _ = at.(map[string]any)[seg]
					}
					if at == nil {
						t.Errorf("$ref %q does not resolve", s)
					}
				}
				walk(e)
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(doc)
	// The entry is not changed by it (the MCP server is not given the fragment at all).
	_, ts := memoryApp(t, []Interface{Order{}}, WithPublic(h, "/auth/login", "/auth/token"), WithDocs([]byte(authFragment)))
	_, plain := memoryApp(t, []Interface{Order{}}, WithPublic(h, "/auth/login", "/auth/token"))
	if _, a := sendAccept(t, ts.URL+"/", "application/vnd.z0+json"); true {
		if _, b := sendAccept(t, plain.URL+"/", "application/vnd.z0+json"); a != b {
			t.Errorf("the entry changed:\n%s\n%s", a, b)
		}
	}
}

func sendAccept(t *testing.T, url, accept string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Accept", accept)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// Without bearer or without a fragment nothing else moves, and a route that omits security gets the empty one.
func TestWithDocsDefaultsSecurity(t *testing.T) {
	t.Parallel()
	frag := `{"paths": {"/hello": {"summary": "s", "description": "d", "x-a": 1, "parameters": [], "servers": [], "get": {"responses": {"200": {"description": "hi"}}}, "delete": {"responses": {"204": {"description": "gone"}}}}}}`
	doc := docsOf(t, WithPublic(http.NotFoundHandler(), "/hello"), WithDocs([]byte(frag)))
	for _, m := range []string{"get", "delete"} {
		op := doc["paths"].(map[string]any)["/hello"].(map[string]any)[m].(map[string]any)
		if sec, ok := op["security"].([]any); !ok || len(sec) != 0 {
			t.Errorf("%s: security %v", m, op["security"])
		}
	}
	if _, ok := doc["tags"]; ok {
		t.Error("tags with no fragment tags")
	}
}

// A route of the module that is behind the token: every operation states the bearer security. It keeps it; in an app
// with no token the document states none.
func TestWithDocsDescribesAProtectedRoute(t *testing.T) {
	t.Parallel()
	frag := WithDocs([]byte(`{"paths": {"/orders/{id}/price": {"post": {"security": [{"bearer": []}], "responses": {"200": {"description": "x"}}}}}}`))
	op := func(opts ...Option) map[string]any {
		return docsOf(t, opts...)["paths"].(map[string]any)["/orders/{id}/price"].(map[string]any)["post"].(map[string]any)
	}
	with := op(WithAuth("http://127.0.0.1", verifyAny, "https://idp.example.com"), frag)
	if got, _ := json.Marshal(with["security"]); string(got) != `[{"bearer":[]}]` {
		t.Errorf("with a token: %v", with)
	}
	if sec, ok := op(frag)["security"].([]any); !ok || len(sec) != 0 {
		t.Errorf("with no token: security %v", sec)
	}
	half := WithDocs([]byte(`{"paths": {"/x": {"get": {"security": [{"bearer": []}], "responses": {}}, "post": {"responses": {}}}}}`))
	if _, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), InMemory(), half)...); err == nil || !strings.Contains(err.Error(), `"/x" is not a path given to WithPublic`) {
		t.Errorf("one operation without the requirement: %v", err)
	}
}

// Every refusal names its offender, comes from New and from serve and mcp with exit 2, and says the same on every run.
func TestWithDocsRefusesWhatIsNotRight(t *testing.T) {
	t.Parallel()
	pub := WithPublic(http.NotFoundHandler(), "/auth/login", "/other")
	frag := func(s string) Option { return WithDocs([]byte(s)) }
	op := `{"post": {"security": [], "responses": {"200": {"description": "x"}}}}`
	for name, c := range map[string]struct {
		opts []Option
		want string
	}{
		"not json":         {[]Option{pub, frag(`{`)}, "not a JSON object"},
		"not an object":    {[]Option{pub, frag(`[]`)}, "not a JSON object"},
		"other member":     {[]Option{pub, frag(`{"info": {}}`)}, `member "info"`},
		"other component":  {[]Option{pub, frag(`{"components": {"responses": {}}}`)}, "components.responses"},
		"no public":        {[]Option{frag(`{"paths": {"/auth/login": ` + op + `}}`)}, `"/auth/login" is not a path given to WithPublic`},
		"not that public":  {[]Option{pub, frag(`{"paths": {"/auth/other": ` + op + `}}`)}, `"/auth/other" is not a path given to WithPublic`},
		"resource path":    {[]Option{pub, frag(`{"paths": {"/orders": ` + op + `}}`)}, `"/orders" is not a path given to WithPublic`},
		"builtin path":     {[]Option{pub, frag(`{"paths": {"/batch": ` + op + `}}`)}, `"/batch" is not a path given to WithPublic`},
		"path twice":       {[]Option{pub, frag(`{"paths": {"/other": ` + op + `}}`), frag(`{"paths": {"/other": ` + op + `}}`)}, `path "/other" is a path of z0 or is given twice`},
		"schema of z0":     {[]Option{pub, frag(`{"components": {"schemas": {"order_create": {}}}}`)}, `schema "order_create" is a schema of z0`},
		"problem schema":   {[]Option{pub, frag(`{"components": {"schemas": {"problem": {}}}}`)}, `schema "problem"`},
		"schema twice":     {[]Option{pub, frag(`{"components": {"schemas": {"t": {}}}}`), frag(`{"components": {"schemas": {"t": {}}}}`)}, `schema "t" is a schema of z0 or is given twice`},
		"dangling ref":     {[]Option{pub, frag(`{"paths": {"/other": {"post": {"security": [], "responses": {"200": {"description": "x", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/nope"}}}}}}}}}`)}, `$ref "#/components/schemas/nope"`},
		"other ref":        {[]Option{pub, frag(`{"components": {"schemas": {"t": {"$ref": "#/components/responses/x"}}}}`)}, `$ref "#/components/responses/x"`},
		"security":         {[]Option{pub, frag(`{"paths": {"/other": {"post": {"security": [{"bearer": []}], "responses": {"200": {"description": "x"}}}}}}`)}, `states a security requirement`},
		"tag twice":        {[]Option{pub, frag(`{"tags": [{"name": "a"}, {"name": "a"}]}`)}, `tag "a" is given twice`},
		"tag no name":      {[]Option{pub, frag(`{"tags": [{}]}`)}, "a tag has no name"},
		"ref in an array":  {[]Option{pub, frag(`{"components": {"schemas": {"t": {"allOf": [{"$ref": "#/components/schemas/nope"}]}}}}`)}, `$ref "#/components/schemas/nope"`},
		"external ref":     {[]Option{pub, frag(`{"components": {"schemas": {"t": {"$ref": "http://x/y.json"}}}}`)}, `$ref "http://x/y.json"`},
		"ref not a string": {[]Option{pub, frag(`{"components": {"schemas": {"t": {"$ref": 5}}}}`)}, "a $ref is not a string"},
		"escaped ref":      {[]Option{pub, frag(`{"components": {"schemas": {"a~1b": {}, "t": {"$ref": "#/components/schemas/a~1b"}}}}`)}, `schema name "a~1b"`},
		"upper case GET":   {[]Option{pub, frag(`{"paths": {"/other": {"GET": {"responses": {}}}}}`)}, `member "GET"`},
		"query member":     {[]Option{pub, frag(`{"paths": {"/other": {"query": {"responses": {}}}}}`)}, `member "query"`},
		"path item ref":    {[]Option{pub, frag(`{"paths": {"/other": {"$ref": "#/components/schemas/problem"}}}`)}, `member "$ref"`},
		"too deep":         {[]Option{pub, frag(strings.Repeat(`{"a":`, 20000) + "1" + strings.Repeat("}", 20000))}, "too deeply nested"},
		"operation is not": {[]Option{pub, frag(`{"paths": {"/other": {"post": 3}}}`)}, `post "/other" is not an operation`},
	} {
		_, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), append([]Option{InMemory()}, c.opts...)...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "WithDocs") || exitCode(err) != 2 {
			t.Errorf("%s: New: %v, want %q and exit 2", name, err, c.want)
		}
		for _, cmd := range []string{"serve", "mcp"} {
			var e syncBuffer
			if code := run(context.Background(), []string{cmd}, envOf("Z0_STORE", "memory"), strings.NewReader(""), io.Discard, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), c.opts...)...); code != 2 {
				t.Errorf("%s: %s exits %d: %s", name, cmd, code, e.String())
			}
		}
	}
}

// Several faults are all reported, in the same text on every run and in whatever order the options come.
func TestWithDocsRefusalTextIsStableAndOrderFree(t *testing.T) {
	t.Parallel()
	pub := WithPublic(http.NotFoundHandler(), "/a", "/b")
	f1 := WithDocs([]byte(`{"paths": {"/zz": {}, "/yy": {}, "/a": {}}, "components": {"schemas": {"order": {}, "problem": {}, "z0_document": {}, "x": {"$ref": "#/components/schemas/q"}}}}`))
	f2 := WithDocs([]byte(`{"paths": {"/b": {}, "/ww": {}}, "components": {"schemas": {"order_patch": {}, "x": {}}}}`))
	var first string
	for i, opts := range [][]Option{{pub, f1, f2}, {f2, f1, pub}, {f1, pub, f2}, {f2, pub, f1}} {
		for j := 0; j < 10; j++ {
			_, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), append([]Option{InMemory()}, opts...)...)...)
			if err == nil {
				t.Fatal("accepted")
			}
			if first == "" {
				first = err.Error()
			} else if err.Error() != first {
				t.Fatalf("order %d: the text changed:\n%s\n%s", i, first, err)
			}
		}
	}
}

// Whatever the order of the options, and of the fragments, the document is the same.
func TestWithDocsDocumentIsOrderFree(t *testing.T) {
	t.Parallel()
	h := http.NotFoundHandler()
	a := `{"tags": [{"name": "b"}], "paths": {"/a": {"get": {"responses": {"200": {"description": "x"}}}}}, "components": {"schemas": {"sa": {}}}}`
	b := `{"tags": [{"name": "a"}], "paths": {"/b": {"get": {"responses": {"200": {"description": "x"}}}}}, "components": {"schemas": {"sb": {}}}}`
	var docs []string
	for _, opts := range [][]Option{
		{WithPublic(h, "/a", "/b"), WithDocs([]byte(a)), WithDocs([]byte(b))},
		{WithDocs([]byte(b)), WithDocs([]byte(a)), WithPublic(h, "/b", "/a")},
	} {
		_, ts := memoryApp(t, []Interface{Order{}}, opts...)
		_, body := send(t, "GET", ts.URL+"/openapi.json", "", "", "Authorization", "Bearer x")
		docs = append(docs, body)
	}
	if !slices.Equal(docs[:1], docs[1:]) {
		t.Errorf("the document depends on the order of the options")
	}
}

// The faults of the document itself (not of the public paths) are in one text too, the same on every run and for every order.
func TestWithDocsDocumentFaultTextIsStable(t *testing.T) {
	t.Parallel()
	pub := WithPublic(http.NotFoundHandler(), "/a", "/b")
	f1 := WithDocs([]byte(`{"paths": {"/a": {"get": 3, "post": 3}}, "components": {"schemas": {"order": {}, "problem": {}, "z0_document": {}, "x": {"$ref": "#/components/schemas/q"}}}}`))
	f2 := WithDocs([]byte(`{"paths": {"/b": {"put": 3, "get": {"security": [{"a": []}]}}}, "components": {"schemas": {"order_patch": {}, "x": {}, "y": {"$ref": "#/nowhere"}}}}`))
	var first string
	for i := 0; i < 40; i++ {
		opts := []Option{pub, f1, f2}
		if i%2 == 1 {
			opts = []Option{f2, f1, pub}
		}
		_, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), append([]Option{InMemory()}, opts...)...)...)
		if err == nil || !strings.Contains(err.Error(), `schema "problem"`) {
			t.Fatalf("%v", err)
		}
		if first == "" {
			first = err.Error()
		} else if err.Error() != first {
			t.Fatalf("the text changed:\n%s\n%s", first, err)
		}
	}
}

// Two or more foreign members of components are named in one text, in the same order on every run.
func TestWithDocsComponentsFaultTextIsStable(t *testing.T) {
	t.Parallel()
	f := WithDocs([]byte(`{"components": {"responses": {}, "parameters": {}, "securitySchemes": {}, "headers": {}, "examples": {}}}`))
	var first string
	for i := 0; i < 40; i++ {
		_, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), InMemory(), WithPublic(http.NotFoundHandler(), "/a"), f)...)
		if err == nil || !strings.Contains(err.Error(), "components.examples") {
			t.Fatalf("%v", err)
		}
		if first == "" {
			first = err.Error()
		} else if err.Error() != first {
			t.Fatalf("the text changed:\n%s\n%s", first, err)
		}
	}
}

// A fault found twice is said once.
func TestWithDocsSaysAFaultOnce(t *testing.T) {
	t.Parallel()
	_, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), InMemory(), WithPublic(http.NotFoundHandler(), "/a"),
		WithDocs([]byte(`{"components": {"schemas": {"t": {"allOf": [{"$ref": "#/components/schemas/q"}, {"$ref": "#/components/schemas/q"}]}}}}`)))...)

	if err == nil || strings.Count(err.Error(), `"#/components/schemas/q"`) != 1 {
		t.Errorf("%v", err)
	}
}
