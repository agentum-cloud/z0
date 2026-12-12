// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"fmt"
	"strings"
	"testing"
)

// A caller the rows refuse learns nothing of the key from the refusal: the rows answer before the value is looked at, so whatever the
// key, the qualifier and the value (in the bounds or out of them), a Redacted key and one that is not declared at all get the same status
// and body. A caller the rows admit is held to the bounds as before (the control).
func TestARefusedWriterLearnsNothingOfTheKey(t *testing.T) {
	h := scoped(t, table(
		`{"key":"no-mallory","when":{"field":"$actor.id","eq":"mallory"},"then":{"effect":"deny"}}`,
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`,
		`{"key":"write","when":{"field":"$request.action","in":["create","update","patch","delete","restore"]},"then":{"effect":"allow"}}`),
		maxPage, hosts)
	const sc = "|settings:read,settings:create,settings:update,settings:delete,settings:restore"
	keys := []string{"shop.net.hosts@eu", "shop.net.hosts@us", "shop.net.hosts", "shop.net.nothing", "shop.net.nothing@eu"}
	values := []string{`zzz`, `a`, secret, `7`, ``}
	first := ""
	for _, k := range keys {
		for _, v := range values {
			body := fmt.Sprintf(`{"key":%q,"value":%q}`, k, v)
			code, m := h.call("mallory"+sc, "POST", "/settings", body)
			got := fmt.Sprintf("%d %v", code, m)
			if code != 403 || strings.Contains(got, secret) {
				t.Errorf("mallory POST %s: %s", body, got)
			}
			if first == "" {
				first = got
			} else if got != first {
				t.Errorf("mallory POST %s answers %q, another key or value answered %q", body, got, first)
			}
		}
	}
	// the control: a writer the rows admit is held to the bounds of a declared key, and refused an undeclared one
	h.must(422, "ann"+sc, "POST", "/settings", `{"key":"shop.net.hosts","value":"\"zzz\""}`)
	h.must(422, "ann"+sc, "POST", "/settings", `{"key":"shop.net.nothing","value":"\"a\""}`)
	h.must(201, "ann"+sc, "POST", "/settings", `{"key":"shop.net.hosts","value":"\"a\""}`)
}
