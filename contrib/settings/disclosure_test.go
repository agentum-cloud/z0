// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A caller the rows refuse learns nothing of the key from the refusal: the rows answer before the value is looked at, so whatever the
// key, the qualifier and the value (in the bounds or out of them), a Redacted key and one that is not declared at all get the same status
// and body. A caller the rows admit is held to the bounds as before (the control).
func TestARefusedWriterLearnsNothingOfTheKey(t *testing.T) {
	t.Parallel()
	h := scoped(t, table(
		`{"key":"no-mallory","when":{"field":"$actor.id","eq":"mallory"},"then":{"effect":"deny"}}`,
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`,
		`{"key":"write","when":{"field":"$request.action","in":["create","update","patch","delete","restore"]},"then":{"effect":"allow"}}`),
		maxPage, hosts)
	const sc = fullScopes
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

// G4 L2: a writer the rows admit on ONE base only. Her create of that key is 201, and her refused creates (a Redacted key, an open key she lacks,
// an undeclared key, a qualified one) all answer the same status and body: the 403 names the first row the declared record meets (hide: redacted is
// still its default), so the refusal does not tell her which keys are Redacted. A test that refuses through an actor-wide deny row misses it.
func TestAWriterAllowedOnOneBaseLearnsNothingOfTheOthers(t *testing.T) {
	t.Parallel()
	other := &z0.Setting[int]{Key: "shop.api.other", Default: 5, Min: 1, Max: 9, Live: true}
	h := scoped(t, table(
		`{"key":"hide","when":{"all":[{"field":"redacted","eq":true},{"field":"$actor.id","ne":"carol"}]},"then":{"effect":"deny"}}`,
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`,
		`{"key":"page-only","when":{"all":[{"field":"base","eq":"shop.api.max_page"},{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}}`),
		maxPage, other, hosts)
	const sc = fullScopes
	first := ""
	for _, body := range []string{
		`{"key":"shop.net.hosts","value":"\"a\""}`, `{"key":"shop.api.other","value":"3"}`, `{"key":"shop.net.nothing","value":"3"}`,
		`{"key":"shop.api.other@eu","value":"3"}`, `{"key":"shop.net.hosts@eu","value":"\"a\""}`,
	} {
		code, m := h.call("ann"+sc, "POST", "/settings", body)
		got := fmt.Sprintf("%d %v", code, m)
		if code != 403 || !strings.Contains(got, "hide") {
			t.Errorf("ann POST %s: %s, want 403 by the row hide", body, got)
		}
		if first == "" {
			first = got
		} else if got != first {
			t.Errorf("ann POST %s answers %q, another key answered %q", body, got, first)
		}
	}
	h.must(201, "ann"+sc, "POST", "/settings", `{"key":"shop.api.max_page","value":"7"}`)
}
