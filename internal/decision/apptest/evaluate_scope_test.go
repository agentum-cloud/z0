// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// scopedVerify checks the scopes of a token written as "actor~plural.verb~..."; any other token is verify's, unchecked. An actor "bot" is an
// agent.
func scopedVerify(ctx context.Context, tok string) (z0.Principal, error) {
	actor, scopes, found := strings.Cut(tok, "~")
	if !found {
		return verify(ctx, tok)
	}
	p, err := verify(ctx, actor)
	p.Scopes, p.CheckScopes = strings.Split(strings.ReplaceAll(scopes, ".", ":"), "~"), true
	return p, err
}

// A token whose scopes are checked needs decisions:evaluate, not decisions:update, and is refused as the API refuses for scopes.
func TestEvaluateScope(t *testing.T) {
	t.Parallel()
	a := newJudgedBy(t, scopedVerify)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	names, err := z0.Scopes([]z0.Interface{Refund{}}) // core's decision resources are in every app
	if err != nil || !slices.Contains(names, "decisions:evaluate") {
		t.Fatalf("scope names: %v %v", names, err)
	}
	var refunds, id string
	a.opened(func() { refunds = a.decision("refunds-access", "refund") })
	a.put(refunds, "seed", permTable("", row("all", "allow", actionIn(`"get","list","create"`))))
	a.opened(func() { id = a.want(201, "POST", "/refunds", `{"amount":1}`)["id"].(string) })
	stored := `{"record_id":"` + id + `","action":"get"}`
	given := `{"version_id":"` + a.versionOf(refunds) + `","action":"get","record":{}}`
	const challenge = `Bearer error="insufficient_scope", scope="decisions:evaluate", resource_metadata="` +
		aud + `/.well-known/oauth-protected-resource"`
	for name, c := range map[string]struct {
		tok, body, code string
		status          int
	}{
		"evaluate and the record":      {"ann~decisions.evaluate~refunds.read", stored, "", 200},
		"evaluate and the version":     {"ann~decisions.evaluate~decision_versions.read", given, "", 200},
		"update is not evaluate":       {"ann~decisions.read~decisions.update~refunds.read", stored, "insufficient_scope", 403},
		"read is not evaluate":         {"ann~decisions.read~decision_versions.read", given, "insufficient_scope", 403},
		"no scope of decisions":        {"ann~refunds.read", stored, "not_found", 404}, // the token holds no scope of the decision: it is told nothing of it, as of an absent id
		"the rule denies, not a scope": {"bot~decisions.read~refunds.read", stored, "forbidden", 403},
		"evaluate, no record scope":    {"ann~decisions.evaluate", stored, "not_found", 404},
		// the read a refused evaluate makes is checked only for a token that lacks an ask: with every ask held the rule's 403 shows, without :read
		"the rule denies, evaluate held":  {"bot~decisions.evaluate~refunds.read", stored, "forbidden", 403},
		"the rule denies, evaluate lacks": {"bot~refunds.read", stored, "not_found", 404},
	} {
		status, text, h := send(t, c.tok, "POST", a.url+"/decisions/"+refunds+"/evaluate", c.body)
		if status != c.status || c.code != "" && !strings.Contains(text, `"code":"`+c.code+`"`) {
			t.Errorf("%s: %d %s, want %d %s", name, status, text, c.status, c.code)
		}
		want := ""
		if c.code == "insufficient_scope" {
			want = challenge
			if !strings.Contains(text, `"scope":"decisions:evaluate"`) {
				t.Errorf("%s: no scope member: %s", name, text)
			}
		}
		if got := h.Get("WWW-Authenticate"); got != want {
			t.Errorf("%s: challenge %q, want %q", name, got, want)
		}
	}
}
