// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/rest"
)

// Lobby has no table: only z0.Allowed and the permission tables see it.
type Lobby struct{ Schema }

func (Lobby) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Lobby) Unstored() bool  { return true }

func lobbySeed(rows ...string) []byte {
	return []byte(`[{"name":"lobbies","resource":"lobby","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

// An Unstored resource has no table in the DDL, no route, no OpenAPI path, no link of the entry (so /mcp, which reads the entry,
// cannot reach it), and no operation in the catalogue, whose vocabulary still names it.
func TestUnstoredHasNoTableNoRouteNoPath(t *testing.T) {
	code, ddl, e := do(t, envOf("Z0_STORE", "memory"), []Interface{Lobby{}, Mailing{}}, "ddl")
	if code != 0 || strings.Contains(ddl, `"lobbies"`) || !strings.Contains(ddl, `"mailings"`) {
		t.Errorf("ddl: exit %d, %s\n%s", code, e, ddl)
	}
	a, err := New([]Interface{Lobby{}, Mailing{}}, InMemory(), WithSeed(lobbySeed(anyoneCreates)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ts := httptest.NewServer(a)
	defer ts.Close()
	get := func(path, accept string) (int, string) {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Header.Set("Accept", accept)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if c, b := get("/lobbies", "application/json"); c != http.StatusNotFound {
		t.Errorf("GET /lobbies: %d %s", c, b)
	}
	if c, b := send(t, "POST", ts.URL+"/lobbies", `{"title":"x"}`, ""); c != http.StatusNotFound {
		t.Errorf("POST /lobbies: %d %s", c, b)
	}
	if c, b := send(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"lobbies","op":"create","body":{"title":"x"}}]}`, ""); c != http.StatusBadRequest {
		t.Errorf("a batch create of a lobby: %d %s", c, b)
	}
	if _, spec := get("/openapi.json", "application/json"); strings.Contains(spec, "lobbies") || strings.Contains(spec, `"lobby"`) || !strings.Contains(spec, "/mailings") {
		t.Errorf("the OpenAPI document names the lobby, or not the mailing")
	}
	if _, doc := get("/", "application/vnd.z0+json"); strings.Contains(doc, "lobb") || !strings.Contains(doc, "/mailings") {
		t.Errorf("the entry: %s", doc)
	}
	_, cat := get("/catalogue.json", "application/json")
	var c struct {
		Operations []struct{ Resource string }
		Resources  []struct{ Name string }
	}
	if err := json.Unmarshal([]byte(cat), &c); err != nil {
		t.Fatal(err)
	}
	named := false
	for _, r := range c.Resources {
		named = named || r.Name == "lobby"
	}
	for _, o := range c.Operations {
		if o.Resource == "lobby" {
			t.Errorf("the catalogue lists an operation of the lobby")
		}
	}
	if !named {
		t.Error("the catalogue's vocabulary does not name the lobby")
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	if text, _ := tool(t, cs, "open", nil); strings.Contains(text, "lobb") {
		t.Errorf("/mcp reaches the lobby: %s", text)
	}
}

// Kiosk is Unstored but declares what needs a table or a route: an edge, a file, Writers, Public reads and a move.
type Kiosk struct{ Schema }

func (Kiosk) Fields() []Field {
	return []Field{File("doc").MaxSize(1024).Accept("text/plain"), Enum("state").Values("a", "b").Default("a")}
}
func (Kiosk) Edges() []Edge  { return []Edge{To("mailing", Mailing{})} }
func (Kiosk) Unstored() bool { return true }
func (Kiosk) Writers() bool  { return true }
func (Kiosk) Public() []Op   { return []Op{OpGet} }
func (Kiosk) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
func (Kiosk) Moves() []Move { return []Move{MoveTo("close", "state", "b").From("a")} }

// Stay has an edge to the Unstored Lobby, which has no table to refer to.
type Stay struct{ Schema }

func (Stay) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Stay) Edges() []Edge   { return []Edge{To("lobby", Lobby{})} }

// New refuses an Unstored resource that is an edge's target or declares an edge, a file, Writers, Public reads or moves: one fault each,
// naming all it declares.
func TestUnstoredRefusesWhatNeedsATable(t *testing.T) {
	_, err := New([]Interface{Kiosk{}, Mailing{}}, InMemory())
	if err == nil || strings.Count(err.Error(), "Unstored") != 1 {
		t.Fatalf("a kiosk: %v", err)
	}
	for _, s := range []string{"edge mailing", "file doc", "Writers", "Public", "move close"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("the fault does not name %s: %v", s, err)
		}
	}
	if _, err := New([]Interface{Lobby{}, Stay{}}, InMemory()); err == nil || !strings.Contains(err.Error(), "edge lobby of stay") {
		t.Errorf("an edge to a lobby: %v", err)
	}
}

// A permission table judges an Unstored resource through z0.Allowed; with no table in force it is closed.
func TestUnstoredIsJudgedByItsTable(t *testing.T) {
	ask := Request{Resource: "lobby", Op: OpCreate, New: map[string]any{"title": "x"}}
	ann := Principal{Actor: "ann", Kind: KindPerson}
	for name, opts := range map[string][]Option{"a row": {WithSeed(lobbySeed(anyoneCreates))}, "no table": {WithDecisionTables(nil)}} {
		a, err := New([]Interface{Lobby{}, Mailing{}}, append(opts, InMemory())...)
		if err != nil {
			t.Fatal(err)
		}
		err = Allowed(a.carry(t.Context()), ask, ann)
		if want := name == "a row"; (err == nil) != want || !want && !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
		a.Close()
	}
}

// On PostgreSQL the app starts on the tables of its DDL, which hold none for an Unstored resource, and z0.Allowed refuses it with no
// table in force.
func TestUnstoredStartsWithNoTableOnPostgreSQL(t *testing.T) {
	u := scratch(t)
	code, ddl, _ := do(t, envOf(), []Interface{Lobby{}, Mailing{}}, "ddl")
	if code != 0 {
		t.Fatalf("ddl: %d", code)
	}
	exec(t, u, ddl)
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a, err := New([]Interface{Lobby{}, Mailing{}}, WithPool(pool))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var none bool
	if err := pool.QueryRow(context.Background(), `SELECT to_regclass('"lobbies"') IS NULL`).Scan(&none); err != nil || !none {
		t.Errorf("a table of lobbies: %v %v", none, err)
	}
	if err := Allowed(a.carry(t.Context()), Request{Resource: "lobby", Op: OpCreate, New: map[string]any{"title": "x"}}, Principal{Actor: "ann", Kind: KindPerson}); !errors.Is(err, ErrForbidden) {
		t.Errorf("no table in force: %v", err)
	}
}

// WriteStepUp is the 401 of RFC 9470 section 3: the challenge and the problem carry acr_values, max_age, or both, and the metadata
// document under WithAuth.
func TestWriteStepUp(t *testing.T) {
	const mfa = "http://schemas.openid.net/pape/policies/2007/06/multi-factor"
	for _, c := range []struct {
		name, acr string
		age       int
		meta      bool
		header    string
		body      map[string]any
	}{
		{"acr", mfa, -1, true, `Bearer error="insufficient_user_authentication", acr_values="` + mfa + `", resource_metadata="https://api.example/.well-known/oauth-protected-resource"`, map[string]any{"acr_values": mfa}},
		{"max_age", "", 0, true, `Bearer error="insufficient_user_authentication", max_age="0", resource_metadata="https://api.example/.well-known/oauth-protected-resource"`, map[string]any{"max_age": 0.0}},
		{"both", mfa, 600, false, `Bearer error="insufficient_user_authentication", acr_values="` + mfa + `", max_age="600"`, map[string]any{"acr_values": mfa, "max_age": 600.0}},
		{"quoted", `a"b\c`, -1, false, `Bearer error="insufficient_user_authentication", acr_values="a\"b\\c"`, map[string]any{"acr_values": `a"b\c`}},
	} {
		req := httptest.NewRequest("GET", "/x", nil)
		if c.meta {
			req = req.WithContext(rest.WithMetadata(req.Context(), "https://api.example/.well-known/oauth-protected-resource"))
		}
		w := httptest.NewRecorder()
		WriteStepUp(w, req, c.acr, c.age)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != c.header || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d %q %v", c.name, w.Code, w.Header().Get("WWW-Authenticate"), w.Header())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["code"] != "insufficient_user_authentication" || body["status"] != 401.0 || body["acr_values"] != c.body["acr_values"] || body["max_age"] != c.body["max_age"] {
			t.Errorf("%s: the problem %v", c.name, body)
		}
	}
}
