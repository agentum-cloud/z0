// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/url"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// RefreshLimits (19.13e, 902): a refresh token is judged at its use by the idle and the absolute limit in force, each capped for a public client by
// the client's method now. A refused rotation writes nothing: the family is not revoked, and a limit raised again lets it refresh until expires_at.

const (
	day30ms  = "2592000000"
	day90ms  = "7776000000"
	oneHrMs  = "3600000"
	idleKey  = "identity.token.idle_ttl"
	absKey   = "identity.token.absolute_ttl"
	refusal  = 400 // invalid_grant
	accepted = 200
)

// refresh presents a refresh token at the provider's /token for the client given ("" a login's family) and returns the status and the answer.
func (r *storedRig) refresh(t *testing.T, rt, client string) (int, map[string]any) {
	t.Helper()
	form := "grant_type=refresh_token&refresh_token=" + url.QueryEscape(rt)
	if client != "" {
		form += "&client_id=" + url.QueryEscape(client)
	}
	c, out, _ := r.do(t, "POST", "/token", "", form)
	return c, out
}

// familyLive is how many refresh tokens of the family are live (not used, not ended).
func (r *storedRig) familyLive(t *testing.T, rt string) int {
	t.Helper()
	var n int
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM token WHERE kind = 'refresh' AND used_at IS NULL AND deleted_at IS NULL
		AND family = (SELECT family FROM token WHERE digest = $1)`, z0.DigestOf(rt)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// hand makes a refresh token of the user for the client (a client of the operator, as TestStoredReuseGraceAboveTheCap does), last used or made unused
// for idle and logged in abs ago (SQL intervals), and returns it.
func (r *storedRig) hand(t *testing.T, uid, client, idle, abs string) string {
	t.Helper()
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	rt := "z0rt_" + base64.RawURLEncoding.EncodeToString(raw[:])
	if _, err := r.pool.Exec(context.Background(), `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, created_at, expires_at, principal_kind, client_id, oauth_client_id)
		VALUES ($1, 'refresh', gen_random_uuid()::text, $2, 'notes:read offline_access', $3, now() - $5::interval, 'pwd', now() - $6::interval, now() + interval '1 day', 'person', $4,
		(SELECT id FROM oauth_clients WHERE client_id = $4))`, z0.DigestOf(rt), uid, resource, client, abs, idle); err != nil {
		t.Fatal(err)
	}
	return rt
}

// A login's family: lowering the absolute limit below its age, or the idle limit below the time since its last use, refuses its next refresh
// (invalid_grant) and writes nothing; the family is still live and listed; raising the limit again before expires_at lets it refresh; a token used
// and presented again still revokes the family; and every rotation copies auth_time.
func TestALoweredLimitRefusesTheFamilyAndARaisedOneRestoresIt(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil)
	ctx := context.Background()
	_, tk := r.user(t, "ann@example.com")
	rt0 := s(tk, "refresh_token")
	// the login is 3 hours old, and its token was made 3 hours ago, both inside the defaults (30 days unused, 90 from the login)
	if _, err := r.pool.Exec(ctx, `UPDATE token SET created_at = created_at - interval '3 hours', auth_time = auth_time - interval '3 hours'
		WHERE family = (SELECT family FROM token WHERE digest = $1)`, z0.DigestOf(rt0)); err != nil {
		t.Fatal(err)
	}
	c, out := r.refresh(t, rt0, "")
	if c != accepted {
		t.Fatalf("a refresh within both limits: %d %v", c, out)
	}
	rt1 := s(out, "refresh_token")

	// the absolute limit lowered below the login's age (the minimum is an hour, the login is 3 hours old)
	r.set(t, absKey, oneHrMs)
	settle()
	if c, out := r.refresh(t, rt1, ""); c != refusal || s(out, "error") != "invalid_grant" {
		t.Fatalf("the absolute limit lowered below the login's age: %d %v, want 400 invalid_grant", c, out)
	}
	if n := r.familyLive(t, rt1); n != 1 {
		t.Fatalf("the refused rotation changed the family: %d live tokens, want the one", n)
	}
	// raised again, before expires_at: it refreshes. The idle limit is lowered below the time since the token was made.
	r.set(t, absKey, day90ms)
	r.set(t, idleKey, oneHrMs)
	if _, err := r.pool.Exec(ctx, `UPDATE token SET created_at = created_at - interval '3 hours' WHERE digest = $1`, z0.DigestOf(rt1)); err != nil {
		t.Fatal(err)
	}
	settle()
	if c, out := r.refresh(t, rt1, ""); c != refusal || s(out, "error") != "invalid_grant" {
		t.Fatalf("the idle limit lowered below the time since the token's last use: %d %v, want 400 invalid_grant", c, out)
	}
	if n := r.familyLive(t, rt1); n != 1 {
		t.Fatalf("the refused rotation changed the family: %d live tokens, want the one", n)
	}
	r.set(t, idleKey, day30ms)
	settle()
	c, out = r.refresh(t, rt1, "")
	if c != accepted {
		t.Fatalf("the idle limit raised again: %d %v, want the family back", c, out)
	}
	rt2 := s(out, "refresh_token")
	var logins int
	if err := r.pool.QueryRow(ctx, `SELECT count(DISTINCT auth_time) FROM token WHERE kind = 'refresh' AND family = (SELECT family FROM token WHERE digest = $1)`, z0.DigestOf(rt2)).Scan(&logins); err != nil || logins != 1 {
		t.Errorf("the rotations of a family hold %d distinct auth_time (%v), want the login's one", logins, err)
	}

	// a lowered limit that refuses the family does not end it for good: a used token presented again still finds the family by expires_at and revokes it
	r.set(t, absKey, oneHrMs)
	settle()
	if c, out := r.refresh(t, rt0, ""); c != refusal {
		t.Fatalf("a used token presented again: %d %v, want 400", c, out)
	}
	if n := r.familyLive(t, rt2); n != 0 {
		t.Errorf("the reuse of a used token left %d live tokens in the family, want it revoked", n)
	}
}

// A public client's family is capped by public_idle_ttl (7 days) and public_absolute_ttl (30 days) whatever the settings of every client say, and a
// confidential client's family of the same age still refreshes: the flag is the client's method now, read in the rotating transaction.
func TestAPublicClientsFamilyIsCappedAtItsUse(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil)
	ctx := context.Background()
	uid, _ := r.user(t, "bob@example.com")
	spec := identity.ClientSpec{Name: "x", RedirectURIs: []string{"https://app.example.com/cb"}, Scopes: []string{"notes:read", "offline_access"}, Ceiling: "person"}
	spec.Method = "none"
	pub, _, err := identity.AddClient(ctx, r.pool, spec)
	if err != nil {
		t.Fatal(err)
	}
	spec.Method = "client_secret_post"
	conf, secret, err := identity.AddClient(ctx, r.pool, spec)
	if err != nil {
		t.Fatal(err)
	}
	confRefresh := func(rt string) (int, map[string]any) {
		c, out, _ := r.do(t, "POST", "/token", "", "grant_type=refresh_token&refresh_token="+url.QueryEscape(rt)+"&client_id="+conf+"&client_secret="+secret)
		return c, out
	}
	// idle: made 10 days ago and never used (7 days for a public client, 30 for the others); absolute: logged in 40 days ago, made now (30 and 90)
	for name, tc := range map[string]struct{ idle, abs string }{"idle": {"10 days", "10 days"}, "absolute": {"1 hour", "40 days"}} {
		pubRT := r.hand(t, uid, pub, tc.idle, tc.abs)
		if c, out := r.refresh(t, pubRT, pub); c != refusal || s(out, "error") != "invalid_grant" {
			t.Errorf("%s: a public client's family past its cap: %d %v, want 400 invalid_grant", name, c, out)
		}
		if n := r.familyLive(t, pubRT); n != 1 {
			t.Errorf("%s: the refused rotation changed the public client's family: %d live tokens", name, n)
		}
		if c, out := confRefresh(r.hand(t, uid, conf, tc.idle, tc.abs)); c != accepted {
			t.Errorf("%s: a confidential client's family of the same age: %d %v, want 200", name, c, out)
		}
	}
	// within every limit a public client rotates as before
	if c, out := r.refresh(t, r.hand(t, uid, pub, "1 hour", "1 hour"), pub); c != accepted {
		t.Errorf("a public client's family within its limits: %d %v, want 200", c, out)
	}
	// the caps are the settings in force at the use: each lowered to an hour refuses a public family of 3 hours, while a confidential one of the same
	// age (the settings of every client, 30 and 90 days) still refreshes
	for _, tc := range []struct{ key, idle, abs, back string }{
		{"identity.token.public_absolute_ttl", "1 hour", "3 hours", day30ms},
		{"identity.token.public_idle_ttl", "3 hours", "3 hours", "604800000"}, // back to the defaults, 30 and 7 days
	} {
		r.set(t, tc.key, oneHrMs)
		settle()
		pubRT := r.hand(t, uid, pub, tc.idle, tc.abs)
		if c, out := r.refresh(t, pubRT, pub); c != refusal || s(out, "error") != "invalid_grant" {
			t.Errorf("%s lowered to an hour: a public family of 3 hours: %d %v, want 400 invalid_grant", tc.key, c, out)
		}
		if n := r.familyLive(t, pubRT); n != 1 {
			t.Errorf("%s lowered: the refused rotation changed the public client's family: %d live tokens", tc.key, n)
		}
		if c, out := confRefresh(r.hand(t, uid, conf, tc.idle, tc.abs)); c != accepted {
			t.Errorf("%s lowered: a confidential client's family of the same age: %d %v, want 200", tc.key, c, out)
		}
		r.set(t, tc.key, tc.back)
	}
	settle()
	// the client's method is read at the use: the confidential client's family becomes public's when the client is made public (a stricter flag)
	rt := r.hand(t, uid, conf, "10 days", "10 days")
	if _, err := r.pool.Exec(ctx, `UPDATE oauth_clients SET token_endpoint_auth_method = 'none' WHERE client_id = $1`, conf); err != nil {
		t.Fatal(err)
	}
	if c, out := r.refresh(t, rt, conf); c != refusal {
		t.Errorf("a client made public since: %d %v, want its family capped at its use", c, out)
	}
}
