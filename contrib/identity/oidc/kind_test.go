// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// The kind comes from the claim the app names and from nothing else: the words person, agent and service; no option, a missing claim, a
// number, another word and a different case are unknown, never a person.
func TestKindClaim(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	// WithClaims runs after the kind claim: it sees the kind read from the claim and may set another.
	mapped := WithClaims(func(claims map[string]any, p z0.Principal) (z0.Principal, error) {
		if claims["kind"] == "human" || p.Kind == z0.KindAgent {
			p.Kind = z0.KindPerson
		}
		return p, nil
	})
	for name, c := range map[string]struct {
		opts []Option
		kv   []any
		want z0.Kind
	}{
		"claims maps another word": {[]Option{WithKindClaim("kind"), mapped}, []any{"kind", "human"}, z0.KindPerson},
		"claims overrides":         {[]Option{WithKindClaim("kind"), mapped}, []any{"kind", "agent"}, z0.KindPerson},
		"person":                   {[]Option{WithKindClaim("kind")}, []any{"kind", "person"}, z0.KindPerson},
		"agent":                    {[]Option{WithKindClaim("kind")}, []any{"kind", "agent"}, z0.KindAgent},
		"service":                  {[]Option{WithKindClaim("kind")}, []any{"kind", "service"}, z0.KindService},
		"another name":             {[]Option{WithKindClaim("actor_type")}, []any{"actor_type", "agent"}, z0.KindAgent},
		"no option":                {nil, []any{"kind", "person"}, z0.KindUnknown},
		"the claim absent":         {[]Option{WithKindClaim("kind")}, nil, z0.KindUnknown},
		"another claim":            {[]Option{WithKindClaim("actor_type")}, []any{"kind", "person"}, z0.KindUnknown},
		"a number":                 {[]Option{WithKindClaim("kind")}, []any{"kind", 2}, z0.KindUnknown},
		"a list":                   {[]Option{WithKindClaim("kind")}, []any{"kind", []any{"person"}}, z0.KindUnknown},
		"another word":             {[]Option{WithKindClaim("kind")}, []any{"kind", "human"}, z0.KindUnknown},
		"system":                   {[]Option{WithKindClaim("kind")}, []any{"kind", "system"}, z0.KindUnknown},
		"another case":             {[]Option{WithKindClaim("kind")}, []any{"kind", "Person"}, z0.KindUnknown},
		"empty name":               {[]Option{WithKindClaim("")}, []any{"", "person"}, z0.KindUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			v, _ := verifierOf(t, p, c.opts...)
			if got := accept(t, v, k.sign(t, p.claims(c.kv...))); got.Kind != c.want {
				t.Errorf("kind %q, want %q", got.Kind, c.want)
			}
		})
	}
}

// Verdict is a resource whose table lets only a person write.
type Verdict struct{ z0.Schema }

func (Verdict) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(100)} }

const verdictSeed = `[{"name":"verdicts","resource":"verdict","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[
 {"key":"person-creates","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"}]}},
 {"key":"the-rest","then":{"effect":"allow"},"when":{"field":"$request.action","ne":"create"}}]}}]`

// End to end: the Rule sees Request.Kind of the claim, and a token that does not say is not a person.
func TestKindClaimReachesTheRule(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p, WithKindClaim("kind"))
	app, err := z0.New([]z0.Interface{Verdict{}}, poolOption(t), z0.WithAuth(resource, v, p.srv.URL), platformtest.Fixture([]byte(verdictSeed)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	for name, c := range map[string]struct {
		kv   []any
		want int
	}{"person": {[]any{"kind", "person"}, 201}, "agent": {[]any{"kind", "agent"}, 403}, "service": {[]any{"kind", "service"}, 403},
		"missing": {nil, 403}, "a number": {[]any{"kind", 1}, 403}} {
		// the token holds the name of the create: every token of the issuer is checked (no login client)
		if w := call(app, "POST", "/verdicts", `{"text":"ok"}`, k.sign(t, p.claims(append([]any{"scope", "verdicts:create"}, c.kv...)...))); w.Code != c.want {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body.String(), c.want)
		}
	}
}

// A claim of the names z0's own code trusts as facts (the token kind and id) is not copied from the issuer: the Principal reads as though the
// token had none, and only a WithClaims mapper may set them.
func TestOwnClaimsAreNotCopied(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	got := accept(t, v, k.sign(t, p.claims("token_kind", "run", "token_id", "x", "run_id", "r1", "key", "r1:pay:1", "node", "pay", "trigger_key", "e:v", "sid", "s1", "key_scopes", "notes:read", "team", "a")))
	// the claims of a flow's run are z0's own; so is sid, the family of z0's own login (an outside IdP's sid would pass for it)
	for _, n := range append([]string{"token_kind", "token_id", "run_id", "key", "node", "trigger_key", "sid", "key_scopes"}, OwnClaims...) {
		if _, has := got.Claims[n]; has {
			t.Errorf("claim %q was copied: %v", n, got.Claims)
		}
	}
	if got.Claims["team"] != "a" {
		t.Errorf("another claim was dropped: %v", got.Claims)
	}
	set := WithClaims(func(c map[string]any, p z0.Principal) (z0.Principal, error) {
		p.Claims["token_kind"] = "access"
		return p, nil
	})
	v, _ = verifierOf(t, p, set)
	if got := accept(t, v, k.sign(t, p.claims())); got.Claims["token_kind"] != "access" {
		t.Errorf("a mapper could not set the token kind: %v", got.Claims)
	}
}
