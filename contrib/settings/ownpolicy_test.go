// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// Setting is an app's own type over the module's. As it is, it has a Policy of its own that allows everyone (an app that puts Casbin or
// roles on it); while ownHook is set it keeps the module's Policy and has a Hook of its own that checks nothing.
type Setting struct{ settings.Setting }

// ownHook is a variable of the package because z0 asks a zero value of the type for its Policy and Hook.
var ownHook bool

func (s Setting) Policy() z0.Rule {
	if ownHook {
		return s.Setting.Policy()
	}
	return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
}

func (s Setting) Hook() z0.Hook {
	if ownHook {
		return func(context.Context, z0.Request, map[string]any) error { return nil }
	}
	return s.Setting.Hook()
}

func ownApp(t *testing.T) string {
	t.Helper()
	app, err := z0.New([]z0.Interface{Setting{}}, append(settings.Options(),
		z0.WithSettings(rate, fixed, hosts), z0.InMemory(), z0.WithAuth(aud, verifyAll, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return ts.URL
}

// The checks of the Hook hold whatever Rule the app runs: a caller without the scopes gets one refusal for every key and value, and a
// caller the Rule lets through still cannot put a high-impact value in force, go out of bounds or store a startup key.
func TestTheHookHoldsUnderAnyPolicy(t *testing.T) {
	url := ownApp(t)
	writes := []string{
		`{"key":"shop.api.rate","value":"77","status":"active","proposal":"none"}`,
		`{"key":"shop.api.fixed","value":"100000","status":"active"}`,
		`{"key":"z0.http.listen","value":"\"x\"","status":"active"}`,
		`{"key":"shop.net.hosts","value":"\"zzz\"","status":"active"}`,
		`{"key":"shop.net.hosts","value":"\"` + secret + `\"","status":"active"}`,
		`{"key":"shop.net.nothing","value":"7"}`,
	}
	for _, tok := range []string{"none", "reader"} { // no scope to write: a Redacted key and an unknown one are asked the same
		first := ""
		for _, w := range writes {
			code, out := do(t, url, tok, "POST", "/settings", w)
			got := fmt.Sprintf("%d %s", code, out)
			if code == 201 || strings.Contains(out, secret) || strings.Contains(out, "shop.") {
				t.Errorf("%s POST %s: %s", tok, w, got)
			}
			if first == "" {
				first = got
			} else if got != first {
				t.Errorf("%s POST %s answers %q, another write answered %q", tok, w, got, first)
			}
		}
	}
	// updater holds the update scope but not the reveal scope: a Redacted key and an unknown one get that same refusal as no scope
	var refusal string
	for _, w := range writes[3:] {
		code, out := do(t, url, "updater", "POST", "/settings", w)
		if got := fmt.Sprintf("%d %s", code, out); refusal == "" {
			refusal = got
		} else if got != refusal || code == 201 {
			t.Errorf("updater POST %s: %s, want %s", w, got, refusal)
		}
	}
	if code, out := do(t, url, "none", "POST", "/settings", writes[5]); fmt.Sprintf("%d %s", code, out) != refusal {
		t.Errorf("no scope and no reveal answer differently: %d %s, %s", code, out, refusal)
	}
	// the Rule lets updater through the open keys: the Hook still proposes, bounds and refuses
	code, out := do(t, url, "updater", "POST", "/settings", writes[0])
	if code != 201 || !strings.Contains(out, `"status":"inactive"`) || !strings.Contains(out, `"proposal":"set"`) {
		t.Errorf("a high-impact key is a proposal: %d %s", code, out)
	}
	if code, out := do(t, url, "updater", "POST", "/settings", writes[1]); code != 422 {
		t.Errorf("out of bounds: %d %s", code, out)
	}
	if code, out := do(t, url, "admin", "POST", "/settings", writes[2]); code != 422 || !strings.Contains(out, "read_only") {
		t.Errorf("startup key: %d %s", code, out)
	}
	if code, out := do(t, url, "admin", "GET", "/settings", ""); code != 200 || strings.Contains(out, `"status":"active"`) {
		t.Errorf("an override is in force: %d %s", code, out)
	}
}

// The module's Rule asks for the scopes of a write by itself: it does not lean on the Hook.
func TestTheRuleHoldsUnderAnyHook(t *testing.T) {
	ownHook = true
	t.Cleanup(func() { ownHook = false })
	url := ownApp(t)
	for _, c := range []struct {
		tok, key string
		want     int
	}{
		{"reader", "shop.api.rate", 403},
		{"updater", "shop.net.hosts", 403},
		{"updater", "shop.net.nothing", 403},
		{"updater", "shop.api.rate", 201},
		{"admin", "shop.net.hosts", 201},
	} {
		if code, out := do(t, url, c.tok, "POST", "/settings", fmt.Sprintf(`{"key":%q,"value":"\"a\""}`, c.key)); code != c.want {
			t.Errorf("%s writes %s: %d %s, want %d", c.tok, c.key, code, out, c.want)
		}
	}
}

// A confirm is refused by the Hook whatever Rule the app runs: an agent never confirms, with the separation on nobody confirms what they
// proposed (the switch itself included), and a person apart from the proposers still does.
func TestAConfirmIsRefusedUnderAnyPolicy(t *testing.T) {
	for name, schema := range map[string]z0.Interface{"module": settings.Setting{}, "own": Setting{}} {
		t.Run(name, func(t *testing.T) {
			h := newHIOf(t, schema)
			refused := func(tok, id, value string) {
				t.Helper()
				if c, m := h.call(tok, "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":`+value+`}`); c != 403 && c != 422 {
					t.Fatalf("%s confirms: %d %v", tok, c, m)
				}
				if _, m := h.call("carol", "GET", "/settings/"+id, ""); str(m, "proposal") != "set" {
					t.Fatalf("the proposal did not stay pending: %v", m)
				}
			}
			rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
			refused("agent7", rid, `"5"`) // an agent confirming its own proposal
			sid := h.switchOn()
			h.must(200, "ann", "PATCH", "/settings/"+rid, `{"value":"6"}`)
			refused("ann", rid, `"6"`) // ann confirming her own value with the switch on
			h.must(200, "carol", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"6"}`)
			h.waitProbe("6 5 true")
			h.must(200, "ann", "PATCH", "/settings/"+sid, `{"value":"false"}`)
			refused("ann", sid, `"false"`) // ann turning the switch off alone
			if got := h.probe(); got != "6 5 true" {
				t.Fatalf("the switch changed: %q", got)
			}
		})
	}
}

// The Rule asks who confirms by itself too: with a Hook that checks nothing (so the rows below are written as they are sent), an agent, a service, an unknown kind,
// the proposer with the separation on, and anyone when the proposers cannot be read are refused, and a person apart from the proposer is not.
func TestTheRuleKeepsItsConfirmChecksUnderAnyHook(t *testing.T) {
	ownHook = true
	t.Cleanup(func() { ownHook = false })
	h := newHIOf(t, Setting{})
	h.must(201, "ann", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true","status":"active"}`)
	h.waitProbe("10 5 true")
	rid := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","base":"shop.api.rate","value":"5","status":"inactive","proposal":"set","proposed_value":"5","proposed_by":"bob","proposers":"[\"bob\"]"}`), "id")
	confirm := func(tok string) int {
		c, _ := h.call(tok, "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5"}`)
		return c
	}
	for _, tok := range []string{"agent7", "agent7id", "agentk", "viap", "svc", "unk"} { // not a person, or a person with an agent behind: the Rule alone refuses
		if c := confirm(tok); c != 403 {
			t.Errorf("%s confirms: %d", tok, c)
		}
	}
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"proposed_by":"ann","proposers":"[\"ann\"]"}`)
	if c := confirm("ann"); c != 403 { // the proposer
		t.Errorf("ann confirms: %d", c)
	}
	// the proposer who writes other proposers into the confirm is judged by the stored ones
	if c, _ := h.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5","proposed_by":"zed","proposers":"[\"zed\"]"}`); c != 403 {
		t.Errorf("ann confirms with other proposers in the body: %d", c)
	}
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"proposers":"[\"\"]"}`) // the proposers cannot be read now
	if c := confirm("carol"); c != 403 {
		t.Errorf("carol confirms a proposal whose proposers cannot be read: %d", c)
	}
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"proposers":"[\"ann\"]"}`)
	if c := confirm("carol"); c != 200 {
		t.Errorf("carol confirms: %d", c)
	}
}

// A reset of a high-impact key stays a proposal under an app's allow-all Policy: the old value stays in force and a DELETE is refused,
// an agent cannot confirm it, and a person does.
func TestAResetOfAHighImpactKeyWaitsForAPersonUnderAnyPolicy(t *testing.T) {
	h := newHIOf(t, Setting{})
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"50"}`)
	h.waitProbe("50 5 false")
	if c, m := h.call("ann", "DELETE", "/settings/"+id, ""); c != 422 {
		t.Fatalf("a DELETE of a high-impact key in force: %d %v", c, m)
	}
	h.must(200, "agent7", "PATCH", "/settings/"+id, `{"proposal":"reset"}`)
	if c, m := h.call("agent7", "PATCH", "/settings/"+id, `{"proposal":"none"}`); c != 403 && c != 422 {
		t.Fatalf("an agent confirms a reset: %d %v", c, m)
	}
	time.Sleep(1300 * time.Millisecond) // the poll is a second: a reset applied by mistake would show by now
	if got := h.probe(); got != "50 5 false" {
		t.Fatalf("a reset in force before a person confirmed it: %q", got)
	}
	if _, m := h.call("carol", "GET", "/settings/"+id, ""); str(m, "proposal") != "reset" || str(m, "status") != "active" {
		t.Fatalf("the reset did not stay pending: %v", m)
	}
	h.must(200, "carol", "PATCH", "/settings/"+id, `{"proposal":"none"}`)
	h.waitProbe("10 5 false")
}
