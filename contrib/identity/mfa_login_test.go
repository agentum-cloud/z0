// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// factorOf writes a factor of the user, confirmed or not, with the recovery codes given.
func factorOf(t *testing.T, m *Module, pool *pgxpool.Pool, uid string, confirmed bool, recovery ...string) (secret []byte) {
	t.Helper()
	secret = make([]byte, totpBytes)
	_, _ = rand.Read(secret)
	sealed, err := m.seal(uid, "totp", secret)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `INSERT INTO identity.mfa (user_id, sealed, confirmed_at) VALUES ($1, $2, CASE WHEN $3 THEN now() END)`, uid, sealed, confirmed)
	for _, c := range recovery {
		d := sha256.Sum256([]byte(c))
		exec(t, pool, `INSERT INTO identity.recovery (user_id, digest) VALUES ($1, $2)`, uid, d[:])
	}
	return secret
}

func totpNow(t *testing.T, pool *pgxpool.Pool, secret []byte) string {
	t.Helper()
	var step uint64
	if err := pool.QueryRow(context.Background(), `SELECT `+totpStepSQL).Scan(&step); err != nil {
		t.Fatal(err)
	}
	return hotp(secret, step, totpDigits)
}

// T8, T10: the login page of the provider gives no session and no code to an enrolled user before the second step; the session and the ID
// token then say what was done.
func TestMFALoginPageAsksTheSecondStep(t *testing.T) {
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	recovery := strings.Repeat("B", recoveryChars)
	secret := factorOf(t, m, pool, uid, true, recovery)
	c := oidcClient(t, pool, nil)
	field := regexp.MustCompile(`name="challenge" value="(z0mf_[^"]+)"`)
	for _, code := range []string{totpNow(t, pool, secret), recovery} {
		a := newAgent(t, m)
		v, chal := pkce()
		id := reqID(a.do("GET", authz(c, chal, "scope", "openid email"), nil))
		before := countWhere(t, pool, "identity.token", `kind = 'browser'`)
		w := a.login(id, "ann@example.com", goodPassword)
		ch := field.FindStringSubmatch(w.Body.String())
		if w.Code != 200 || ch == nil || a.cookies[cookieSession] != "" || !strings.Contains(w.Body.String(), `id="code"`) {
			t.Fatalf("the password at the page: %d %s %v", w.Code, w.Body.String(), a.cookies)
		}
		if n := countWhere(t, pool, "identity.token", `kind = 'browser'`); n != before {
			t.Fatalf("a password alone made a browser session: %d, were %d", n, before)
		}
		form := func(code, csrf string) url.Values {
			return url.Values{"request": {id}, "csrf": {csrf}, "challenge": {ch[1]}, "code": {code}}
		}
		if w = a.do("POST", "/mfa", form(code, "x")); w.Code != 400 || a.cookies[cookieSession] != "" {
			t.Fatalf("without the CSRF token: %d", w.Code)
		}
		if w = a.do("POST", "/mfa", form("000", a.cookies[cookieCSRF])); w.Code != 401 || !strings.Contains(w.Body.String(), `id="error"`) || a.cookies[cookieSession] != "" {
			t.Fatalf("a wrong code: %d %s", w.Code, w.Body.String())
		}
		if w = a.do("POST", "/mfa", form(code, a.cookies[cookieCSRF])); w.Code != 303 || a.cookies[cookieSession] == "" {
			t.Fatalf("the second step: %d %s", w.Code, w.Body.String())
		}
		var amr []string
		if err := pool.QueryRow(context.Background(), `SELECT amr FROM identity.token WHERE digest = $1 AND kind = 'browser'`, digestOf(a.cookies[cookieSession])).Scan(&amr); err != nil || strings.Join(amr, " ") != "pwd otp mfa" {
			t.Fatalf("the session's amr: %v %v", amr, err)
		}
		if w = a.do("GET", w.Header().Get("Location"), nil); w.Code == 200 {
			w = consentSees(t, m, a, url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"approve"}})
		}
		u, _ := url.Parse(w.Header().Get("Location"))
		st, out, _ := a.token(exchange(u.Query().Get("code"), v, c))
		if st != 200 {
			t.Fatalf("token: %d %v", st, out)
		}
		_, cl := claimsOf(t, out["id_token"].(string))
		if got, _ := cl["amr"].([]any); !slices.Equal(got, []any{"pwd", "otp", "mfa"}) {
			t.Errorf("the ID token's amr: %v", cl["amr"])
		}
	}
}

// consentSees posts the consent through an assembled app. T17's last part: the question it puts to the rules meets the amr and the instant of
// the browser session, with the types [Module.Verify] gives them (contrib/policy reads no other).
func consentSees(t *testing.T, m *Module, a *agent, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var seen map[string]any
	grants := z0.WithSeed([]byte(`[{"name":"oauth_grant","resource":"oauth_grant","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`))
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	app, err := z0.New(m.Resources(), append(m.Options(), z0.WithPool(m.pool), grants, z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	double := m.consent
	m.consent = seeingConsent{&seen}
	defer func() { m.consent = double }()
	asked := func(method, path, body string) *httptest.ResponseRecorder {
		seen = nil
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range a.cookies {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		amr, _ := seen["amr"].([]string)
		at, ok := seen["auth_time"].(int64)
		if !slices.Equal(amr, []string{"pwd", "otp", "mfa"}) || !ok || time.Since(time.Unix(at, 0)).Abs() > time.Minute {
			t.Fatalf("the question of %s %s saw %#v (%d %s)", method, path, seen, w.Code, w.Body.String())
		}
		return w
	}
	w := asked("POST", "/consent", form.Encode())
	asked("GET", accountPath, "") // the person's own grants are asked with the same claims
	return w
}

// seeingConsent is the module's asker that keeps the claims each question is put with.
type seeingConsent struct{ seen *map[string]any }

func (s seeingConsent) MayConsent(ctx context.Context, bs bsession, c client, scopes, audience []string, at time.Time) (bool, error) {
	*s.seen = bs.claims()
	return allowedConsent{}.MayConsent(ctx, bs, c, scopes, audience, at)
}

func (s seeingConsent) MayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error) {
	*s.seen = who.Claims
	return allowedConsent{}.MayManage(ctx, who, op, grant)
}

var mfaPage = regexp.MustCompile(`name="request" value="([^"]+)".*name="challenge" value="(z0mf_[^"]+)"`)

// stepped answers the second-step page w with the current code of secret and follows the request to its code ("" when none came).
func (a *agent) stepped(t *testing.T, pool *pgxpool.Pool, w *httptest.ResponseRecorder, secret []byte) string {
	t.Helper()
	f := mfaPage.FindStringSubmatch(w.Body.String())
	if w.Code != 200 || f == nil {
		t.Fatalf("no second step: %d %s", w.Code, w.Body)
	}
	if w = a.do("POST", "/mfa", url.Values{"request": {f[1]}, "csrf": {a.cookies[cookieCSRF]}, "challenge": {f[2]}, "code": {totpNow(t, pool, secret)}}); w.Code != 303 {
		t.Fatalf("the second step: %d %s", w.Code, w.Body)
	}
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code == 200 {
		w = a.do("POST", "/consent", url.Values{"request": {f[1]}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"approve"}})
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	return u.Query().Get("code")
}

// RFC 9470 5 and 7, OIDC Core 3.1.2.1 and 2: acr_values holding the multi-factor URI makes a password session take the second step, and the ID token
// says acr; a user with no factor, or only values the server cannot meet, get unmet_authentication_requirements; a password login says no acr.
func TestACRValuesAskTheSecondStep_Spec_RFC9470_5(t *testing.T) {
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	code, w := a.code(c, "ann@example.com", chal, "scope", "openid")
	st, out, _ := a.token(exchange(code, v, c))
	if st != 200 {
		t.Fatalf("token %d %v %d", st, out, w.Code)
	}
	if _, cl := claimsOf(t, out["id_token"].(string)); cl["acr"] != nil {
		t.Errorf("a password login says acr: %v", cl)
	}
	_, chal = pkce()
	w = a.do("GET", authz(c, chal, "scope", "openid", "acr_values", acrMFA), nil) // a user with no factor cannot meet it
	if u, _ := url.Parse(w.Header().Get("Location")); u == nil || u.Query().Get("error") != "unmet_authentication_requirements" || u.Query().Get("state") != "st-1" {
		t.Errorf("no factor: %d %v %s", w.Code, w.Header(), w.Body)
	}
	// values the server does not know are voluntary, never an error (OIDC Core 3.1.2.1; the OIDF test OIDCCEnsureRequestWithAcrValuesSucceeds sends "1 2")
	for _, acr := range []string{"urn:example:loa:high", "1 2"} {
		v, chal := pkce()
		code, w := a.code(c, "ann@example.com", chal, "scope", "openid", "acr_values", acr)
		st, out, _ := a.token(exchange(code, v, c))
		if st != 200 {
			t.Fatalf("acr_values %q: token %d %v %d %v", acr, st, out, w.Code, w.Header())
		}
		if _, cl := claimsOf(t, out["id_token"].(string)); cl["acr"] != nil {
			t.Errorf("acr_values %q of a password login says acr: %v", acr, cl)
		}
	}
	secret := factorOf(t, m, pool, uid, true) // the session was made before the factor: its amr is pwd
	v, chal = pkce()
	code = a.stepped(t, pool, a.do("GET", authz(c, chal, "scope", "openid", "acr_values", "urn:example:loa:high "+acrMFA), nil), secret)
	if st, out, _ = a.token(exchange(code, v, c)); st != 200 {
		t.Fatalf("token %d %v", st, out)
	}
	if _, cl := claimsOf(t, out["id_token"].(string)); cl["acr"] != acrMFA || !slices.Contains(cl["amr"].([]any), any("mfa")) {
		t.Errorf("the ID token of the second step: %v", cl)
	}
}

// RFC 9470 4: acr_values and max_age are OAuth parameters, read on a request without the scope openid too: the multi-factor URI makes a
// password session of a user with a factor take the second step, and max_age 0 sends a signed-in user to the login page.
func TestACRValuesAndMaxAgeWithoutOpenID_Spec_RFC9470_4(t *testing.T) {
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	secret := factorOf(t, m, pool, uid, true) // the session's amr is pwd
	_, chal = pkce()
	if code := a.stepped(t, pool, a.do("GET", authz(c, chal, "acr_values", acrMFA), nil), secret); code == "" {
		t.Fatal("no code after the second step")
	}
	_, chal = pkce()
	if w := a.do("GET", authz(c, chal, "max_age", "0"), nil); !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("max_age 0 without openid: %d %v", w.Code, w.Header())
	}
}

// pendingFor makes n pending rows of the user, as n right passwords would.
func pendingFor(t *testing.T, m *Module, uid string, n int) (chs []string) {
	t.Helper()
	for range n {
		var ch string
		if err := m.serializable(context.Background(), false, func(tx pgx.Tx) (e error) {
			ch, e = m.pendingStep(context.Background(), tx, uid, []string{"pwd"})
			return e
		}); err != nil || ch == "" {
			t.Fatal(ch, err)
		}
		chs = append(chs, ch)
	}
	return chs
}

// T3, T14 at once: one right code over many challenges is one login, and one challenge with many codes is one login that spends one code.
func TestMFASecondStepAtOnce(t *testing.T) {
	m, pool, _ := pm(t)
	m.thrSet.attempts.Default = 1000 // the throttle is not what this test looks at
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	var recovery []string
	for _, c := range "ABCDEFGHIJ" {
		recovery = append(recovery, strings.Repeat(string(c), recoveryChars))
	}
	secret := factorOf(t, m, pool, uid, true, recovery...)
	logins := func(n int, body func(i int) map[string]string) (ok int32) {
		var won atomic.Int32
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				if c, _, _ := post(m, "/auth/login/mfa", "192.0.2.1:1", body(i)); c == 200 {
					won.Add(1)
				}
			})
		}
		wg.Wait()
		return won.Load()
	}
	access := func() int { return countWhere(t, pool, "identity.token", `kind = 'access'`) }

	chs, code := pendingFor(t, m, uid, 100), totpNow(t, pool, secret)
	if won := logins(len(chs), func(i int) map[string]string { return map[string]string{"challenge": chs[i], "code": code} }); won != 1 || access() != 1 {
		t.Fatalf("one code over 100 challenges: %d logins, %d access tokens", won, access())
	}
	one := pendingFor(t, m, uid, 1)[0]
	if won := logins(len(recovery), func(i int) map[string]string {
		return map[string]string{"challenge": one, "recovery_code": recovery[i]}
	}); won != 1 || access() != 2 {
		t.Fatalf("one challenge, ten codes: %d logins, %d access tokens", won, access())
	}
	if n := countWhere(t, pool, "identity.recovery", `used_at IS NOT NULL`); n != 1 {
		t.Fatalf("%d codes spent by one login", n)
	}
}

// T13: logins that run while a factor is confirmed issue a pair or ask the second step; none that starts after the confirm gets a pair.
func TestMFAConfirmAgainstLogins(t *testing.T) {
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	factorOf(t, m, pool, uid, false)
	var confirmed atomic.Bool
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 20 {
				after := confirmed.Load()
				p, err := m.loginPair(context.Background(), uid, "pwd")
				var step pendingLogin
				switch {
				case errors.As(err, &step) && p.access == "":
				case errors.Is(err, errContention):
				case err != nil:
					t.Error(err)
				case after:
					t.Error("a pair for a login that started after the factor was confirmed")
				}
			}
		})
	}
	if err := m.serializable(context.Background(), false, func(tx pgx.Tx) error {
		_, e := tx.Exec(context.Background(), `UPDATE identity.mfa SET confirmed_at = now()`)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	confirmed.Store(true)
	wg.Wait()
	var step pendingLogin
	if p, err := m.loginPair(context.Background(), uid, "pwd"); !errors.As(err, &step) || p.access != "" {
		t.Fatal(p, err)
	}
}

// The M1 migration rewrites the amr of a login by a mail code made before it ({otp}, which a rule reads as a second factor) and no other.
func TestMFAMigrationRewritesOldOTPAmr(t *testing.T) {
	m, pool, _ := pm(t)
	uid, _ := loginAs(t, m, "ann@example.com")
	exec(t, pool, `UPDATE identity.token SET amr = CASE kind WHEN 'access' THEN '{otp}'::text[] ELSE '{pwd,otp,mfa}' END WHERE actor = $1`, uid)
	sql, err := os.ReadFile("migrations/20261208000001_identity_mfa_validate.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, string(sql))
	if n := count(t, pool, `SELECT count(*) FROM identity.token WHERE actor = $1 AND (kind = 'access' AND amr = '{email}' OR kind = 'refresh' AND amr = '{pwd,otp,mfa}')`, uid); n != 2 {
		t.Fatalf("rows with the wanted amr: %d, want 2", n)
	}
}
