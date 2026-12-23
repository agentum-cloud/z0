// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The schema DSL is a Promised surface (docs/stability.md section 5): additions only. This table is converted to the exact func type of
// every builder and method, so a rename, a removal, a changed parameter or a changed result stops the TEST BUILD, and `Z0_UPDATE` cannot
// accept it. A name added to the DSL needs no line here; a name that is used here may not change.
var _ = []any{
	(func(string) *z0.FieldBuilder)(z0.String), (func(string) *z0.FieldBuilder)(z0.Int), (func(string) *z0.FieldBuilder)(z0.Bool),
	(func(string) *z0.FieldBuilder)(z0.Time), (func(string) *z0.FieldBuilder)(z0.Text), (func(string) *z0.FieldBuilder)(z0.Date),
	(func(string, int, int) *z0.FieldBuilder)(z0.Decimal), (func(string) *z0.FieldBuilder)(z0.IP), (func(string) *z0.FieldBuilder)(z0.CIDR),
	(func(string) *z0.FieldBuilder)(z0.Email), (func(string) *z0.FieldBuilder)(z0.Phone), (func(string) *z0.FieldBuilder)(z0.URL),
	(func(string) *z0.FieldBuilder)(z0.Domain), (func(string) *z0.FieldBuilder)(z0.Enum),

	(func(*z0.FieldBuilder, string) *z0.FieldBuilder)((*z0.FieldBuilder).Comment),
	(func(*z0.FieldBuilder, any) *z0.FieldBuilder)((*z0.FieldBuilder).Default),
	(func(*z0.FieldBuilder) *z0.FieldBuilder)((*z0.FieldBuilder).Filter),
	(func(*z0.FieldBuilder) *z0.FieldBuilder)((*z0.FieldBuilder).Immutable),
	(func(*z0.FieldBuilder, int64) *z0.FieldBuilder)((*z0.FieldBuilder).Max),
	(func(*z0.FieldBuilder, int) *z0.FieldBuilder)((*z0.FieldBuilder).MaxLen),
	(func(*z0.FieldBuilder, int64) *z0.FieldBuilder)((*z0.FieldBuilder).Min),
	(func(*z0.FieldBuilder, int) *z0.FieldBuilder)((*z0.FieldBuilder).MinLen),
	(func(*z0.FieldBuilder) *z0.FieldBuilder)((*z0.FieldBuilder).Optional),
	(func(*z0.FieldBuilder) *z0.FieldBuilder)((*z0.FieldBuilder).Sort),
	(func(*z0.FieldBuilder) *z0.FieldBuilder)((*z0.FieldBuilder).Unique),
	(func(*z0.FieldBuilder, ...string) *z0.FieldBuilder)((*z0.FieldBuilder).Values),

	(func(string, z0.Interface) *z0.EdgeBuilder)(z0.To),
	(func(*z0.EdgeBuilder) *z0.EdgeBuilder)((*z0.EdgeBuilder).Immutable),
	(func(*z0.EdgeBuilder) *z0.EdgeBuilder)((*z0.EdgeBuilder).Optional),
	(func(*z0.EdgeBuilder, string) *z0.EdgeBuilder)((*z0.EdgeBuilder).Ref),
	(func(*z0.EdgeBuilder) *z0.EdgeBuilder)((*z0.EdgeBuilder).Unique),
	(func(...string) z0.Index)(z0.Unique),
}

var (
	_ z0.Field = (*z0.FieldBuilder)(nil)
	_ z0.Edge  = (*z0.EdgeBuilder)(nil)
)

// dslThing declares every optional method of a schema, each with its exact signature.
type dslThing struct{ z0.Schema }

func (dslThing) Fields() []z0.Field {
	return []z0.Field{z0.String("name").MaxLen(20), z0.String("note").MaxLen(20).Optional()}
}
func (dslThing) Edges() []z0.Edge    { return []z0.Edge{z0.To("owner", dslOwner{}).Optional()} }
func (dslThing) Indexes() []z0.Index { return []z0.Index{z0.Unique("name")} }
func (dslThing) Plural() string      { return "stuff" }

// Hook is looked up by name. Its function type is Experimental (docs/stability.md): this body is the one place that freezes it, and a
// change of the type changes this file, not the promise of the method's name.
func (dslThing) Hook() z0.Hook {
	return func(_ context.Context, _ z0.Request, rec map[string]any) error { rec["note"] = "hooked"; return nil }
}

type dslOwner struct{ z0.Schema }

func (dslOwner) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }

// dslSeed is the permission table of each: dslThing everything but a delete, dslOwner everything.
const dslSeed = `[{"name":"dsl_thing","resource":"dsl_thing","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},
"rows":[{"key":"no-delete","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"deny"}},{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}},
{"name":"dsl_owner","resource":"dsl_owner","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},
"rows":[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`

// TestTheSchemaDSLIsFrozen: the table above compiles (that is its test), and a schema with every optional method, looked up by name, is
// accepted by New and served under the plural it names; the Unique index of Indexes answers a second name with 409 and the table denies
// a delete (a lookup that stops finding either changes these answers).
func TestTheSchemaDSLIsFrozen(t *testing.T) {
	t.Parallel()
	store, drop := z0.PoolFor([]z0.Interface{dslThing{}, dslOwner{}}, z0.WithSeed([]byte(dslSeed)))
	t.Cleanup(drop)
	app, err := z0.New([]z0.Interface{dslThing{}, dslOwner{}}, store, z0.WithSeed([]byte(dslSeed)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	send := func(method, path, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	for path, want := range map[string]int{"/stuff": 200, "/dsl_things": 404, "/dsl_owners": 200} {
		if w := send(http.MethodGet, path, ""); w.Code != want {
			t.Errorf("GET %s: %d, want %d: %s", path, w.Code, want, w.Body)
		}
	}
	w := send(http.MethodPost, "/stuff", `{"name":"a"}`)
	var rec struct{ ID, Note string }
	_ = json.Unmarshal(w.Body.Bytes(), &rec)
	if w.Code != 201 || rec.Note != "hooked" {
		t.Fatalf("a create (the Hook sets note): %d %s", w.Code, w.Body)
	}
	if w := send(http.MethodPost, "/stuff", `{"name":"a"}`); w.Code != 409 {
		t.Errorf("a second record of the same name (Indexes): %d %s", w.Code, w.Body)
	}
	if w := send(http.MethodDelete, "/stuff/"+rec.ID, "", "If-Match", `"1"`); w.Code != 403 {
		t.Errorf("a delete (the table): %d %s", w.Code, w.Body)
	}
}
