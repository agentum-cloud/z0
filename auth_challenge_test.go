// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// AskedTwice's hook asks by the note of the record: "ask-r" on a plain edit asks for the scope r (until the token holds it), "ask-x" on a
// create asks for x:y, "many" asks for 33 scopes (the hook's InsufficientScope, S32: a rule no longer asks); its rows (askedRows) deny the
// plain edit of the note "deny".
type AskedTwice struct{ Schema }

func (AskedTwice) Fields() []Field {
	return []Field{Enum("status").Values("open", "closed").Default("open"), String("note").MaxLen(50).Optional()}
}
func (AskedTwice) Actions() []Action {
	return []Action{Act("close").Sets("status", "closed").From("open")}
}
func (AskedTwice) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		p, _ := PrincipalFrom(ctx)
		lacks := func(s ...string) error {
			for _, v := range s {
				if !slices.Contains(p.Scopes, v) {
					return InsufficientScope(s...)
				}
			}
			return nil
		}
		note, _ := rec["note"].(string)
		switch {
		case note == "ask-x":
			return lacks("x:y")
		case note == "offline" || note == "openid": // index-34
			if note == "offline" {
				note = "offline_access"
			}
			return lacks("x:y", note)
		case note == "many":
			var s []string
			for i := range 33 { // more than a challenge may name
				s = append(s, fmt.Sprintf("s:%d", i))
			}
			return lacks(s...)
		case (req.Op == OpPatch || req.Op == OpUpdate) && note == "ask-r":
			return lacks("r")
		}
		return nil
	}
}

// TestOneChallengeNamesEveryScope: MCP authorization, index-38. One 403 names every built-in scope the token lacks for the write (a move
// and an edit: both); a hook that asks for scopes is asked first and its refusal names its own (it must name them all); over 32 it is a
// plain 403, never cut short.
func TestOneChallengeNamesEveryScope(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{AskedTwice{}})
		_, _, b := f.call("admin|asked_twices:create", "POST", "/asked_twices", `{}`)
		one := "/asked_twices/" + idOf(t, b)
		patch := func(tok, body string) (int, string, string) {
			c, h, b := f.call(tok, "PATCH", one, body, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
			return c, h.Get("WWW-Authenticate"), b
		}
		want := func(what, scope string, c int, ch, body string) {
			t.Helper()
			if code, sc := problemOf(body); c != 403 || code != "insufficient_scope" || sc != scope || !strings.Contains(ch, `scope="`+scope+`", resource_metadata=`) {
				t.Errorf("%s: want one challenge for %q, got %d %s %q", what, scope, c, body, ch)
			}
		}
		plain := func(what string, c int, ch, body string) {
			t.Helper()
			if code, sc := problemOf(body); c != 403 || code != "forbidden" || sc != "" || ch != "" {
				t.Errorf("%s: want a plain 403, got %d %s %q", what, c, body, ch)
			}
		}
		c, ch, b := patch("u|asked_twices:read", `{"status":"closed","note":"n"}`)
		want("a move and an edit with neither scope", "asked_twices:close asked_twices:update", c, ch, b)
		// the hook runs before the check of the token (S32: no rule is asked in Go any more): its refusal names its own scopes, and the
		// built-in ones are asked once it passes, so the step-up of a hook that asks takes two rounds
		c, ch, b = patch("u|asked_twices:read asked_twices:update", `{"status":"closed","note":"ask-r"}`)
		want("the hook's scope comes first", "r", c, ch, b)
		c, ch, b = patch("u|asked_twices:read asked_twices:update r", `{"status":"closed","note":"ask-r"}`)
		want("then the built-in one", "asked_twices:close", c, ch, b)
		c, h, b := f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"ask-x"}`)
		want("a hook's scope", "x:y", c, h.Get("WWW-Authenticate"), b)
		c, h, b = f.call("u|asked_twices:read x:y", "POST", "/asked_twices", `{"note":"ask-x"}`)
		want("then the built-in one on a create", "asked_twices:create", c, h.Get("WWW-Authenticate"), b)
		c, h, b = f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"many"}`)
		plain("33 scopes", c, h.Get("WWW-Authenticate"), b)
		for _, note := range []string{"offline", "openid"} { // index-34: never in a challenge, alone or beside others
			c, h, b = f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"`+note+`"}`)
			plain("a rule that asks for "+note, c, h.Get("WWW-Authenticate"), b)
		}
		c, ch, b = patch("u|asked_twices:read", `{"status":"closed","note":"deny"}`)
		plain("one ask denies", c, ch, b)
		if c, _, b := patch("u|asked_twices:close asked_twices:update r", `{"status":"closed","note":"ask-r"}`); c != 200 {
			t.Errorf("with every scope of the challenge: %d %s", c, b)
		}
	})
}

// TestTheResourceScopesAreInEveryChallengeAndMetadata: MCP authorization, index-12 and -34. With WithResourceScopes every 401 asks
// for them and both metadata documents list them; without it neither says a word of scopes.
func TestTheResourceScopesAreInEveryChallengeAndMetadata(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		opts   []Option
		scopes []string
	}{
		{"with", []Option{WithResourceScopes("orders:read", "orders:pay")}, []string{"orders:read", "orders:pay"}},
		{"without", nil, nil},
	} {
		f := newAuth(t, nil, []Interface{Order{}}, c.opts...)
		want := ""
		if c.scopes != nil {
			want = `scope="orders:read orders:pay", `
		}
		for _, path := range []string{"/mcp", "/orders"} {
			meta := authMeta
			if path == "/mcp" {
				meta += "/mcp"
			}
			for _, r := range []struct {
				method string
				hdr    []string
				status int
				ch     string
			}{
				{"GET", nil, 401, `Bearer ` + want + `resource_metadata="` + meta + `"`},
				{"POST", bearerOf("nonsense"), 401, `Bearer error="invalid_token", ` + want + `resource_metadata="` + meta + `"`},
				{"POST", bearerOf("a b"), 400, `Bearer error="invalid_request", resource_metadata="` + meta + `"`},
			} {
				w := f.do(r.method, path, r.hdr...)
				if w.Code != r.status || w.Header().Get("WWW-Authenticate") != r.ch {
					t.Errorf("%s: %s %s %v: %d %q, want %d %q", c.name, r.method, path, r.hdr, w.Code, w.Header().Get("WWW-Authenticate"), r.status, r.ch)
				}
			}
		}
		for _, doc := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
			var m map[string]any
			w := f.do("GET", doc)
			if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
				t.Fatalf("%s: %s: %v %s", c.name, doc, err, w.Body)
			}
			got, has := m["scopes_supported"]
			if has != (c.scopes != nil) || has && fmt.Sprint(got) != fmt.Sprint(c.scopes) {
				t.Errorf("%s: %s: scopes_supported %v, want %v", c.name, doc, got, c.scopes)
			}
		}
	}
	// a visitor is asked for the same
	f := newAuth(t, nil, []Interface{Article{}}, WithAnonymous(), WithResourceScopes("articles:create"))
	if w := f.do("POST", "/articles"); w.Code != 401 || w.Header().Get("WWW-Authenticate") != `Bearer scope="articles:create", resource_metadata="`+authMeta+`"` {
		t.Errorf("a visitor writes: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
}

// TestResourceScopesAreCheckedAtStart: index-34, neither offline_access nor openid is a requirement of a resource.
func TestResourceScopesAreCheckedAtStart(t *testing.T) {
	t.Parallel()
	many := make([]string, 33)
	for i := range many {
		many[i] = fmt.Sprintf("s:%d", i)
	}
	ok := func(context.Context, string) (Principal, error) { return Principal{}, nil }
	auth := WithAuth(authRes, ok, "https://idp.example.com")
	for _, c := range []struct {
		opts []Option
		want string
	}{
		{[]Option{auth, WithResourceScopes()}, "no scope"},
		{[]Option{auth, WithResourceScopes("a", "offline_access")}, "offline_access"},
		{[]Option{auth, WithResourceScopes("openid")}, "openid"},
		{[]Option{auth, WithResourceScopes("a b")}, "not a scope"},
		{[]Option{auth, WithResourceScopes(`a"b`)}, "not a scope"},
		{[]Option{auth, WithResourceScopes("")}, "not a scope"},
		{[]Option{auth, WithResourceScopes("a"), WithResourceScopes("b")}, "twice"},
		{[]Option{WithResourceScopes("a")}, "needs WithAuth"},
		{[]Option{auth, WithResourceScopes("a", "b", "a")}, `"a" is named twice`},
		{[]Option{auth, WithResourceScopes(many...)}, "more than 32"},
	} {
		_, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), append([]Option{InMemory()}, c.opts...)...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) || exitCode(err) != 2 {
			t.Errorf("%q: %v", c.want, err)
		}
	}
	if _, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), InMemory(), auth, WithResourceScopes(many[:32]...))...); err != nil {
		t.Errorf("32 scopes: %v", err)
	}
}
