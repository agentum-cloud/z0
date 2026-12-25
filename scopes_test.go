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
type scoped struct {
	url string
	app *App
}

func newScoped(t *testing.T, mk appMaker, schemas []Interface, opts ...Option) *scoped {
	t.Helper()
	a, ts := mk(t, schemas, append([]Option{WithAuth(authRes, scopeToken, "https://idp.example.com")}, opts...)...)
	return &scoped{ts.URL, a}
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

// TestTheScopeNamesComeFromTheSchema: one scope per action endpoint and the ones a schema declares, listable from Go, and "read" cannot be a move.
//
//testhygiene:serial writes wrongMoves, package state other tests share
func TestTheScopeNamesComeFromTheSchema(t *testing.T) {
	wrongMoves = nil // the moves of Wrong are a package global: start clean and leave it clean, so a second run (-count) sees no move
	t.Cleanup(func() { wrongMoves = nil })
	got, err := Scopes([]Interface{Purchase{}, Ledger{}})
	want := []string{
		"purchases:list", "purchases:create", "purchases:read", "purchases:update", "purchases:patch", "purchases:delete", "purchases:restore", "purchases:erase", "purchases:pay", "purchases:ship", "purchases:cancel", "purchases:reopen",
		"billing:audit", // the one Purchase declares by Scopes(): it follows the names of its resource
		"ledgers:list", "ledgers:create", "ledgers:read", "ledgers:update", "ledgers:patch", "ledgers:delete", "ledgers:restore", "ledgers:erase",
		// core's outbox_message, in every app: read only, so list, read, and its two actions
		"outbox_messages:list", "outbox_messages:read", "outbox_messages:retry", "outbox_messages:discard",
		// core's two decision resources, in every app
		"decisions:list", "decisions:create", "decisions:read", "decisions:update", "decisions:patch", "decisions:delete", "decisions:restore", "decisions:erase", "decisions:activate", "decisions:evaluate",
		// a version is Immutable: no :update and no :restore, as its catalogue has no such row
		"decision_versions:list", "decision_versions:create", "decision_versions:read", "decision_versions:delete", "decision_versions:erase",
		// core's seven flow resources; a task is Immutable
		"flows:list", "flows:create", "flows:read", "flows:update", "flows:patch", "flows:delete", "flows:restore", "flows:erase", "flows:activate",
		"flow_versions:list", "flow_versions:create", "flow_versions:read", "flow_versions:delete", "flow_versions:erase",
		"flow_runs:list", "flow_runs:create", "flow_runs:read", "flow_runs:update", "flow_runs:patch", "flow_runs:delete", "flow_runs:restore", "flow_runs:erase",
		"flow_runs:retry", "flow_runs:pause", "flow_runs:resume", "flow_runs:compensate", "flow_runs:terminate", "flow_runs:settle",
		"flow_steps:list", "flow_steps:create", "flow_steps:read", "flow_steps:update", "flow_steps:patch", "flow_steps:delete", "flow_steps:restore", "flow_steps:erase",
		"flow_waits:list", "flow_waits:create", "flow_waits:read", "flow_waits:update", "flow_waits:patch", "flow_waits:delete", "flow_waits:restore", "flow_waits:erase",
		"flow_scans:list", "flow_scans:create", "flow_scans:read", "flow_scans:update", "flow_scans:patch", "flow_scans:delete", "flow_scans:restore", "flow_scans:erase",
		"flow_tasks:list", "flow_tasks:create", "flow_tasks:read", "flow_tasks:delete", "flow_tasks:erase",
		// core's two approval resources; an approval is Immutable: no :update and no :restore
		"approval_requests:list", "approval_requests:create", "approval_requests:read", "approval_requests:update", "approval_requests:patch", "approval_requests:delete", "approval_requests:restore", "approval_requests:erase", "approval_requests:cancel",
		"approvals:list", "approvals:create", "approvals:read", "approvals:delete", "approvals:erase",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("the scopes: %v, %v; want %v", got, err, want)
	}
	if _, err := Scopes([]Interface{Wrong{}}); err != nil {
		t.Errorf("a schema with no move: %v", err)
	}
	wrongMoves = []Action{Act("read").Sets("s", "b").From("a")}
	if _, err := Scopes([]Interface{Wrong{}}); err == nil || !strings.Contains(err.Error(), "the name is one of the operations") {
		t.Errorf("a move called read: %v", err)
	}
}

// Chronicle is Immutable: created, read and deleted, never written.
type Chronicle struct{ Schema }

func (Chronicle) Fields() []Field { return []Field{String("text").MaxLen(50)} }
func (Chronicle) Immutable() bool { return true }

// TestAnImmutableResourceListsTheScopesOfItsOperations: the names of Scopes are the scopes of the rows Operations assembles, for every
// resource (an Immutable one has no :update and no :restore, and no row asks for them).
func TestAnImmutableResourceListsTheScopesOfItsOperations(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Chronicle{}, Purchase{}}
	names, err := Scopes(schemas)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range []struct{ name, plural string }{{"chronicle", "chronicles"}, {"decision_version", "decision_versions"}, {"flow_version", "flow_versions"}, {"purchase", "purchases"}} {
		var listed, used []string
		for _, n := range names {
			if strings.HasPrefix(n, res.plural+":") {
				listed = append(listed, n)
			}
		}
		for _, o := range ops {
			if o.Resource == res.name && !slices.Contains(used, o.Scope) {
				used = append(used, o.Scope)
			}
		}
		slices.Sort(listed)
		slices.Sort(used)
		if !slices.Equal(listed, used) {
			t.Errorf("%s: Scopes lists %v, its operations ask for %v", res.name, listed, used)
		}
	}
}

// TestTheScopeCheckIsPerToken: a token whose Principal.CheckScopes is false and that holds no name of the catalogue is not checked, one whose
// CheckScopes is true is (scopes_auto_test.go: one that holds a name of the catalogue is too). A request with no principal is never checked.
func TestTheScopeCheckIsPerToken(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		if c, _, b := f.call("n-u|openid profile", "POST", "/purchases", `{}`); c != 201 {
			t.Errorf("a token with no name of the catalogue creates when its Principal does not ask to be checked: %d %s", c, b)
		}
		c, h, b := f.call("u|purchases:read", "POST", "/purchases", `{}`)
		wantScope(t, "a token that asks to be checked", c, h, b, "purchases:create")
		if c, _, b := f.call("u|purchases:create", "POST", "/purchases", `{}`); c != 201 {
			t.Errorf("a create with its scope: %d %s", c, b)
		}
		// no principal, no check: an App with no WithAuth
		_, ts := postgresApp(t, []Interface{Purchase{}})
		if c, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`); c != 201 {
			t.Errorf("no principal: %d %s", c, b)
		}
	})
}

// TestScopeExactName: a scope admits an operation only by its exact name `<plural>:<op>` (round table 56 #7). Only purchases:read
// reads; a `pay` token reads nothing and cannot create; a `create` token answers 201 with its record and then reads nothing, its own
// records included; a token with no scope of it (or only an IdP's own names) is asked for purchases:read.
func TestScopeExactName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		_, _, b := f.call("admin|purchases:create purchases:update", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		// the list asks purchases:list and the get purchases:read: neither opens the other
		reads := []struct{ path, scope string }{{"/purchases", "purchases:list"}, {one, "purchases:read"}}
		for _, rd := range reads {
			if c, _, b := f.call("u|"+rd.scope, "GET", rd.path, ""); c != 200 {
				t.Errorf("%s reads %s: %d %s", rd.scope, rd.path, c, b)
			}
		}
		c, h, b := f.call("u|purchases:pay", "POST", "/purchases", `{}`)
		wantScope(t, "pay creates", c, h, b, "purchases:create")
		for _, held := range []string{"", "openid profile", "ledgers:read", "ledgers:list", "ledgers:pay", "purchases:bogus",
			"purchases:pay", "purchases:update", "purchases:patch", "purchases:delete", "purchases:restore", "purchases:create", "purchases:list", "purchases:read"} {
			for _, rd := range reads {
				if held == rd.scope {
					continue
				}
				c, h, b = f.call("u|"+held, "GET", rd.path, "")
				wantScope(t, "held "+held+" reads "+rd.path, c, h, b, rd.scope)
			}
		}
		// a create answers 201 with its record under the exact check; reading it again needs purchases:read
		c, _, b = f.call("clerk|purchases:create", "POST", "/purchases", `{}`)
		mine := "/purchases/" + idOf(t, b)
		if c != 201 || !strings.Contains(b, `"status"`) {
			t.Fatalf("the clerk creates: %d %s", c, b)
		}
		for _, rd := range []struct{ path, scope string }{{"/purchases", "purchases:list"}, {mine, "purchases:read"}} {
			c, h, b = f.call("clerk|purchases:create", "GET", rd.path, "")
			wantScope(t, "the clerk reads "+rd.path, c, h, b, rd.scope)
		}
		if c, _, b := f.call("clerk|purchases:create purchases:read", "GET", mine, ""); c != 200 {
			t.Errorf("the clerk with the read: %d %s", c, b)
		}
		// no scope gives a field that is hidden: a Secret is in no answer whatever the token holds. pin is no part of an id or of a
		// time, as "1234" can be.
		v := newScoped(t, mk, []Interface{Strongbox{}})
		_, _, b = v.call("u|strongboxes:create strongboxes:update", "POST", "/strongboxes", `{"name":"a","pin":"`+pin+`"}`)
		if strings.Contains(b, pin) || !strings.Contains(b, `"name"`) {
			t.Errorf("the answer of a create holds the secret: %s", b)
		}
		if c, _, b := v.call("u|strongboxes:read", "GET", "/strongboxes/"+idOf(t, b), ""); c != 200 || strings.Contains(b, pin) {
			t.Errorf("the read of a read scope: %d %s", c, b)
		}
	})
}

// Strongbox has a Secret field.
type Strongbox struct{ Schema }

func (Strongbox) Fields() []Field {
	return []Field{String("name").MaxLen(20), String("pin").MaxLen(20).Secret()}
}

// TestAWriteNeedsTheScopeOfItsMove: the route, a raw PATCH of the edge and a plain edit each ask for their own scope; a move and an edit
// need both.
func TestAWriteNeedsTheScopeOfItsMove(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		patch := func(tok, one, body string) (int, http.Header, string) {
			return f.call(tok, "PATCH", one, body, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		}
		one := fresh()
		c, h, b := f.call("u|purchases:read purchases:patch", "POST", one+"/pay", "", "If-Match", `"1"`)
		wantScope(t, "the route without pay", c, h, b, "purchases:pay")
		c, h, b = patch("u|purchases:read purchases:patch", one, `{"status":"paid"}`)
		wantScope(t, "the raw patch of the edge without pay", c, h, b, "purchases:pay")
		c, h, b = patch("u|purchases:read purchases:pay", one, `{"note":"n"}`)
		wantScope(t, "a plain edit with only pay", c, h, b, "purchases:patch")
		c, h, b = patch("u|purchases:read purchases:pay", one, `{"status":"paid","note":"n"}`)
		wantScope(t, "a move and an edit with only pay", c, h, b, "purchases:patch")
		c, h, b = patch("u|purchases:read purchases:patch", one, `{"status":"paid","note":"n"}`)
		wantScope(t, "a move and an edit with only patch", c, h, b, "purchases:pay")
		// the PUT is the edit of the whole record and has its own name: purchases:update does not open a PATCH
		c, h, b = patch("u|purchases:read purchases:pay purchases:update", one, `{"note":"n"}`)
		wantScope(t, "a plain edit with update, not patch", c, h, b, "purchases:patch")
		if c, _, b := patch("u|purchases:read purchases:pay purchases:patch", one, `{"status":"paid","note":"n"}`); c != 200 {
			t.Errorf("a move and an edit with both: %d %s", c, b)
		}
		two := fresh()
		if c, _, b := f.call("u|purchases:read purchases:pay", "POST", two+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Errorf("the route with pay: %d %s", c, b)
		}
		if c, _, b := f.call("u|purchases:read purchases:delete", "DELETE", two, "", "If-Match", `"2"`); c != 204 {
			t.Errorf("a delete with delete: %d %s", c, b)
		}
		c, h, b = f.call("u|purchases:read purchases:delete", "POST", two+"/restore", "", "If-Match", `"3"`)
		wantScope(t, "a restore with only delete", c, h, b, "purchases:restore")
		// an item of a batch that lacks its scope rolls the batch back
		c, h, b = f.call("u|purchases:create purchases:read purchases:update", "POST", "/batch", `{"operations":[{"resource":"purchases","op":"create","body":{}},{"resource":"purchases","op":"delete","id":"`+strings.TrimPrefix(one, "/purchases/")+`","if_match":2}]}`)
		if c != 403 || !strings.Contains(h.Get("WWW-Authenticate"), `scope="purchases:delete"`) {
			t.Errorf("a batch with an item without its scope: %d %s %s", c, h.Get("WWW-Authenticate"), b)
		}
		_, _, b = f.call("admin|purchases:list", "GET", "/purchases", "")
		var l struct{ Items []any }
		_ = json.Unmarshal([]byte(b), &l)
		if len(l.Items) != 1 { // one (two is deleted): the create of the batch was rolled back
			t.Errorf("after the refused batch: %d records %s", len(l.Items), b)
		}
	})
}

// TestAWriteReadsItsTargetUnderItsOwnScope: the read a write makes to find its record is covered by the scope of the write (one action, one
// scope): a token holding only purchases:delete, :patch or :update does that write and still cannot GET the record (purchases:read). A
// token that holds purchases:read but not the scope of the write is told which one it lacks when the rows let it get the record (one that
// holds neither is told nothing: the next test), and the record is not found when the rows hide it.
func TestAWriteReadsItsTargetUnderItsOwnScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		writes := []struct{ scope, method, body string }{
			{"purchases:delete", "DELETE", ""},
			{"purchases:patch", "PATCH", `{"note":"n"}`},
			{"purchases:update", "PUT", `{"note":"n"}`},
		}
		do := func(tok, method, one, body string) (int, http.Header, string) {
			return f.call(tok, method, one, body, "If-Match", `"1"`, "Content-Type", map[bool]string{true: "application/merge-patch+json", false: "application/json"}[method == "PATCH"])
		}
		for _, w := range writes {
			one := fresh()
			if c, _, b := do("u|"+w.scope, w.method, one, w.body); c != 200 && c != 204 {
				t.Errorf("%s alone: %d %s", w.scope, c, b)
			}
			wantScopeOf := func(what string, tok string) {
				c, h, b := f.call(tok, "GET", one, "")
				wantScope(t, what, c, h, b, "purchases:read")
			}
			wantScopeOf(w.scope+" alone reads nothing", "u|"+w.scope)
			// a token that holds :read but not the scope of the write is told which one it lacks; one that holds neither is told nothing
			c, h, b := do("u|purchases:read", w.method, fresh(), w.body)
			wantScope(t, w.method+" with only :read", c, h, b, w.scope)
			if c, _, b := do("u|purchases:list", w.method, fresh(), w.body); c != 404 {
				t.Errorf("%s without %s or :read: %d %s", w.method, w.scope, c, b)
			}
		}
		// a token that holds EVERY scope the write asks is told what the rows say, without :read: the rows deny the write and let the get through,
		// so the answer is their 403 naming the refusing row, never the 404 of a read that is checked
		activate(t, f.app, ownerBearer, Purchase{}, `[`+denyRow("patch")+`,`+denyRow("delete")+`,`+allowRow+`]`)
		for _, w := range writes[:2] { // delete, patch
			if c, _, b := do("u|"+w.scope, w.method, fresh(), w.body); c != 403 || !strings.Contains(b, "deny-"+strings.TrimPrefix(w.scope, "purchases:")) {
				t.Errorf("%s alone, the rows deny it and allow the get: %d %s, want the 403 naming its row", w.scope, c, b)
			}
		}
		// the first ask only is not enough: a move with another edit asks purchases:pay and purchases:patch; a token that holds the first and
		// not the second, and no :read, is told nothing (404), though the rows would let it get the record
		activate(t, f.app, ownerBearer, Purchase{}, `[`+allowRow+`]`)
		for tok, want := range map[string]int{"u|purchases:pay": 404, "u|purchases:patch": 404, "u|purchases:pay purchases:patch": 200} {
			if c, _, b := do(tok, "PATCH", fresh(), `{"status":"paid","note":"n"}`); c != want {
				t.Errorf("a move and an edit with %q: %d %s, want %d", tok, c, b, want)
			}
		}
		// the rows hide the record from a get and refuse the write: not found, whatever the token holds
		activate(t, f.app, ownerBearer, Purchase{}, `[`+denyRow("get")+`,`+denyRow("delete")+`,`+denyRow("patch")+`,`+denyRow("update")+`,`+allowRow+`]`)
		for _, w := range writes {
			if c, _, b := do("u|"+w.scope, w.method, fresh(), w.body); c != 404 {
				t.Errorf("%s alone on a record the rows hide: %d %s", w.scope, c, b)
			}
		}
	})
}

// TestATokenWithNoScopeOfTheResourceLearnsNothingFromAWrite: the read a write makes under its own scope is made only for a token that passes
// the scope check of every ask of the write. A checked token that holds no scope of purchases gets the one 404 on a write whether the id is
// live (a new one, a paid one: the scope named by a refusal would tell the state) or absent, and whether the rows allow the write or deny it.
func TestATokenWithNoScopeOfTheResourceLearnsNothingFromAWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return idOf(t, b)
		}
		paid := fresh()
		if c, _, b := f.call("admin|purchases:pay", "POST", "/purchases/"+paid+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("pay: %d %s", c, b)
		}
		ids := map[string]string{"a new record": fresh(), "a paid record": paid, "an absent id": "00000000-0000-4000-8000-000000000000"}
		writes := []struct{ method, suffix, body string }{
			{"PATCH", "", `{"note":"n"}`}, {"PUT", "", `{"note":"n"}`}, {"DELETE", "", ""}, {"POST", "/pay", ""}, {"POST", "/ship", ""}, {"POST", "/reopen", `{"status":"new"}`},
		}
		round := func(when string) {
			for _, w := range writes {
				for what, id := range ids {
					c, _, b := f.call("u|claims:read", w.method, "/purchases/"+id+w.suffix, w.body, "If-Match", `"1"`, "Content-Type", map[bool]string{true: "application/merge-patch+json", false: "application/json"}[w.method == "PATCH"])
					if code, _ := problemOf(b); c != 404 || code != "not_found" {
						t.Errorf("%s: %s %s on %s: %d %s", when, w.method, w.suffix, what, c, b)
					}
				}
			}
		}
		round("the rows allow")
		activate(t, f.app, ownerBearer, Purchase{}, `[`+denyRow("patch")+`,`+denyRow("update")+`,`+denyRow("delete")+`,`+denyRow("pay")+`,`+denyRow("ship")+`,`+denyRow("reopen")+`,`+allowRow+`]`)
		round("the rows deny")
		// a token that holds :read is told what the rows say
		if c, _, b := f.call("u|purchases:read", "PATCH", "/purchases/"+ids["a new record"], `{"note":"n"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 403 {
			t.Errorf("a token with :read, the rows deny: %d %s", c, b)
		}
	})
}

// TestANewReferenceAsksTheScopeOfItsTargetsRead: a write that names a record anew (a Ref it sets) asks the token for the :read of the target's
// resource as well as the rows (check A), so a token that may not read customers cannot probe which ids exist by creating an invoice: its
// answer is the one an absent target gets.
func TestANewReferenceAsksTheScopeOfItsTargetsRead(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Customer{}, Invoice{}})
		_, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"c"}`)
		body := func(id string) string { return `{"total":1,"customer_id":"` + id + `"}` }
		cAbsent, _, bAbsent := f.call("u|invoices:create customers:read", "POST", "/invoices", body("00000000-0000-4000-8000-000000000000"))
		codeAbsent, _ := problemOf(bAbsent)
		if cAbsent != 400 || codeAbsent != "unknown_reference" {
			t.Fatalf("an absent target: %d %s", cAbsent, bAbsent)
		}
		c, _, b2 := f.call("u|invoices:create", "POST", "/invoices", body(idOf(t, b)))
		if code, _ := problemOf(b2); c != cAbsent || code != codeAbsent {
			t.Errorf("a target the token may not read: %d %s, want what an absent target gets: %d %s", c, b2, cAbsent, bAbsent)
		}
		if c, _, b3 := f.call("u|invoices:create customers:read", "POST", "/invoices", body(idOf(t, b))); c != 201 {
			t.Errorf("a target the token may read: %d %s", c, b3)
		}
	})
}

// TestTheRuleIsAskedBeforeTheScope: a denial stays a denial, so a token without the scope is not told to ask for it when the rule would
// refuse it anyway; and the control of a move the token lacks the scope for is kept, unless the rule denies it.
func TestTheRuleIsAskedBeforeTheScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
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
		if got := controls("u|purchases:read purchases:update"); !strings.Contains(got, "pay") {
			t.Errorf("a token without pay: the control is kept: %s", got)
		}
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		c, _, b := f.call("u|purchases:read purchases:update", "POST", one+"/pay", "", "If-Match", `"1"`)
		if code, _ := problemOf(b); c != 403 || code != "forbidden" {
			t.Errorf("a denied move of a token without the scope: %d %s", c, b)
		}
		if got := controls("u|purchases:read purchases:update"); strings.Contains(got, "pay") {
			t.Errorf("a denied move is hidden whatever the scope: %s", got)
		}
	})
}

// TestTheScopeCheckHoldsOnMCP: the hop of /mcp to the API keeps the token's scopes, so a tool is refused as the route is.
func TestTheScopeCheckHoldsOnMCP(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeToken, []Interface{Purchase{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, base64.RawURLEncoding.EncodeToString([]byte("u|purchases:list purchases:read")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href := hrefOf(t, cs, "/purchases")
	if got := refusedRun(t, cs, map[string]any{"href": href, "control": "create", "input": map[string]any{}}); got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "purchases:create" {
		t.Errorf("the refusal: %v", got)
	}
}

// TestAScopeRefusalOfAQuestionIsAnsweredAsTheAPIDoes: only a refusal for scopes is written.
func TestAScopeRefusalOfAQuestionIsAnsweredAsTheAPIDoes(t *testing.T) {
	t.Parallel()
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
