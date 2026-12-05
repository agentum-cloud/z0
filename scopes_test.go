// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// scopeToken is the verifier of these tests: the token is the base64 of "<actor>|<scopes separated by spaces>"; an actor that starts
// with "n-" asks not to be checked; every other token is (Principal.CheckScopes).
func scopeToken(_ context.Context, tok string) (Principal, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	actor, scopes, ok := strings.Cut(string(raw), "|")
	if err != nil || !ok {
		return Principal{}, ErrInvalidToken
	}
	return Principal{Actor: actor, Scopes: strings.Fields(scopes), Audience: bothAud, CheckScopes: !strings.HasPrefix(actor, "n-")}, nil
}

// scoped is an App with the verifier of these tests, served over HTTP.
type scoped struct{ url string }

func newScoped(t *testing.T, mk appMaker, schemas []Interface, opts ...Option) *scoped {
	t.Helper()
	_, ts := mk(t, schemas, append([]Option{WithAuth(authRes, scopeToken, "https://idp.example.com")}, opts...)...)
	return &scoped{ts.URL}
}

// call is one request of a token with a JSON body; it returns the status, the answer headers and the body.
func (f *scoped) call(tok, method, path, body string, h ...string) (int, http.Header, string) {
	req, err := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if err != nil {
		panic(err)
	}
	req.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString([]byte(tok)))
	req.Header.Set("Accept", "application/json")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, r.Header, string(b)
}

// code is the "code" and the "scope" of a problem document.
func problemOf(body string) (code, scope string) {
	var p struct{ Code, Scope string }
	_ = json.Unmarshal([]byte(body), &p)
	return p.Code, p.Scope
}

// wantScope fails unless the answer is the 403 that asks for scope, with its challenge.
func wantScope(t *testing.T, what string, code int, h http.Header, body, scope string) {
	t.Helper()
	got, sc := problemOf(body)
	if code != 403 || got != "insufficient_scope" || sc != scope || !strings.Contains(h.Get("WWW-Authenticate"), `scope="`+scope+`"`) {
		t.Errorf("%s: want 403 insufficient_scope for %q, got %d %s %v", what, scope, code, body, h.Get("WWW-Authenticate"))
	}
}

// TestTheScopeNamesComeFromTheSchema: one scope per action endpoint, listable from Go, and "read" cannot be a move.
func TestTheScopeNamesComeFromTheSchema(t *testing.T) {
	got, err := Scopes([]Interface{Purchase{}, Ledger{}})
	want := []string{
		"purchases:read", "purchases:create", "purchases:update", "purchases:delete", "purchases:restore", "purchases:pay", "purchases:ship", "purchases:cancel", "purchases:reopen",
		"ledgers:read", "ledgers:create", "ledgers:update", "ledgers:delete", "ledgers:restore",
		// core's three decision resources, in every app
		"decisions:read", "decisions:create", "decisions:update", "decisions:delete", "decisions:restore", "decisions:evaluate",
		"decision_versions:read", "decision_versions:create", "decision_versions:update", "decision_versions:delete", "decision_versions:restore",
		"decision_versions:activate", "decision_versions:discard", "decision_versions:retire",
		"decision_approvals:read", "decision_approvals:create", "decision_approvals:update", "decision_approvals:delete", "decision_approvals:restore",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("the scopes: %v, %v; want %v", got, err, want)
	}
	if _, err := Scopes([]Interface{Wrong{}}); err != nil {
		t.Errorf("a schema with no move: %v", err)
	}
	wrongMoves = []Move{MoveTo("read", "s", "b").From("a")}
	if _, err := Scopes([]Interface{Wrong{}}); err == nil || !strings.Contains(err.Error(), "the name is one of the operations") {
		t.Errorf("a move called read: %v", err)
	}
	for _, c := range []struct {
		held []string
		want string
		ok   bool
	}{
		{[]string{"purchases:read"}, "purchases:read", true},
		{[]string{"purchases:pay"}, "purchases:read", true},
		{[]string{"purchases:delete"}, "purchases:read", true},
		{[]string{"purchases:create"}, "purchases:read", false}, // a create reads only its own records
		{[]string{"ledgers:update"}, "purchases:read", false},
		{[]string{"purchases:pay"}, "purchases:ship", false}, // a scope implies a read, never another action
		{[]string{"purchases:update"}, "purchases:pay", false},
		{[]string{"purchases:"}, "purchases:read", false},
		{[]string{"purchasesx:update"}, "purchases:read", false}, // a longer plural is another resource
		{nil, "purchases:read", false},
	} {
		if got := HoldsScope(c.held, c.want); got != c.ok {
			t.Errorf("HoldsScope(%v, %q) = %v", c.held, c.want, got)
		}
	}
}

// TestTheScopeCheckIsPerToken: a token whose Principal.CheckScopes is false is not checked, one whose CheckScopes is true is. A request
// with no principal is never checked.
func TestTheScopeCheckIsPerToken(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		if c, _, b := f.call("n-u|purchases:read", "POST", "/purchases", `{}`); c != 201 {
			t.Errorf("a reader creates when its token is not checked: %d %s", c, b)
		}
		c, h, b := f.call("u|purchases:read", "POST", "/purchases", `{}`)
		wantScope(t, "a token that asks to be checked", c, h, b, "purchases:create")
		if c, _, b := f.call("u|purchases:create", "POST", "/purchases", `{}`); c != 201 {
			t.Errorf("a create with its scope: %d %s", c, b)
		}
		// no principal, no check: an App with no WithAuth
		_, ts := memoryApp(t, []Interface{Purchase{}})
		if c, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`); c != 201 {
			t.Errorf("no principal: %d %s", c, b)
		}
	})
}

// TestAnyScopeOfAResourceImpliesItsRead: a token that holds only `pay` reads the resource and cannot create; a token with no scope of
// it (or only an IdP's own names) is asked for purchases:read.
func TestAnyScopeOfAResourceImpliesItsRead(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		_, _, b := f.call("admin|purchases:create purchases:update", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		for _, held := range []string{"purchases:pay", "purchases:update", "purchases:delete", "purchases:restore", "purchases:read"} {
			for _, path := range []string{"/purchases", one} {
				if c, _, b := f.call("u|"+held, "GET", path, ""); c != 200 {
					t.Errorf("%s reads %s: %d %s", held, path, c, b)
				}
			}
		}
		c, h, b := f.call("u|purchases:pay", "POST", "/purchases", `{}`)
		wantScope(t, "pay creates", c, h, b, "purchases:create")
		for _, held := range []string{"", "openid profile", "ledgers:read", "ledgers:pay", "purchases:bogus"} {
			for _, path := range []string{"/purchases", one} {
				c, h, b = f.call("u|"+held, "GET", path, "")
				wantScope(t, "held "+held+" reads "+path, c, h, b, "purchases:read")
			}
		}
		// a write scope does not give a field that is hidden: a Secret is in no answer whatever the token holds. pin is no part of an id
		// or of a time, as "1234" can be.
		v := newScoped(t, mk, []Interface{Strongbox{}})
		_, _, b = v.call("u|strongboxes:create strongboxes:update", "POST", "/strongboxes", `{"name":"a","pin":"`+pin+`"}`)
		if strings.Contains(b, pin) || !strings.Contains(b, `"name"`) {
			t.Errorf("the answer of a create holds the secret: %s", b)
		}
		if c, _, b := v.call("u|strongboxes:update", "GET", "/strongboxes/"+idOf(t, b), ""); c != 200 || strings.Contains(b, pin) {
			t.Errorf("the read of an update scope: %d %s", c, b)
		}
	})
}

// Strongbox has a Secret field.
type Strongbox struct{ Schema }

func (Strongbox) Fields() []Field {
	return []Field{String("name").MaxLen(20), String("pin").MaxLen(20).Secret()}
}

// TestACreateScopeReadsOnlyTheRecordsItsActorCreated: the clerk sees their own order at once and no other, and cannot change it.
func TestACreateScopeReadsOnlyTheRecordsItsActorCreated(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		_, _, b := f.call("boss|purchases:create", "POST", "/purchases", `{}`)
		theirs := "/purchases/" + idOf(t, b)
		c, _, b := f.call("clerk|purchases:create", "POST", "/purchases", `{}`)
		mine := "/purchases/" + idOf(t, b)
		if c != 201 {
			t.Fatalf("the clerk creates: %d %s", c, b)
		}
		if c, _, b := f.call("clerk|purchases:create", "GET", mine, ""); c != 200 {
			t.Errorf("the clerk reads their own: %d %s", c, b)
		}
		if c, _, b := f.call("clerk|purchases:create", "GET", theirs, ""); c != 404 {
			t.Errorf("the clerk reads the boss's: %d %s", c, b)
		}
		_, _, b = f.call("clerk|purchases:create", "GET", "/purchases", "")
		var l struct{ Items []struct{ ID string } }
		if json.Unmarshal([]byte(b), &l) != nil || len(l.Items) != 1 || "/purchases/"+l.Items[0].ID != mine {
			t.Errorf("the clerk lists: %s", b)
		}
		// a create scope reads, it does not change: their own record is a 403 that asks for update, the boss's is a 404
		c, h, b := f.call("clerk|purchases:create", "PATCH", mine, `{"note":"x"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		wantScope(t, "the clerk patches their own", c, h, b, "purchases:update")
		if c, _, b := f.call("clerk|purchases:create", "PATCH", theirs, `{"note":"x"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 404 {
			t.Errorf("the clerk patches the boss's: %d %s", c, b)
		}
		// another scope gives the whole read
		if c, _, b := f.call("clerk|purchases:create purchases:pay", "GET", theirs, ""); c != 200 {
			t.Errorf("a create and a pay read the boss's: %d %s", c, b)
		}
	})
}

// TestAWriteNeedsTheScopeOfItsMove: the route, a raw PATCH of the edge and a plain edit each ask for their own scope; a move and an edit
// need both.
func TestAWriteNeedsTheScopeOfItsMove(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		patch := func(tok, one, body string) (int, http.Header, string) {
			return f.call(tok, "PATCH", one, body, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		}
		one := fresh()
		c, h, b := f.call("u|purchases:update", "POST", one+"/pay", "", "If-Match", `"1"`)
		wantScope(t, "the route without pay", c, h, b, "purchases:pay")
		c, h, b = patch("u|purchases:update", one, `{"status":"paid"}`)
		wantScope(t, "the raw patch of the edge without pay", c, h, b, "purchases:pay")
		c, h, b = patch("u|purchases:pay", one, `{"note":"n"}`)
		wantScope(t, "a plain edit with only pay", c, h, b, "purchases:update")
		c, h, b = patch("u|purchases:pay", one, `{"status":"paid","note":"n"}`)
		wantScope(t, "a move and an edit with only pay", c, h, b, "purchases:update")
		c, h, b = patch("u|purchases:update", one, `{"status":"paid","note":"n"}`)
		wantScope(t, "a move and an edit with only update", c, h, b, "purchases:pay")
		if c, _, b := patch("u|purchases:pay purchases:update", one, `{"status":"paid","note":"n"}`); c != 200 {
			t.Errorf("a move and an edit with both: %d %s", c, b)
		}
		two := fresh()
		if c, _, b := f.call("u|purchases:pay", "POST", two+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Errorf("the route with pay: %d %s", c, b)
		}
		if c, _, b := f.call("u|purchases:delete", "DELETE", two, "", "If-Match", `"2"`); c != 204 {
			t.Errorf("a delete with delete: %d %s", c, b)
		}
		c, h, b = f.call("u|purchases:delete", "POST", two+"/restore", "", "If-Match", `"3"`)
		wantScope(t, "a restore with only delete", c, h, b, "purchases:restore")
		// an item of a batch that lacks its scope rolls the batch back
		c, h, b = f.call("u|purchases:create purchases:update", "POST", "/batch", `{"operations":[{"resource":"purchases","op":"create","body":{}},{"resource":"purchases","op":"delete","id":"`+strings.TrimPrefix(one, "/purchases/")+`","if_match":2}]}`)
		if c != 403 || !strings.Contains(h.Get("WWW-Authenticate"), `scope="purchases:delete"`) {
			t.Errorf("a batch with an item without its scope: %d %s %s", c, h.Get("WWW-Authenticate"), b)
		}
		_, _, b = f.call("admin|purchases:read", "GET", "/purchases", "")
		var l struct{ Items []any }
		_ = json.Unmarshal([]byte(b), &l)
		if len(l.Items) != 1 { // one (two is deleted): the create of the batch was rolled back
			t.Errorf("after the refused batch: %d records %s", len(l.Items), b)
		}
	})
}

// TestTheRuleIsAskedBeforeTheScope: a denial stays a denial, so a token without the scope is not told to ask for it when the rule would
// refuse it anyway; and the control of a move the token lacks the scope for is kept, unless the rule denies it.
func TestTheRuleIsAskedBeforeTheScope(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		controls := func(tok string) string {
			t.Helper()
			c, _, b := f.call(tok, "GET", one, "", "Accept", "application/vnd.z0+json")
			var d struct {
				Controls map[string]any `json:"_controls"`
			}
			if c != 200 || json.Unmarshal([]byte(b), &d) != nil {
				t.Fatalf("GET %s: %d %s", one, c, b)
			}
			var out []string
			for n := range d.Controls {
				out = append(out, n)
			}
			slices.Sort(out)
			return strings.Join(out, " ")
		}
		if got := controls("u|purchases:update"); !strings.Contains(got, "pay") {
			t.Errorf("a token without pay: the control is kept: %s", got)
		}
		orderSeen.Lock()
		orderSeen.deny = "pay"
		orderSeen.Unlock()
		t.Cleanup(func() { orderSeen.Lock(); orderSeen.deny = ""; orderSeen.Unlock() })
		c, _, b := f.call("u|purchases:update", "POST", one+"/pay", "", "If-Match", `"1"`)
		if code, _ := problemOf(b); c != 403 || code != "forbidden" {
			t.Errorf("a denied move of a token without the scope: %d %s", c, b)
		}
		if got := controls("u|purchases:update"); strings.Contains(got, "pay") {
			t.Errorf("a denied move is hidden whatever the scope: %s", got)
		}
	})
}

// TestTheScopeCheckHoldsOnMCP: the hop of /mcp to the API keeps the token's scopes, so a tool is refused as the route is.
func TestTheScopeCheckHoldsOnMCP(t *testing.T) {
	f := newAuth(t, scopeToken, []Interface{Purchase{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, base64.RawURLEncoding.EncodeToString([]byte("u|purchases:read")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href := hrefOf(t, cs, "/purchases")
	if got := refusedRun(t, cs, map[string]any{"href": href, "control": "create", "input": map[string]any{}}); got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "purchases:create" {
		t.Errorf("the refusal: %v", got)
	}
}

type badAction struct{ Schema }

func (badAction) Fields() []Field        { return []Field{String("name")} }
func (badAction) ScopeActions() []string { return []string{"update"} }

// TestAScopeActionIsNoOperationOrMove: a ScopeActions name that every resource already has would give two actions one scope.
func TestAScopeActionIsNoOperationOrMove(t *testing.T) {
	if _, err := Scopes([]Interface{badAction{}}); err == nil || !strings.Contains(err.Error(), `action "update"`) {
		t.Fatalf("err = %v, want the refusal of the action", err)
	}
}

// TestAScopeRefusalOfAQuestionIsAnsweredAsTheAPIDoes: only a refusal for scopes is written.
func TestAScopeRefusalOfAQuestionIsAnsweredAsTheAPIDoes(t *testing.T) {
	r := httptest.NewRequest("POST", "/x", nil)
	for _, err := range []error{nil, ErrForbidden, &model.Refusal{Resource: "x"}} {
		w := httptest.NewRecorder()
		if WriteInsufficientScope(w, r, err) || w.Body.Len() > 0 {
			t.Errorf("%v: written", err)
		}
	}
	w := httptest.NewRecorder()
	r = r.WithContext(rest.WithMetadata(r.Context(), "https://a.test/meta"))
	if !WriteInsufficientScope(w, r, &model.Refusal{Resource: "x", Scopes: []string{"xs:go"}}) || w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), `"scope":"xs:go"`) ||
		w.Header().Get("WWW-Authenticate") != `Bearer error="insufficient_scope", scope="xs:go", resource_metadata="https://a.test/meta"` {
		t.Errorf("%d %v %s", w.Code, w.Header(), w.Body)
	}
}
