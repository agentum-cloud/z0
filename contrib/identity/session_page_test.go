// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"testing"

	"github.com/agentum-cloud/z0"
)

// internalWritesSession is the first row of every table of session these tests put in force: the module's own record of a login (its Need), before
// any deny row, and the module's own delete of a record (Prune, the other Need; it asks no person: kind unknown and no actor). The question of an issue
// has no handler, so the deny rows still refuse it.
const internalWritesSession = `{"key":"identity-writes-session","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},` +
	`{"key":"module-ends-sessions","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":false},{"field":"$request.anonymous","eq":false}]},"then":{"effect":"allow"}}`

// SET2 S03, the pages of the provider: a row of session that denies a person refuses the login page and the second-step page (a session
// of the browser is the issue there), writes no browser session and leaves the pending row of the second step unspent.
func TestSessionDenyRowRefusesThePage(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	m.allowed = z0.Allowed // the real question, put through an assembled app
	x := signed(t, m, "x@example.com", goodPassword, true)
	signed(t, m, "y@example.com", goodPassword, true)
	z := signed(t, m, "z@example.com", goodPassword, true)
	secret := factorOf(t, m, pool, z, true)
	deny := func(id string) string {
		return `{"key":"no-` + id + `","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"$actor.id","eq":"` + id + `"}]},"then":{"effect":"deny"}}`
	}
	table := `[{"name":"session","resource":"session","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + internalWritesSession + `,` +
		deny(x) + `,` + deny(z) + `,{"key":"issue","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}]}}]`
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
	browsers := func() int { return countWhere(t, pool, "identity.token", `kind = 'browser'`) }
	start := func(email string) (a *agent, id string, code int, body string) {
		a = newAgent(t, m)
		a.through = through
		_, chal := pkce()
		id = reqID(a.do("GET", authz(c, chal), nil))
		rec := a.login(id, email, goodPassword)
		return a, id, rec.Code, rec.Body.String()
	}

	if _, _, code, body := start("x@example.com"); code != 403 || browsers() != 0 {
		t.Errorf("x at the login page: %d %s (%d browser sessions)", code, body, browsers())
	}
	if a, _, code, body := start("y@example.com"); code != 303 || a.cookies[cookieSession] == "" || browsers() != 1 {
		t.Errorf("y at the login page: %d %s", code, body)
	}

	a, id, code, body := start("z@example.com")
	ch := regexp.MustCompile(`name="challenge" value="(z0mf_[^"]+)"`).FindStringSubmatch(body)
	if code != 200 || ch == nil {
		t.Fatalf("z's password asks the second step first: %d %s", code, body)
	}
	w := a.do("POST", "/mfa", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "challenge": {ch[1]}, "code": {totpNow(t, pool, secret)}})
	if w.Code != 403 || a.cookies[cookieSession] != "" || browsers() != 1 {
		t.Errorf("z at the second step: %d %s (%d browser sessions)", w.Code, w.Body.String(), browsers())
	}
	if n := countWhere(t, pool, "identity.token", `kind = 'mfa' AND used_at IS NULL AND actor = $1`, z); n != 1 {
		t.Errorf("the pending row of z: %d unspent", n)
	}
}
