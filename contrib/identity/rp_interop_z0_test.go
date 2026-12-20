// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// toModule answers the requests of a client with the public handler of the provider, whose issuer is an https address nothing serves.
type toModule struct{ m *Identity }

func (h toModule) RoundTrip(r *http.Request) (*http.Response, error) {
	return get(h.m, r.URL.Path).Result(), nil
}

// The ID token of the provider verifies with the verifier of contrib/identity/oidc, which finds the keys by the provider's own discovery
// document and key set.
func TestTheIDTokenVerifiesWithTheRelyingParty(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	idt := mustID(t, m, c, "ann@example.com", "nonce", "n-1")
	verifier := func(opts ...oidc.Option) (string, error) {
		v, err := oidc.New(context.Background(), "https://id.example.com", append(opts, oidc.WithHTTPClient(&http.Client{Transport: toModule{m}}))...)
		if err != nil {
			t.Fatal(err)
		}
		p, err := v(context.Background(), idt)
		return p.Actor, err
	}
	if actor, err := verifier(oidc.WithIDTokens(), oidc.WithAudience(c.id), oidc.WithLoginClient(c.id)); err != nil || actor != uid {
		t.Errorf("actor %q: %v", actor, err)
	}
	if _, err := verifier(oidc.WithAudience(c.id)); err == nil {
		t.Error("an ID token passed as an access token")
	}
	if _, err := verifier(oidc.WithIDTokens(), oidc.WithAudience("another"), oidc.WithLoginClient("another")); err == nil {
		t.Error("the ID token of one client passed for another")
	}
}
