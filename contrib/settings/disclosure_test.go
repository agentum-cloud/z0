// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"fmt"
	"strings"
	"testing"
)

// A caller who may not write a Redacted key learns nothing of its bounds from a refusal: whatever the value or the qualifier, and for a
// key that is not declared at all, the status and the body are the same. A create has no record to hide: the 403 names the same two scopes
// (the write scope and settings:reveal) for every key, so the challenge does not tell which keys are Redacted.
func TestARefusalNamesNothingOfARedactedKey(t *testing.T) {
	g := newRig(t)
	keys := []string{"shop.net.hosts@eu", "shop.net.hosts@us", "shop.net.hosts", "shop.net.nothing", "shop.net.nothing@eu"}
	values := []string{`"zzz"`, `"a"`, `"` + secret + `"`, `7`, `null`, `""`}
	for _, tok := range []string{"none", "reader", "updater", "upread"} {
		first := ""
		for _, k := range keys {
			for _, v := range values {
				body := fmt.Sprintf(`{"key":%q,"value":%q}`, k, v)
				code, out := do(t, g.ts.URL, tok, "POST", "/settings", body)
				got := fmt.Sprintf("%d %s", code, out)
				if code != 403 || !strings.Contains(out, `"code":"insufficient_scope"`) || !strings.Contains(out, `"scope":"settings:update settings:reveal"`) || strings.Contains(out, secret) {
					t.Errorf("%s POST %s: %s", tok, body, got)
				}
				if first == "" {
					first = got
				} else if got != first {
					t.Errorf("%s POST %s answers %q, another key or value answered %q", tok, body, got, first)
				}
			}
		}
	}
}

// On a record the refusal of the Hook is the one of a Rule: a caller who may read the record is told the scopes (403), one who may not read
// it gets the 404 of an absent id, byte for byte, so neither the key nor its existence nor its Redacted flag leaks. Who reads: "reader" and
// "upread" read the open row and not the Redacted one (no settings:reveal); "none" and "updater" read neither.
func TestARefusalOnARecordIsTheRulesAnswer(t *testing.T) {
	g := newRig(t)
	absent := "/settings/00000000-0000-4000-8000-000000000000"
	type call struct{ method, path, body string }
	writes := func(id string) []call {
		return []call{{"PATCH", "/settings/" + id, `{"value":"9"}`}, {"PUT", "/settings/" + id, `{"key":"shop.api.max_page","value":"9"}`}, {"DELETE", "/settings/" + id, ``}}
	}
	for _, tok := range []string{"none", "reader", "updater", "upread"} { // none of them reads the Redacted record
		for _, c := range writes(g.idSecret) {
			wantC, wantB := do(t, g.ts.URL, tok, c.method, absent, c.body, "If-Match", `"1.z0"`)
			code, out := do(t, g.ts.URL, tok, c.method, c.path, c.body, "If-Match", `"1.z0"`)
			if wantC != 404 || code != wantC || strings.ReplaceAll(out, g.idSecret, "ID") != strings.ReplaceAll(wantB, "00000000-0000-4000-8000-000000000000", "ID") || strings.Contains(out, secret) {
				t.Errorf("%s %s of the Redacted record: %d %s, an absent id answers %d %s", tok, c.method, code, out, wantC, wantB)
			}
		}
	}
	// The open record: "reader" reads it and may not write it (403 with the scopes), "none" does not read it (404).
	for tok, want := range map[string]int{"reader": 403, "none": 404} {
		for _, c := range writes(g.idOpen) {
			code, out := do(t, g.ts.URL, tok, c.method, c.path, c.body, "If-Match", `"1.z0"`)
			if code != want || want == 403 && !strings.Contains(out, `"scope":"settings:update settings:reveal"`) {
				t.Errorf("%s %s of the open record: %d %s, want %d", tok, c.method, code, out, want)
			}
		}
	}
	// upread holds the write scope of the open key but not settings:reveal: the Redacted record is unseen (404) and the open one is written.
	if c, out := do(t, g.ts.URL, "upread", "PATCH", "/settings/"+g.idSecret, `{"value":"a"}`, "If-Match", `"1.z0"`); c != 404 || strings.Contains(out, secret) {
		t.Errorf("upread PATCH of the Redacted record: %d %s", c, out)
	}
	if c, out := do(t, g.ts.URL, "upread", "PATCH", "/settings/"+g.idOpen, `{"value":"9"}`, "If-Match", `"1.z0"`); c != 200 {
		t.Errorf("upread PATCH of the open record: %d %s", c, out)
	}
}
