// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// The module declares the methods of a login it writes (z0.WithLoginMethods), so a row naming another is refused at save.

func amrWritten(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT DISTINCT m FROM token, unnest(string_to_array(amr, ' ')) m WHERE m <> '' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every method the logins of the tests write (a password, a mailed code, a password and a TOTP code, a passkey) is in the declared list, and every
// declared method is written by one of them: the list is the writers' own.
func TestIdentityDeclaresEveryMethodItWrites(t *testing.T) {
	t.Parallel()
	// a password at the API, and a password then a TOTP code at the page of the provider
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	if c, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Fatalf("password login: %d %s", c, body)
	}
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal, "scope", "openid"); code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	secret := factorOf(t, m, pool, uid, true)
	_, chal = pkce()
	if code := a.stepped(t, pool, a.do("GET", authz(c, chal, "scope", "openid", "acr_values", acrMFA), nil), secret); code == "" {
		t.Fatal("no code after the second step")
	}
	// a passkey (its record and credential as add_passkey writes them), and a login by it
	key := webauthntest.New(webauthntest.ES256, userHandle(uid))
	pk := newUUID()
	exec(t, pool, `INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) VALUES ($1, 1, now(), now(), 'p', $2)`, pk, uid)
	exec(t, pool, insertCredential, pk, uid, credentialDigest(key.ID), webauthn.Text(key.ID), webauthn.Text(key.COSEKey()), webauthn.ES256, int64(0), true)
	cp, body, _ := post(m, "/auth/login/passkey/options", "192.0.2.9:1", map[string]any{})
	var opts struct{ Challenge string }
	if cp != 200 || json.Unmarshal([]byte(body), &opts) != nil {
		t.Fatalf("passkey options: %d %s", cp, body)
	}
	if cp, body, _ := post(m, "/auth/login/passkey", "192.0.2.9:1", key.AuthenticationJSON(opts.Challenge, m.opt.origins[0], m.opt.rpID)); cp != 200 {
		t.Fatalf("passkey login: %d %s", cp, body)
	}
	written := amrWritten(t, pool)

	// a code of a mail
	m2, b := mailedModule(t, nil)
	cs, body, _ := post(m2, "/auth/signup", "192.0.2.1:1", cr("new@example.com", goodPassword))
	if cs != 202 {
		t.Fatal(cs, body)
	}
	if cs, body := prove(m2, "192.0.2.3:1", challengeOf(t, body), "new@example.com", "verify", b.next(t).Code); cs != 200 {
		t.Fatalf("verify: %d %s", cs, body)
	}
	written = append(written, amrWritten(t, m2.pool)...)

	slices.Sort(written)
	written = slices.Compact(written)
	want := slices.Sorted(slices.Values(loginMethods))
	if !slices.Equal(written, want) {
		t.Errorf("the logins wrote %v, the module declares %v", written, want)
	}
}

// The seeds of the module and a table that names each declared method check with the declaration; one that names another is refused at start.
func TestIdentitySeedsStillCheck(t *testing.T) {
	t.Parallel()
	grants := func(method string) z0.Option {
		return platformtest.Fixture([]byte(RigSeed(nil, map[string][]func([]Row) []Row{"oauth_grant": {Rows(`{"key":"m","when":{"field":"$request.amr","has":"`+method+`"},"then":{"effect":"allow"}}`, moduleRow)}})))
	}
	start := func(seed z0.Option) error {
		m, _, _ := pm(t) // a fresh database: a seed is taken at the first start only
		verify := noTokens
		app, err := NewApp(m.Resources(), append([]z0.Option{m.Plugin()}, seed, z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)
		if err == nil {
			app.Close()
		}
		return err
	}
	for _, method := range loginMethods {
		if err := start(grants(method)); err != nil {
			t.Errorf("a row naming %q: %v", method, err)
		}
	}
	if err := start(grants("mfa_typo")); err == nil || !strings.Contains(err.Error(), "mfa_typo") {
		t.Errorf("a row naming a method no login writes: %v", err)
	}
	if err := start(platformtest.Fixture([]byte(grantSeed))); err != nil { // the module's own seed of session, and the app's row for the module
		t.Errorf("the seed of session: %v", err)
	}
}
