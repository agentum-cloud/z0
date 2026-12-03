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
