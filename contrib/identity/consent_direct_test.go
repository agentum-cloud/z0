// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0"
)

// 15.8 delta 4: the person in their own browser is a direct login, and the rows of oauth_grant may say so. The browser session is the module's own
// fact (the person signed in at its page), so the principal that asks for the consent carries the token kind session; a row on $actor.direct
// matches it, and a row for what is not direct does not.
func TestAConsentRowOnDirectMatchesThePersonInTheirOwnBrowser(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		direct string
		want   bool
	}{"direct": {"true", true}, "not direct": {"false", false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			signed(t, m, "ann@example.com", goodPassword, true)
			c := newClient(t, pool, nil)
			m.consent = allowedConsent{} // the rows decide, not the double of pm
			grants := z0.WithSeed([]byte(`[{"name":"oauth_grant","resource":"oauth_grant","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
				`"default":{"effect":"deny"},"rows":[{"key":"own-browser","when":{"field":"$actor.direct","eq":` + tc.direct + `},"then":{"effect":"allow"}},` + moduleRow + `]}},` + keysEntry(moduleKeysActions) + `]`))
			verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
			app, err := z0.New(m.Resources(), append(m.Options(), z0.WithPool(m.pool), grants, z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			a := newAgent(t, m)
			a.through = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.Host = "localhost"
				app.ServeHTTP(w, r)
			})
			_, chal := pkce()
			code, w := a.code(c, "ann@example.com", chal)
			if got := code != ""; got != tc.want {
				t.Errorf("the consent of the person in their browser under a row on direct=%s: a code is %v, want %v (%d %s)", tc.direct, got, tc.want, w.Code, w.Body)
			}
		})
	}
}
