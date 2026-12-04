// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// AskedTwice's rule asks by Old/New note: "ask-r" on a plain edit asks for the scope r (until the token holds it), "ask-x" on a create
// asks for x:y, "many" asks for 32 scopes, "deny" denies the plain edit.
type AskedTwice struct{ Schema }

func (AskedTwice) Fields() []Field {
	return []Field{Enum("status").Values("open", "closed").Default("open"), String("note").MaxLen(50).Optional()}
}
func (AskedTwice) Moves() []Move { return []Move{MoveTo("close", "status", "closed").From("open")} }
func (AskedTwice) Policy() Rule {
	return func(ctx context.Context, _ Reader, req Request) (Decision, error) {
		p, _ := PrincipalFrom(ctx)
		lacks := func(s ...string) (Decision, error) {
			for _, v := range s {
				if !HoldsScope(p.Scopes, v) {
					return Decision{}, InsufficientScope(s...)
				}
			}
			return Allow(), nil
		}
		note, _ := req.New["note"].(string)
		switch {
		case req.Op == OpList && HoldsScope(p.Scopes, "ask:list"):
			return lacks("x:y")
		case note == "ask-x":
			return lacks("x:y")
		case note == "many":
			var s []string
			for i := range 32 {
				s = append(s, fmt.Sprintf("s:%d", i))
			}
			return lacks(s...)
		case req.Move == "" && (req.Op == OpPatch || req.Op == OpUpdate) && note == "ask-r":
			return lacks("r")
		case req.Move == "" && (req.Op == OpPatch || req.Op == OpUpdate) && note == "deny":
			return Deny(), nil
		}
		return Allow(), nil
	}
}

// TestOneChallengeNamesEveryScope: MCP authorization, index-38 (law L116). Every rule of the write is asked before any token check,
// and one 403 names the rules' scopes and then every built-in scope the token lacks; over 32 it is a plain 403, never cut short.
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
		c, ch, b = patch("u|asked_twices:update", `{"status":"closed","note":"ask-r"}`)
		want("the second ask's rule scope comes first", "r asked_twices:close", c, ch, b)
		c, h, b := f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"ask-x"}`)
		want("a rule's scope and the built-in one", "x:y asked_twices:create", c, h.Get("WWW-Authenticate"), b)
		c, h, b = f.call("u|ask:list", "GET", "/asked_twices", "")
		want("a read", "x:y asked_twices:read", c, h.Get("WWW-Authenticate"), b)
		c, h, b = f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"many"}`)
		plain("33 scopes", c, h.Get("WWW-Authenticate"), b)
		c, ch, b = patch("u|asked_twices:read", `{"status":"closed","note":"deny"}`)
		plain("one ask denies", c, ch, b)
		if c, _, b := patch("u|asked_twices:close asked_twices:update r", `{"status":"closed","note":"ask-r"}`); c != 200 {
			t.Errorf("with every scope of the challenge: %d %s", c, b)
		}
	})
}
