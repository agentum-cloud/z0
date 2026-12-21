// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// The tests of Lean RefScope (z0-laws Z0laws/RefScope.lean, G5e review H2): check A asks the token's read scope of a target only for a Ref the
// client's body names and the write changes; a Ref the Hook fills, or the record keeps, asks the rows alone (one action, one scope).

// A Placard points at a Customer. Its Hook fills the edge from the name of a create or a patch ("fill:<id>"): the module's own choice of
// target, which the client's body never names.
type Placard struct{ Schema }

func (Placard) Fields() []Field { return []Field{String("name").MaxLen(60)} }
func (Placard) Edges() []Edge   { return []Edge{To("customer", Customer{}).Optional()} }
func (Placard) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if name, _ := rec["name"].(string); req.Op != OpDelete {
			if id, ok := strings.CutPrefix(name, "fill:"); ok {
				rec["customer_id"] = id
			}
		}
		return nil
	}
}

const (
	placardCreate = "u|placards:create placards:list placards:read" // list and read: /mcp reads the collection before it runs a control
	withRead      = "u|placards:create placards:list placards:read placards:patch customers:read"
	patchOnly     = "u|placards:patch"
)

// refScope is an app of customers and placards, a customer of it and a placard that names it.
func refScope(t *testing.T, mk appMaker) (f *scoped, customer, other, placard string) {
	t.Helper()
	f = newScoped(t, mk, []Interface{Customer{}, Placard{}}, seedTables(table{Customer{}, "[" + allowRow + "]"}, table{Placard{}, "[" + allowRow + "]"})...)
	_, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"c"}`)
	customer = idOf(t, b)
	_, _, b = f.call("admin|customers:create", "POST", "/customers", `{"name":"o"}`)
	other = idOf(t, b)
	c, _, b := f.call("admin|placards:create customers:read", "POST", "/placards", `{"name":"f","customer_id":"`+customer+`"}`)
	if c != 201 {
		t.Fatalf("the placard: %d %s", c, b)
	}
	return f, customer, other, idOf(t, b)
}

// RefScope.mint_cases (1), (3), (4): a Ref the Hook fills commits on the create's own scope; the same Ref named in the body is refused as an
// absent one until the token holds the target's :read.
func TestAHookFilledReferenceAsksNoReadScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f, customer, _, _ := refScope(t, mk)
		if c, _, b := f.call(placardCreate, "POST", "/placards", `{"name":"fill:`+customer+`"}`); c != 201 || !strings.Contains(b, `"customer_id":"`+customer+`"`) {
			t.Errorf("a Ref the Hook fills, the token holds placards:create alone: %d %s, want 201", c, b)
		}
		if c, _, b := f.call(placardCreate, "POST", "/placards", `{"name":"x","customer_id":"`+customer+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a Ref the body names, no customers:read: %d %s, want 400 unknown_reference", c, b)
		}
		if c, _, b := f.call(withRead, "POST", "/placards", `{"name":"x","customer_id":"`+customer+`"}`); c != 201 {
			t.Errorf("a Ref the body names, with customers:read: %d %s, want 201", c, b)
		}
		// the Hook overwrites the value the body named: the edge stays asked (RefScope.mint_cases (9))
		other := `{"name":"fill:` + customer + `","customer_id":"00000000-0000-4000-8000-000000000000"}`
		if c, _, b := f.call(placardCreate, "POST", "/placards", other); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a body-named Ref the Hook overwrites, no customers:read: %d %s, want 400 unknown_reference", c, b)
		}
		// the rows still judge a Hook-filled edge: an absent target is the 400 of a body's
		if c, _, b := f.call(placardCreate, "POST", "/placards", `{"name":"fill:00000000-0000-4000-8000-000000000000"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a Hook-filled Ref to an absent record: %d %s, want 400 unknown_reference", c, b)
		}
	})
}

// RefScope.mint_cases (8): a PATCH that sends the Ref again unchanged, or leaves it out, asks no :read; one that changes it does.
func TestAnUnchangedReferenceOfAWriteAsksNoReadScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f, customer, other, placard := refScope(t, mk)
		version := 1 // the record's: a write that is refused leaves it
		write := func(tok, method, body string) (int, string) {
			c, _, b := f.call(tok, method, "/placards/"+placard, body, "If-Match", `"`+strconv.Itoa(version)+`"`, "Content-Type", map[bool]string{true: "application/merge-patch+json", false: "application/json"}[method == "PATCH"])
			if c == 200 {
				version++
			}
			return c, b
		}
		patch := func(tok, body string) (int, string) { return write(tok, "PATCH", body) }
		if c, b := patch(patchOnly, `{"name":"n1","customer_id":"`+customer+`"}`); c != 200 {
			t.Errorf("a PATCH that sends the Ref again: %d %s, want 200", c, b)
		}
		if c, b := patch(patchOnly, `{"name":"n2"}`); c != 200 {
			t.Errorf("a PATCH that leaves the Ref: %d %s, want 200", c, b)
		}
		if c, b := patch(patchOnly, `{"customer_id":"`+other+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a PATCH that changes the Ref, no customers:read: %d %s, want 400 unknown_reference", c, b)
		}
		if c, b := patch(withRead, `{"customer_id":"`+other+`"}`); c != 200 {
			t.Errorf("a PATCH that changes the Ref, with customers:read: %d %s, want 200", c, b)
		}
		if c, b := write("u|placards:update", "PUT", `{"name":"n3","customer_id":"`+other+`"}`); c != 200 {
			t.Errorf("a PUT that sends the Ref again: %d %s, want 200", c, b)
		}
		// a PATCH whose Hook fills the edge asks the rows alone
		if c, b := patch(patchOnly, `{"name":"fill:`+customer+`"}`); c != 200 || !strings.Contains(b, `"customer_id":"`+customer+`"`) {
			t.Errorf("a PATCH whose Hook changes the Ref: %d %s, want 200", c, b)
		}
	})
}

// A /batch item and an MCP tools/call that name a Ref are asked as a direct POST, and one the Hook fills is not.
func TestABatchItemAndAnMCPCallAreAskedAsADirectWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f, customer, _, _ := refScope(t, mk)
		batch := func(tok, body string) (int, string) {
			c, _, b := f.call(tok, "POST", "/batch", `{"operations":[{"resource":"placards","op":"create","body":`+body+`}]}`)
			return c, b
		}
		if c, b := batch(placardCreate, `{"name":"fill:`+customer+`"}`); c != 200 || !strings.Contains(b, `"customer_id":"`+customer+`"`) {
			t.Errorf("a batch item whose Hook fills the Ref: %d %s, want 200", c, b)
		}
		if c, b := batch(placardCreate, `{"name":"x","customer_id":"`+customer+`"}`); c == 200 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a batch item naming the Ref, no customers:read: %d %s, want unknown_reference", c, b)
		}
		if c, b := batch(withRead, `{"name":"x","customer_id":"`+customer+`"}`); c != 200 {
			t.Errorf("a batch item naming the Ref, with customers:read: %d %s, want 200", c, b)
		}

		ts := httptest.NewServer(f.app)
		t.Cleanup(ts.Close)
		run := func(tok, input string) string {
			cs, err := mcpWithToken(ts, base64.RawURLEncoding.EncodeToString([]byte(tok)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/placards"), "control": "create", "input": jsonMap(t, input)})
			return text
		}
		if got := run(placardCreate, `{"name":"fill:`+customer+`"}`); !strings.Contains(got, `"status":201`) {
			t.Errorf("an MCP call whose Hook fills the Ref: %s, want 201", got)
		}
		if got := run(placardCreate, `{"name":"x","customer_id":"`+customer+`"}`); !strings.Contains(got, `unknown_reference`) {
			t.Errorf("an MCP call naming the Ref, no customers:read: %s, want unknown_reference", got)
		}
		if got := run(withRead, `{"name":"x","customer_id":"`+customer+`"}`); !strings.Contains(got, `"status":201`) {
			t.Errorf("an MCP call naming the Ref, with customers:read: %s, want 201", got)
		}
	})
}

// RefScope.named_cases over REST: a PATCH that keeps an edge to a target the actor cannot get commits, since a kept edge is not judged again;
// a body that sends that target again, a body that names an absent one, and a restore whose target is hidden or deleted (hidden or shown) are
// all the one 400 unknown_reference at /customer_id (a restore judges every edge), so no answer tells a hidden target from a gone one.
func TestAKeptReferenceIsNotJudgedAndANamedOneIsUnknownWhateverItsState(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		customers := `[{"key":"admin","when":{"field":"$actor.id","eq":"admin"},"then":{"effect":"allow"}},{"key":"shown","when":{"field":"name","ne":"hidden"},"then":{"effect":"allow"}}]`
		f := newScoped(t, mk, []Interface{Customer{}, Placard{}}, seedTables(table{Customer{}, customers}, table{Placard{}, "[" + allowRow + "]"})...)
		const admin = "admin|customers:create customers:read customers:delete placards:create placards:delete"
		create := func(path, body string) string {
			c, _, b := f.call(admin, "POST", path, body)
			if c != 201 {
				t.Fatalf("POST %s %s: %d %s", path, body, c, b)
			}
			return idOf(t, b)
		}
		hiddenLive, hiddenGone, shownGone := create("/customers", `{"name":"hidden"}`), create("/customers", `{"name":"hidden"}`), create("/customers", `{"name":"shown"}`)
		named := func(customer string) string { return create("/placards", `{"name":"p","customer_id":"`+customer+`"}`) }
		live, ofHidden, ofShown := named(hiddenLive), named(hiddenGone), named(shownGone)
		// two placards deleted, then their customers: a restore of either names a deleted target
		for _, path := range []string{"/placards/" + ofHidden, "/placards/" + ofShown, "/customers/" + hiddenGone, "/customers/" + shownGone} {
			if c, _, b := f.call(admin, "DELETE", path, "", "If-Match", `"1"`); c/100 != 2 {
				t.Fatalf("DELETE %s: %d %s", path, c, b)
			}
		}
		const u = "u|placards:patch placards:restore customers:read"
		version := 1
		patch := func(body string) (int, string) {
			c, _, b := f.call(u, "PATCH", "/placards/"+live, body, "If-Match", `"`+strconv.Itoa(version)+`"`, "Content-Type", "application/merge-patch+json")
			if c == 200 {
				version++
			}
			return c, b
		}
		if c, b := patch(`{"name":"n"}`); c != 200 || !strings.Contains(b, `"customer_id":"`+hiddenLive+`"`) {
			t.Errorf("a PATCH of a record whose kept target is live and hidden: %d %s, want 200, the edge kept", c, b)
		}
		// one answer for every miss: the hidden target sent again, an absent one, a restore whose target is hidden or gone
		miss := func(what string, c int, b string) string {
			t.Helper()
			if c != 400 || !strings.Contains(b, `"unknown_reference"`) || !strings.Contains(b, `"/customer_id"`) {
				t.Errorf("%s: %d %s, want 400 unknown_reference at /customer_id", what, c, b)
			}
			return b
		}
		c, b := patch(`{"customer_id":"` + hiddenLive + `"}`)
		again := miss("a PATCH whose body sends the kept hidden target again", c, b)
		c, b = patch(`{"customer_id":"00000000-0000-4000-8000-000000000000"}`)
		absent := miss("a PATCH whose body names an absent target", c, b)
		c, _, b = f.call(u, "POST", "/placards/"+ofHidden+"/restore", "", "If-Match", `"2"`)
		gone := miss("a restore whose target is deleted and hidden", c, b)
		c, _, b = f.call(u, "POST", "/placards/"+ofShown+"/restore", "", "If-Match", `"2"`)
		shown := miss("a restore whose target the actor could see is deleted", c, b)
		if again != absent || gone != shown {
			t.Errorf("the misses differ: sent again %s, absent %s; restore of a hidden gone target %s, of a shown one %s", again, absent, gone, shown)
		}
	})
}

// A Sticker is a Placard whose edge no body writes (EdgeBuilder.HookSet): its Hook alone fills it, from the name "fill:<id>".
type Sticker struct{ Schema }

func (Sticker) Fields() []Field { return []Field{String("name").MaxLen(60)} }
func (Sticker) Edges() []Edge   { return []Edge{To("customer", Customer{}).Optional().HookSet()} }
func (Sticker) Hook() Hook      { return Placard{}.Hook() }

// EdgeBuilder.HookSet (19.7): a body that names a HookSet edge is 400 generated on every route (create, PATCH, PUT, /batch, MCP), the token's
// customers:read and an allow-all table notwithstanding, unless a patch repeats the stored value; the Hook's value asks the token no
// customers:read (RefScope.checkA_iff: no body names it), and the rows of the target still judge it (a hidden customer is 400
// unknown_reference).
func TestAHookSetEdgeIsTheHooksAndTheTargetsRowsJudgeIt(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		customers := `[{"key":"admin","when":{"field":"$actor.id","eq":"admin"},"then":{"effect":"allow"}},{"key":"shown","when":{"field":"name","ne":"hidden"},"then":{"effect":"allow"}}]`
		f := newScoped(t, mk, []Interface{Customer{}, Sticker{}}, seedTables(table{Customer{}, customers}, table{Sticker{}, "[" + allowRow + "]"})...)
		customer := func(name string) string {
			c, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"`+name+`"}`)
			if c != 201 {
				t.Fatalf("the customer %s: %d %s", name, c, b)
			}
			return idOf(t, b)
		}
		shown, other, hidden := customer("shown"), customer("other"), customer("hidden")
		const (
			own  = "u|stickers:create stickers:list stickers:read stickers:patch stickers:update" // list and read: /mcp reads the collection first
			read = own + " customers:read"
		)
		c, _, b := f.call(own, "POST", "/stickers", `{"name":"fill:`+shown+`"}`)
		if c != 201 || !strings.Contains(b, `"customer_id":"`+shown+`"`) {
			t.Fatalf("the Hook fills the edge, no customers:read: %d %s, want 201", c, b)
		}
		badge := idOf(t, b)
		if c, _, b := f.call(own, "POST", "/stickers", `{"name":"fill:`+hidden+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("the Hook fills the edge with a customer the rows hide: %d %s, want 400 unknown_reference", c, b)
		}
		generated := func(what string, c int, b string) {
			t.Helper()
			if c == 200 || c == 201 || !strings.Contains(b, `"generated"`) {
				t.Errorf("%s: %d %s, want 400 generated", what, c, b)
			}
		}
		c, _, b = f.call(read, "POST", "/stickers", `{"name":"x","customer_id":"`+shown+`"}`)
		generated("a create naming the edge", c, b)
		patch := `application/merge-patch+json`
		c, _, b = f.call(read, "PATCH", "/stickers/"+badge, `{"customer_id":"`+other+`"}`, "If-Match", `"1"`, "Content-Type", patch)
		generated("a PATCH moving the edge", c, b)
		c, _, b = f.call(read, "PATCH", "/stickers/"+badge, `{"customer_id":null}`, "If-Match", `"1"`, "Content-Type", patch)
		generated("a PATCH clearing the edge", c, b)
		c, _, b = f.call(read, "PUT", "/stickers/"+badge, `{"name":"x","customer_id":"`+other+`"}`, "If-Match", `"1"`)
		generated("a PUT moving the edge", c, b)
		c, _, b = f.call(read, "POST", "/batch", `{"operations":[{"resource":"stickers","op":"create","body":{"name":"x","customer_id":"`+shown+`"}}]}`)
		generated("a /batch create naming the edge", c, b)
		if c, _, b := f.call(read, "PATCH", "/stickers/"+badge, `{"customer_id":"`+shown+`"}`, "If-Match", `"1"`, "Content-Type", patch); c != 200 {
			t.Errorf("a PATCH repeating the stored edge: %d %s, want 200", c, b)
		}
		ts := httptest.NewServer(f.app)
		t.Cleanup(ts.Close)
		cs, err := mcpWithToken(ts, base64.RawURLEncoding.EncodeToString([]byte(read)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/stickers"), "control": "create", "input": map[string]any{"name": "x", "customer_id": shown}})
		if !strings.Contains(text, `generated`) {
			t.Errorf("an MCP create naming the edge: %s, want generated", text)
		}
	})
}

// jsonMap is the object s.
func jsonMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}
