// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// SET2 S04: a code is an issue, asked again at /token with the amr and the auth_time the code carries. The row denies a login older than
// 600 s; the code is made from a fresh browser session, then its login is aged: the redemption refuses, the code stays spent, and nothing is
// issued. A code of a fresh login is redeemed through the same app.
func TestCodeRedeemAsked(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	m.allowed = z0.Allowed // the real question, put through an assembled app
	signed(t, m, "ann@example.com", goodPassword, true)
	table := `[{"name":"session","resource":"session","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + internalWritesSession + `,` +
		`{"key":"login-required","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"$request.auth_age","gt":600}]},"then":{"effect":"deny"}},` +
		`{"key":"issue","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}]}}]`
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	app, err := z0.New(m.Resources(), append(m.optionsWithStart(), z0.WithSeed([]byte(table)), z0.WithSeed([]byte(grantSeed)), linkOpt(), z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	through := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "localhost"
		app.ServeHTTP(w, r)
	})
	c := newClient(t, pool, nil)
	redeem := func(code, verifier string) (int, map[string]any) {
		req := httptest.NewRequest("POST", "/token", strings.NewReader(exchange(code, verifier, c).Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		through.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	code := func() (code, verifier string) {
		a := newAgent(t, m)
		a.through = through
		v, chal := pkce()
		code, w := a.code(c, "ann@example.com", chal)
		if code == "" {
			t.Fatalf("no code: %d %v", w.Code, w.Header())
		}
		return code, v
	}

	fresh, fv := code()
	if st, out := redeem(fresh, fv); st != 200 || out["access_token"] == nil {
		t.Fatalf("the code of a fresh login: %d %v", st, out)
	}
	before := countWhere(t, pool, "identity.token", `kind = 'access'`)

	old, ov := code()
	exec(t, pool, `UPDATE identity.token SET auth_time = now() - interval '2 hours' WHERE kind = 'code' AND used_at IS NULL`)
	if st, out := redeem(old, ov); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the code of a login older than the row allows: %d %v", st, out)
	}
	if n := countWhere(t, pool, "identity.token", `kind = 'access'`); n != before {
		t.Errorf("%d access tokens, were %d: a refused redemption issued", n, before)
	}
	if n := countWhere(t, pool, "identity.token", `kind = 'code' AND used_at IS NOT NULL AND digest = $1`, digestOf(old)); n != 1 {
		t.Errorf("the refused code is not spent: %d", n)
	}
	if st, out := redeem(old, ov); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the refused code a second time: %d %v", st, out)
	}
}
