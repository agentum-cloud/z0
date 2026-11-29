// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"context"
	"net/http"
	"net/http/httptest"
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

func (dslThing) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }
func (dslThing) Edges() []z0.Edge   { return []z0.Edge{z0.To("owner", dslOwner{}).Optional()} }
func (dslThing) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("name", "owner_id")}
}
func (dslThing) Plural() string { return "stuff" }
func (dslThing) Policy() z0.Rule {
	return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
}
func (dslThing) Hook() z0.Hook {
	return func(context.Context, z0.Request, map[string]any) error { return nil }
}

type dslOwner struct{ z0.Schema }

func (dslOwner) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }
func (dslOwner) Policy() z0.Rule {
	return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
}

// TestTheSchemaDSLIsFrozen: the table above compiles (that is its test), and a schema with every optional method, looked up by name, is
// accepted by New and served under the plural it names.
func TestTheSchemaDSLIsFrozen(t *testing.T) {
	app, err := z0.New([]z0.Interface{dslThing{}, dslOwner{}}, z0.InMemory())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	for path, want := range map[string]int{"/stuff": 200, "/dsl_things": 404, "/dsl_owners": 200} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if w.Code != want {
			t.Errorf("GET %s: %d, want %d: %s", path, w.Code, want, w.Body)
		}
	}
}
