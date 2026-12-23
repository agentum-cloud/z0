// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A Sheet holds a JSON value, and its hook refuses what a client's value breaks, at the member at fault.
type Sheet struct{ Schema }

func (Sheet) Fields() []Field {
	return []Field{String("name").MaxLen(20), JSON("data").Optional()}
}
func (Sheet) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		switch rec["name"] {
		case "two":
			return errors.Join(FieldError{Field: "/data/items/2/qty", Code: "too_small", Detail: "qty must be positive"}, fmt.Errorf("wrapped: %w", FieldError{Field: "/data/items/5/sku", Code: "required", Detail: "sku is needed"}))
		case "lost":
			return FieldError{Field: "/data/nothing/here", Code: "bad", Detail: "points at nothing"}
		case "empty":
			return FieldError{Code: "bad", Detail: "no pointer"}
		case "undeclared":
			return FieldError{Field: "/nothing", Code: "bad", Detail: "no such member"}
		case "absent":
			return FieldError{Field: "/data", Code: "required", Detail: "data is required"}
		case "huge": // a hook that returns a 5 MB detail and 100,000 errors
			code, detail := strings.Repeat("c", 1000), strings.Repeat("é", 2_500_000) // shared by every error: 5 MB once
			errs := make([]error, 100000)
			for i := range errs {
				errs[i] = FieldError{Field: "/data", Code: code, Detail: detail}
			}
			return errors.Join(errs...)
		case "plain":
			return errors.New("plainly refused")
		}
		return nil
	}
}

func jsonApp(t *testing.T) (do func(method, path, body string) (int, string)) {
	t.Helper()
	a, err := pgNew(t, []Interface{Sheet{}}, append(allowAllSeed([]Interface{Sheet{}}), withOpenRules())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
}

func TestAJSONFieldKeepsItsValueExactlyAndSorted(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	c, b := do("POST", "/sheets", `{"name":"a","data":{"z":[1e2,12.50,-0,1234567890123456789012345678901234567890],"a":{"y":true,"b":null,"x":"é<"}}}`)
	if c != 201 || !strings.Contains(b, `"data":{"a":{"b":null,"x":"é\u003c","y":true},"z":[100,12.50,0,1234567890123456789012345678901234567890]}`) {
		t.Fatalf("create: %d %s", c, b)
	}
	for _, v := range []string{`"s"`, `true`, `12.5`, `[1,[2]]`} {
		if c, b := do("POST", "/sheets", `{"name":"v","data":`+v+`}`); c != 201 || !strings.Contains(b, `"data":`+v) {
			t.Errorf("%s: %d %s", v, c, b)
		}
	}
	if c, b := do("POST", "/sheets", `{"name":"n","data":null}`); c != 201 || strings.Contains(b, `"data"`) {
		t.Errorf("null is absent: %d %s", c, b)
	}
}

func TestAJSONFieldRefusesWhatIsNotOneValue(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	c, b := do("POST", "/sheets", `{"name":"d","data":{"a":{"b":1,"b":2}}}`)
	if c != 400 || !strings.Contains(b, `"invalid_body"`) || !strings.Contains(b, "/data/a") {
		t.Errorf("duplicate name: %d %s", c, b)
	}
	c, b = do("POST", "/batch", `{"operations":[{"resource":"sheets","op":"create","body":{"name":"d","data":{"a":{"b":1,"b":2}}}}]}`)
	if c != 400 || !strings.Contains(b, "/data/a") {
		t.Errorf("duplicate name in a batch: %d %s", c, b)
	}
	deep := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	if c, b := do("POST", "/sheets", `{"name":"d","data":`+deep(64)+`}`); c != 201 {
		t.Errorf("depth 64: %d %s", c, b)
	}
	c, b = do("POST", "/sheets", `{"name":"d","data":`+deep(65)+`}`)
	if c != 400 || !strings.Contains(b, `"too_deep"`) || !strings.Contains(b, `"field":"/data`+strings.Repeat("/0", 64)+`"`) {
		t.Errorf("depth 65: %d %.300s", c, b)
	}
	if c, b := do("POST", "/sheets", `{"name":"d","data":"`+strings.Repeat("a", 1<<20)+`"}`); c != 400 || !strings.Contains(b, `"too_large"`) || !strings.Contains(b, `"field":"/data"`) {
		t.Errorf("1 MiB and more: %d %.200s", c, b)
	}
}

func TestAHookPointsAtTheMemberItRefuses(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	body := func(name string) string {
		return `{"name":"` + name + `","data":{"items":[{},{},{"qty":0},{},{},{"sku":""}]}}`
	}
	c, b := do("POST", "/sheets", body("two"))
	for _, want := range []string{`"hook_refused"`, `"field":"/data/items/2/qty"`, `"code":"too_small"`, `"field":"/data/items/5/sku"`, `"detail":"sku is needed"`} {
		if c != 422 || !strings.Contains(b, want) {
			t.Errorf("two errors: %d %s, want %s", c, b, want)
		}
	}
	for _, name := range []string{"lost", "empty", "undeclared"} {
		if c, b := do("POST", "/sheets", body(name)); c != 500 {
			t.Errorf("%s: %d %s, want 500", name, c, b)
		}
	}
	// a member the resource declares is a member, though the body left it out: a 422 that names it, never a 500
	if c, b := do("POST", "/sheets", `{"name":"absent"}`); c != 422 || !strings.Contains(b, `"field":"/data"`) || !strings.Contains(b, `"code":"required"`) {
		t.Errorf("a declared member absent from the body: %d %s, want 422 naming /data", c, b)
	}
	if c, b := do("POST", "/sheets", body("plain")); c != 422 || !strings.Contains(b, "plainly refused") || strings.Contains(b, `"errors"`) {
		t.Errorf("plain error: %d %s", c, b)
	}
	c, b = do("POST", "/batch", `{"operations":[{"resource":"sheets","op":"create","body":`+body("two")+`}]}`)
	if c != 422 || !strings.Contains(b, `"field":"/data/items/2/qty"`) {
		t.Errorf("batch: %d %s", c, b)
	}
}

// Through the MCP run tool a JSON value keeps its digits, and a repeated member name inside it is refused as on REST.
func TestAJSONFieldThroughMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Sheet{}}, append(allowAllSeed([]Interface{Sheet{}}), withOpenRules())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	cs := mcpSession(t, ts.URL+"/mcp")
	href := hrefOf(t, cs, "/sheets")
	run := func(input string) string {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run", Arguments: json.RawMessage(`{"href":"` + href + `","control":"create","input":` + input + `}`)})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if text := run(`{"name":"m","data":{"z":[12.50,1234567890123456789012345678901234567890,1e2],"a":1}}`); !strings.Contains(text, `"data":{"a":1,"z":[12.50,1234567890123456789012345678901234567890,100]}`) {
		t.Errorf("digits: %s", text)
	}
	if text := run(`{"name":"m","data":{"a":{"b":1,"b":2}}}`); !strings.Contains(text, "duplicate") || !strings.Contains(text, "/input/data/a") {
		t.Errorf("duplicate name: %s", text)
	}
}

//testhygiene:serial writes jsonBadField, package state other tests share
func TestAJSONFieldInTheSurfaces(t *testing.T) {
	if k := JSON("d").Info().Kind; k != "json" {
		t.Errorf("Info kind %q", k)
	}
	do := jsonApp(t)
	// the field of this table, not any place of the document: the grammar of a stored definition carries the same mark
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any
			}
		}
	}
	c, b := do("GET", "/openapi.json", "")
	if err := json.Unmarshal([]byte(b), &doc); c != 200 || err != nil {
		t.Fatalf("openapi: %d, %v", c, err)
	}
	if f := doc.Components.Schemas["sheet"].Properties["data"]; f["x-z0-kind"] != "json" {
		t.Errorf("openapi: the field data has no x-z0-kind json: %v", f)
	}
	if c, b := do("GET", "/catalogue.json", ""); c != 200 || !strings.Contains(strings.ReplaceAll(b, " ", ""), `"kind":"json"`) {
		t.Errorf("catalogue: %d, no field of kind json in %.300s", c, b)
	}
	if c, b := do("GET", "/sheets?data=1", ""); c != 400 {
		t.Errorf("a list filter on a JSON field: %d %.200s", c, b)
	}
	for _, build := range []func() *FieldBuilder{
		func() *FieldBuilder { return JSON("d").Filter() }, func() *FieldBuilder { return JSON("d").Sort() },
		func() *FieldBuilder { return JSON("d").Unique() }, func() *FieldBuilder { return JSON("d").Default("x") },
		func() *FieldBuilder { return JSON("d").Values("a") },
	} {
		jsonBadField = build()
		if _, err := pgNew(t, []Interface{jsonBad{}}, append(allowAllSeed([]Interface{jsonBad{}}), withOpenRules())...); err == nil {
			t.Errorf("the start must refuse a JSON field with this option")
		}
	}
	for _, ok := range []*FieldBuilder{JSON("d").Optional().Immutable().Comment("c"), JSON("d").Secret().Comment("c")} {
		jsonBadField = ok
		if _, err := pgNew(t, []Interface{jsonBad{}}, append(allowAllSeed([]Interface{jsonBad{}}), withOpenRules())...); err != nil {
			t.Errorf("Optional, Immutable, Secret and Comment are allowed: %v", err)
		}
	}
}

var jsonBadField *FieldBuilder

type jsonBad struct{ Schema }

func (jsonBad) Fields() []Field { return []Field{jsonBadField} }

func TestAHooksFieldErrorsAreCutBeforeTheClientSeesThem(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	c, b := do("POST", "/sheets", `{"name":"huge","data":{}}`)
	if c != 422 || len(b) > 20*(64+512+200)+1000 || strings.Count(b, `"field":"/data"`) != 20 || !strings.Contains(b, "…") {
		t.Errorf("%d, %d bytes (want at most 20 items of at most 64+512 bytes)", c, len(b))
	}
	if strings.Contains(b, strings.Repeat("c", 65)) || strings.Contains(b, strings.Repeat("é", 257)) {
		t.Errorf("a code or a detail is not cut")
	}
}
