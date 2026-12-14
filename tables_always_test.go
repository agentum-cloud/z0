// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// 18.45: the decision tables are on in every app (no option wires them); the owners come from Z0_OWNER alone; a schema declares the scope
// names no operation of it names (`Scopes() []string`).

// Tidbit declares a scope no operation names; Scrap declares none.
type Tidbit struct{ Schema }

// Fields lists the tidbit.
func (Tidbit) Fields() []Field { return []Field{String("text").MaxLen(50).Optional()} }

// Scopes declares tidbits:write.
func (Tidbit) Scopes() []string { return []string{"tidbits:write"} }

// Scrap is a resource that declares no scope.
type Scrap struct{ Schema }

// Fields lists the scrap.
func (Scrap) Fields() []Field { return []Field{String("text").MaxLen(50).Optional()} }

// badScopes declares the names it is given.
type badScopes struct {
	Schema
	names []string
}

// Fields lists the one field.
func (badScopes) Fields() []Field { return []Field{String("text").MaxLen(50).Optional()} }

// Scopes declares the names.
func (b badScopes) Scopes() []string { return b.names }

// An app given no option has the tables of a decision: z0_flow is registered, the table of the owners exists, and Z0_OWNER=ann declares ann.
func TestEveryAppHasTables(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a, errs, err := ownerStart(t, u, "ann")
	if err != nil {
		t.Fatalf("an app with no option and Z0_OWNER=ann: %v (exit %d) %s", err, exitCode(err), errs)
	}
	if a.marks["z0_flow"] == nil {
		t.Error("an app given no option registers no z0_flow")
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner WHERE owners = '["ann"]'`); n != 1 {
		t.Errorf("the declaration of ann: %d rows, want 1", n)
	}
	// the table is in the ddl of an app given no option (the database above may hold it from a seed)
	if code, out, e := ddlOf([]Interface{Scrap{}}); code != 0 || !strings.Contains(out, `"z0_owner"`) {
		t.Errorf("ddl of an app with no option: exit %d %q, want z0_owner in the output", code, e)
	}
}

// A `$request.scopes` cell names a scope a schema declares (tidbits:write): the version saves when the schema declares the name, and is the
// 400 unknown_name when none does; a token holding only the declared name is checked; z0.Scopes lists it.
func TestASchemaDeclaresAScope(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Tidbit{}, Scrap{}}
	if got, err := Scopes(schemas); err != nil || !slices.Contains(got, "tidbits:write") || slices.Contains(got, "scraps:write") {
		t.Fatalf("Scopes: %v %v, want tidbits:write listed and no scraps:write", got, err)
	}
	a, ts := postgresAppEnv(t, envOf("Z0_OWNER", tableOwner), schemas, append(allowTables(schemas...), WithAuth(authRes, scopeToken, "https://idp.example.com"))...)
	f := &scoped{ts.URL, a}
	cell := func(name string) string {
		return `[{"key":"w","when":{"field":"$request.scopes","has":"` + name + `"},"then":{"effect":"allow"}},` + allowRow + `]`
	}
	activate(t, a, ownerBearer, Tidbit{}, cell("tidbits:write")) // fails the test unless the version saves and activates
	_, _, b := f.call(tableOwner+"|", "GET", "/decisions?resource=scrap", "")
	var ds struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(b), &ds); err != nil || len(ds.Items) != 1 {
		t.Fatalf("the decision of scrap: %v %s", err, b)
	}
	table, _ := json.Marshal(tableOf(cell("scraps:write")))
	c, _, b := f.call(tableOwner+"|", "POST", "/decision_versions", `{"decision_id":"`+ds.Items[0].ID+`","table":`+string(table)+`}`)
	if c != 422 || !strings.Contains(b, "unknown_name") || !strings.Contains(b, "scraps:write") || !strings.Contains(b, "is no value of $request.scopes") {
		t.Errorf("a cell naming a scope no schema declares: %d %s, want 422 hook_refused with unknown_name", c, b)
	}
	c, h, b := f.call("n-u|tidbits:write", "GET", "/tidbits", "")
	wantScope(t, "a token with the declared name only is checked", c, h, b, "tidbits:list")
}

// A scope name of a schema that is empty, holds a space, a quote, a backslash, a control or a non-ASCII character (RFC 6749 §3.3: the name
// is written unescaped in a WWW-Authenticate challenge), is longer than 255 bytes, or is one of an IdP's own (openid, profile, email,
// offline_access: a token that holds it would be checked against it and refused everywhere) is refused by the command (exit 2) naming the
// resource; `a:b` and `routes:x` are names.
func TestABadScopeNameIsRefused(t *testing.T) {
	t.Parallel()
	for name, sc := range map[string]string{"a space": "a b", "empty": "", "256 bytes": strings.Repeat("x", 256),
		"a quote": `a"b`, "a backslash": `a\b`, "a control": "a\x01b", "a tab": "a\tb", "a delete": "a\x7fb", "non-ASCII": "tên", "a no-break space": "a b",
		"openid": "openid", "profile": "profile", "email": "email", "offline_access": "offline_access"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var o, e syncBuffer
			code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{badScopes{names: []string{sc}}})
			if code != 2 || !strings.Contains(e.String(), `resource "bad_scopes"`) || !strings.Contains(e.String(), "Scopes()") {
				t.Errorf("Scopes() of %q: exit %d, %q, want exit 2 naming the resource", sc, code, e.String())
			}
		})
	}
	for _, sc := range []string{"a:b", "routes:x", "x" + strings.Repeat("y", 254), "a~b!c"} { // RFC 6749 §3.3: every printable ASCII but space, quote and backslash
		var o, e syncBuffer
		if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{badScopes{names: []string{sc}}}); code != 0 {
			t.Errorf("Scopes() of %q: exit %d, %q, want it kept", sc, code, e.String())
		}
	}
}
