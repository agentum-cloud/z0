// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

const (
	cb     = "https://app.example.com/cb"
	apiRes = "https://api.example.com"
)

// asker is the test double of the question about a person's grants (it says yes to the kinds listed), and it counts the consents: heard,
// the module's spy, is told of each write of a grant the consent makes (its row is the consent question) and keeps its scopes.
type asker struct {
	kinds map[z0.Kind]bool
	n     atomic.Int32
	last  atomic.Value // the scopes of the last consent, space separated
}

func (a *asker) heard(req z0.Request, _ z0.Principal) {
	if req.Resource == "oauth_grant" {
		a.n.Add(1)
		a.last.Store(req.New["scopes"])
	}
}

// MayManage says yes to the kinds listed for the listing and the ending of a person's own grants, like the rig's rows do for a person.
func (a *asker) MayManage(_ context.Context, who z0.Principal, _ z0.Op, _ map[string]any) (bool, error) {
	return a.kinds[who.Kind], nil
}

// pm starts a provider module over a fresh database with a double that lets persons consent.
func pm(t *testing.T) (*Identity, *pgxpool.Pool, *asker) {
	t.Helper()
	return pmWith(t, "notes:read", "notes:write")
}

// pmWith is pm with the scopes the module declares.
func pmWith(t *testing.T, scopes ...string) (*Identity, *pgxpool.Pool, *asker) {
	t.Helper()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithScopes(scopes...))
	a := &asker{kinds: map[z0.Kind]bool{z0.KindPerson: true}}
	m.grantsBy(a)
	m.Spy(a.heard)
	return m, pool, a
}

type cfx struct{ id, secret string }

type cOpts struct {
	name, scopes, ceiling, method, secret string
	source                                string // static (the deploy's, the default) or api, as the Hook writes it for a client made through the API
	pkce, trusted                         bool
	redirects                             []string
}

// newClient inserts a client row: by default a declared one (source static, as WithClients writes it).
func newClient(t *testing.T, pool *pgxpool.Pool, edit func(*cOpts)) cfx {
	t.Helper()
	o := cOpts{name: "Notes app", scopes: "notes:read notes:write offline_access", ceiling: "person", method: authNone, source: sourceStatic, pkce: true, redirects: []string{cb}}
	if edit != nil {
		edit(&o)
	}
	id := randomID(12)
	rj, _ := json.Marshal(o.redirects)
	_, err := pool.Exec(context.Background(), `INSERT INTO oauth_clients (id, version, created_at, updated_at, client_id, name, redirect_uris, allowed_scopes, kind_ceiling,
		token_endpoint_auth_method, pkce_required, trusted, source) VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, $3::jsonb, $4, $5, $6, $7, $8, $9)`,
		id, o.name, string(rj), o.scopes, o.ceiling, o.method, o.pkce, o.trusted, o.source)
	if err != nil {
		t.Fatal(err)
	}
	if o.secret != "" { // the secret of a confidential client is its own row (the module writes it so: createClient)
		exec(t, pool, `INSERT INTO oauth_client_secrets (id, version, created_at, updated_at, oauth_client_id, secret) SELECT gen_random_uuid(), 1, now(), now(), id, $2 FROM oauth_clients WHERE client_id = $1`,
			id, z0.DigestOf(o.secret))
	}
	return cfx{id, o.secret}
}

// agent is a browser: it keeps cookies.
type agent struct {
	t       *testing.T
	m       *Identity
	cookies map[string]string
	through http.Handler // another assembled app that the browser goes through instead of served(m) (nil: served(m))
	kind    string       // the field kind of the last consent page the browser was shown
	mark    string       // and its field mark
}

// consentForm is what the last consent page the agent was shown posts: its own kind field among the others.
func (a *agent) consentForm(id, decision string) url.Values {
	return url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {decision}, "kind": {a.kind}, "mark": {a.mark}}
}

func newAgent(t *testing.T, m *Identity) *agent {
	return &agent{t: t, m: m, cookies: map[string]string{}}
}

func (a *agent) do(method, target string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	for k, v := range a.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	h := a.through // an app the test made itself (its module's handle is that app's: a second app over m would not own it)
	if h == nil {
		h = served(a.m) // every page test runs as deployed: what the app does to a request before the module is part of the answer
	}
	h.ServeHTTP(w, req)
	if f := kindField.FindStringSubmatch(w.Body.String()); f != nil {
		a.kind = f[1]
		if f = markField.FindStringSubmatch(w.Body.String()); f != nil { // (an application's own page may have none)
			a.mark = f[1]
		}
	}
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(a.cookies, c.Name)
		} else {
			a.cookies[c.Name] = c.Value
		}
	}
	return w
}

func pkce() (verifier, challenge string) {
	b := make([]byte, 32)
	for i := range b {
		b[i] = byte(i*7 + 3)
	}
	t, _ := newToken("")
	verifier = t
	d := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(d[:])
}

func authz(c cfx, chal string, extra ...string) string {
	q := url.Values{"response_type": {"code"}, "client_id": {c.id}, "redirect_uri": {cb}, "state": {"st-1"}, "scope": {"notes:read"}}
	if chal != "" {
		q.Set("code_challenge", chal)
		q.Set("code_challenge_method", "S256")
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if extra[i+1] == "" {
			q.Del(extra[i])
		} else {
			q.Set(extra[i], extra[i+1])
		}
	}
	return "/authorize?" + q.Encode()
}

func reqID(w *httptest.ResponseRecorder) string {
	u, _ := url.Parse(w.Header().Get("Location"))
	return u.Query().Get("request")
}

// login signs the agent in at the login page of a request.
func (a *agent) login(id, email, password string) *httptest.ResponseRecorder {
	a.do("GET", "/login?request="+url.QueryEscape(id), nil)
	return a.do("POST", "/login", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {email}, "password": {password}})
}

// consent opens the consent page of a request and answers it.
func (a *agent) consent(id, decision string, hdr ...string) *httptest.ResponseRecorder {
	w := a.do("GET", "/consent?request="+url.QueryEscape(id), nil)
	if w.Code != 200 {
		return w
	}
	return a.do("POST", "/consent", a.consentForm(id, decision), hdr...)
}

// code runs the whole round trip for a client and returns the code and the redirect it came in (the code is "" when none was issued).
func (a *agent) code(c cfx, email, chal string, extra ...string) (code string, last *httptest.ResponseRecorder) {
	w := a.do("GET", authz(c, chal, extra...), nil)
	if strings.HasPrefix(w.Header().Get("Location"), "/login") {
		id := reqID(w)
		if w = a.login(id, email, goodPassword); w.Code != http.StatusSeeOther {
			return "", w
		}
	}
	if strings.HasPrefix(w.Header().Get("Location"), "/consent") {
		id := reqID(w)
		if w = a.do("GET", w.Header().Get("Location"), nil); w.Code == 200 {
			w = a.do("POST", "/consent", a.consentForm(id, "approve"))
		}
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	if u == nil {
		return "", w
	}
	return u.Query().Get("code"), w
}

func (a *agent) token(form url.Values, hdr ...string) (int, map[string]any, *httptest.ResponseRecorder) {
	w := a.do("POST", "/token", form, hdr...)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w
}

func exchange(code, verifier string, c cfx) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {cb}, "code_verifier": {verifier}, "client_id": {c.id}}
}

func countWhere(t *testing.T, pool *pgxpool.Pool, table, where string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table+" WHERE "+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func exec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

// issued runs the flow and redeems the code: the pair the client got.
func issued(t *testing.T, m *Identity, c cfx, email string, extra ...string) map[string]any {
	t.Helper()
	a := newAgent(t, m)
	v, chal := pkce()
	code, w := a.code(c, email, chal, extra...)
	if code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	st, out, _ := a.token(exchange(code, v, c))
	if st != 200 {
		t.Fatalf("token %d %v", st, out)
	}
	return out
}

func TestTheCodeFlowIssuesAToken_Spec_RFC6749_4_1_RFC7636_RFC9207_RFC8707(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	anyKindConsents(m) // a consent at the agent kind too
	signed(t, m, "ann@example.com", goodPassword, true)
	for _, ceiling := range []string{"person", "agent"} {
		c := newClient(t, pool, func(o *cOpts) { o.ceiling = ceiling })
		a := newAgent(t, m)
		v, chal := pkce()
		code, w := a.code(c, "ann@example.com", chal)
		loc, _ := url.Parse(w.Header().Get("Location"))
		if code == "" || loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != "https://id.example.com" || loc.Scheme+"://"+loc.Host+loc.Path != cb {
			t.Fatalf("the redirect %v", w.Header())
		}
		st, out, tw := a.token(exchange(code, v, c))
		if st != 200 || tw.Header().Get("Cache-Control") != "no-store" || out["token_type"] != "Bearer" {
			t.Fatalf("%d %v %v", st, out, tw.Header())
		}
		p, err := m.Verify(context.Background(), out["access_token"].(string))
		if err != nil {
			t.Fatal(err)
		}
		want := z0.Kind(ceiling)
		if p.Kind != want || p.Via != c.id || strings.Join(p.Scopes, " ") != "notes:read" || strings.Join(p.Audience, " ") != apiRes || p.Claims["client_id"] != c.id {
			t.Errorf("%s client: %+v", ceiling, p)
		}
		// a second time with the same code and the right verifier: refused, and what it issued is dead
		if st, out, _ := a.token(exchange(code, v, c)); st != 400 || out["error"] != "invalid_grant" {
			t.Errorf("code reuse: %d %v", st, out)
		}
		if _, err := m.Verify(context.Background(), out["access_token"].(string)); err == nil {
			t.Error("the first redemption is still live after a reuse")
		}
	}
}

func TestRedirectUriIsAnExactMatch_Spec_RFC9700_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	for _, ru := range []string{cb + "/", strings.ToUpper(cb), "https://app.example.com/cb?x=1", "https://app.example.com/cb#f", "https://app.example.com@evil.example/cb",
		"https://evil.example/cb", "https://app.example.com/%63b", "https://app.example.com/cb/../cb", "https://app.example.com:443/cb", "http://app.example.com/cb",
		"https://app.example.com.evil.example/cb", "https://localhost/cb", "javascript:alert(1)", "", " " + cb, cb + " "} {
		w := get(m, authz(c, chal, "redirect_uri", ru))
		if ru == "" {
			w = get(m, strings.Replace(authz(c, chal), "redirect_uri="+url.QueryEscape(cb)+"&", "", 1))
		}
		if w.Code != 400 || w.Header().Get("Location") != "" {
			t.Errorf("redirect_uri %q: %d %v", ru, w.Code, w.Header().Get("Location"))
		}
	}
	// an unknown client, no client, two clients, two redirects: shown, never redirected
	for _, q := range []string{"/authorize?response_type=code&client_id=nope&redirect_uri=" + url.QueryEscape(cb), "/authorize?response_type=code", authz(c, chal) + "&client_id=" + c.id, authz(c, chal) + "&redirect_uri=" + url.QueryEscape(cb)} {
		if w := get(m, q); w.Code != 400 || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d %v", q, w.Code, w.Header().Get("Location"))
		}
	}
	if w := get(m, authz(c, chal)); w.Code != http.StatusSeeOther {
		t.Errorf("the registered address itself: %d", w.Code)
	}
}

// signedIn is an agent with a live browser session of the user (it did one whole round trip for a client).
func signedIn(t *testing.T, m *Identity, c cfx, email string) *agent {
	t.Helper()
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, email, chal); code == "" {
		t.Fatalf("no session: %d %v", w.Code, w.Header())
	}
	return a
}

// RFC 9700 4.11.2 and OIDC Core 3.1.2.6: an error of the request is a page at a client anybody may make, and goes to the
// registered address of a static client once the user is signed in: at once for a signed-in user, after the login page for a visitor
// (TestRequestErrorOfAVisitorIsAnsweredAfterTheLogin follows the login).
func TestAuthorizeErrorsAreAPageUnlessASignedInUserAsksAStaticClient_Spec_RFC9700_4_11_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	dyn := newClient(t, pool, func(o *cOpts) { o.source = sourceDynamic })
	_, chal := pkce()
	a := signedIn(t, m, c, "ann@example.com")
	queries := func(c cfx) map[string]string {
		return map[string]string{
			"no challenge":       authz(c, "", "scope", "notes:read"),
			"plain":              authz(c, chal, "code_challenge_method", "plain"),
			"no method":          authz(c, chal, "code_challenge_method", ""),
			"short challenge":    authz(c, "abc"),
			"response_type":      authz(c, chal, "response_type", "token"),
			"twice":              authz(c, chal) + "&state=x",
			"request object":     authz(c, chal, "request", "eyJ"),
			"unknown scope":      authz(c, chal, "scope", "admin"),
			"keys scope":         authz(c, chal, "scope", "identity:keys"),
			"resource foreign":   authz(c, chal, "resource", "https://evil.example"),
			"resource suffix":    authz(c, chal, "resource", apiRes+"/mcp/x"),
			"resource lookalike": authz(c, chal, "resource", apiRes+".evil.example"),
		}
	}
	atDyn := queries(dyn)
	for name, q := range queries(c) {
		anon, anonStatic, w := get(m, atDyn[name]), get(m, q), a.do("GET", q, nil)
		if anon.Code != http.StatusBadRequest || anon.Header().Get("Location") != "" {
			t.Errorf("%s, signed out at a dynamic client: %d %v", name, anon.Code, anon.Header().Get("Location"))
		}
		if anonStatic.Code != http.StatusSeeOther || !strings.HasPrefix(anonStatic.Header().Get("Location"), loginPath+"?request=") {
			t.Errorf("%s, signed out at a static client: %d %v", name, anonStatic.Code, anonStatic.Header().Get("Location"))
		}
		if loc, _ := url.Parse(w.Header().Get("Location")); w.Code != http.StatusSeeOther || loc == nil || loc.Scheme+"://"+loc.Host+loc.Path != cb || loc.Query().Get("error") == "" || loc.Query().Get("iss") == "" {
			t.Errorf("%s, signed in at a static client: %d %v", name, w.Code, w.Header().Get("Location"))
		}
	}
	for name, want := range map[string]string{"resource foreign": "invalid_target", "plain": "invalid_request", "response_type": "unsupported_response_type", "unknown scope": "invalid_scope"} {
		if page := get(m, atDyn[name]).Body.String(); !strings.Contains(page, "("+want+")") {
			t.Errorf("%s: the page does not say %s: %s", name, want, page)
		}
		if loc, _ := url.Parse(a.do("GET", queries(c)[name], nil).Header().Get("Location")); loc == nil || loc.Query().Get("error") != want {
			t.Errorf("%s: the redirect does not say %s: %v", name, want, loc)
		}
	}
}

func TestTheAudienceIsOnlyTheResourceAsked_Spec_RFC8707(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	out := issued(t, m, c, "ann@example.com", "resource", apiRes+"/mcp")
	p, _ := m.Verify(context.Background(), out["access_token"].(string))
	if strings.Join(p.Audience, " ") != apiRes+"/mcp" {
		t.Errorf("audience %v", p.Audience)
	}
}

func TestPKCEIsBoundToTheCode_Spec_RFC7636_4_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	v1, chal1 := pkce()
	v2, _ := pkce()
	code, _ := a.code(c, "ann@example.com", chal1)
	for name, form := range map[string]url.Values{
		"wrong verifier": exchange(code, v2, c), "no verifier": exchange(code, "", c), "short verifier": exchange(code, "abc", c),
		"wrong redirect": func() url.Values { f := exchange(code, v1, c); f.Set("redirect_uri", cb+"/"); return f }(),
		"no redirect":    func() url.Values { f := exchange(code, v1, c); f.Del("redirect_uri"); return f }(),
	} {
		want := "invalid_grant"
		if name == "no verifier" || name == "no redirect" {
			want = "invalid_request" // RFC 6749 5.2: a required parameter is missing
		}
		if st, out, _ := a.token(form); st != 400 || out["error"] != want {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	// the refusals changed nothing: the right request still redeems the code
	if st, out, _ := a.token(exchange(code, v1, c)); st != 200 {
		t.Errorf("the code was spent by a request that did not match: %d %v", st, out)
	}
}

func TestACodeIsOfOneClientAndDiesWithTheGrantAndTheUser_Spec_RFC6749_4_1_3(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	other := newClient(t, pool, func(o *cOpts) { o.method = authBasic; o.secret = strings.Repeat("s", 40) })
	a := newAgent(t, m)
	v, chal := pkce()
	for name, mutate := range map[string]func(code string){
		"another client": func(code string) {
			f := exchange(code, v, other)
			f.Del("client_id")
			if st, out, _ := a.token(f, "Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(other.id+":"+other.secret))); st != 400 || out["error"] != "invalid_grant" {
				t.Errorf("another client: %d %v", st, out)
			}
		},
		"expired": func(string) {
			exec(t, pool, `UPDATE token SET expires_at = now() - interval '1 second' WHERE kind = 'code'`)
		},
		"grant revoked": func(string) {
			if found, err := m.RevokeGrant(appCtx(m), uid, c.id); err != nil || !found {
				t.Fatal(found, err)
			}
		},
		"reset": func(string) {
			resetOf(t, m, uid)
		},
		"user disabled": func(string) { exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid) },
	} {
		code, _ := a.code(c, "ann@example.com", chal)
		if code == "" {
			t.Fatalf("%s: no code", name)
		}
		mutate(code)
		if name != "another client" {
			if st, out, _ := a.token(exchange(code, v, c)); st != 400 || out["error"] != "invalid_grant" {
				t.Errorf("%s: %d %v", name, st, out)
			}
		}
		exec(t, pool, `UPDATE users SET disabled_at = NULL WHERE id = $1`, uid)
		exec(t, pool, `UPDATE token SET deleted_at = now() WHERE kind IN ('code', 'access', 'refresh')`)
		exec(t, pool, `UPDATE oauth_grants SET deleted_at = now()`)
	}
}

func TestParallelRedemptionOfOneCodeLeavesAtMostOneFamily(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal)
	// An issue takes one connection (the question reads through its transaction), so 50 redemptions on a pool of 12 never wait for a
	// connection while holding one: every request is answered (200 or 400, never a 503 at its deadline) and no transaction sits idle for a second.
	watch, err := pgx.Connect(context.Background(), pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watch.Close(context.Background()) }()
	var idle atomic.Int64 // the longest an open transaction sat idle, in milliseconds
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			var ms float64
			if err := watch.QueryRow(context.Background(), `SELECT coalesce(max(extract(epoch FROM now() - state_change)) * 1000, 0) FROM pg_stat_activity WHERE datname = current_database() AND state = 'idle in transaction'`).Scan(&ms); err == nil && int64(ms) > idle.Load() {
				idle.Store(int64(ms))
			}
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	began := time.Now()
	var wg sync.WaitGroup
	var ok atomic.Int32
	answers := make(chan int, 50)
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, _, _ := newAgent(t, m).token(exchange(code, v, c))
			if st == 200 {
				ok.Add(1)
			}
			answers <- st
		}()
	}
	wg.Wait()
	close(stop)
	<-stopped
	close(answers)
	for st := range answers {
		if st != 200 && st != 400 {
			t.Errorf("a redemption was answered %d: it waited for a connection until its deadline", st)
		}
	}
	// a holder that waited for a second connection would wait for the request's 30 s deadline, the pool's 12 all held: a 503, above
	if d := time.Since(began); d > 15*time.Second*raceScale {
		t.Errorf("50 redemptions took %v", d)
	}
	if ms := idle.Load(); ms > min(1000*raceScale, 4000) { // below the store's 5 s idle_in_transaction bound, which would end the transaction first
		t.Errorf("a transaction sat idle for %d ms", ms)
	}
	if ok.Load() > 1 {
		t.Errorf("%d redemptions of one code", ok.Load())
	}
	if n := countWhere(t, pool, "token", "kind = 'access' AND client_id = $1", c.id); n > 1 {
		t.Errorf("%d families from one code", n)
	}
	if n := countWhere(t, pool, "token", "kind IN ('access', 'refresh') AND client_id = $1 AND deleted_at IS NULL AND family IN (SELECT family FROM token WHERE kind = 'code' AND used_at IS NOT NULL)", c.id); n > 2 {
		t.Errorf("%d live tokens", n)
	}
}

func TestClientAuthentication_Spec_RFC6749_2_3_and_3_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	secret := strings.Repeat("k", 40)
	basic := newClient(t, pool, func(o *cOpts) { o.method = authBasic; o.secret = secret })
	post := newClient(t, pool, func(o *cOpts) { o.method = authPost; o.secret = "p" + secret })
	pub := newClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	bh := func(id, s string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(id+":"+s)) }
	code, _ := a.code(basic, "ann@example.com", chal)
	before := countWhere(t, pool, "token", "true")
	f := exchange(code, v, basic)
	f.Del("client_id")
	for name, try := range map[string]func() (int, map[string]any, *httptest.ResponseRecorder){
		"wrong secret": func() (int, map[string]any, *httptest.ResponseRecorder) {
			return a.token(f, "Authorization", bh(basic.id, "x"+secret))
		},
		"no secret": func() (int, map[string]any, *httptest.ResponseRecorder) {
			return a.token(f, "Authorization", bh(basic.id, ""))
		},
		"unknown client": func() (int, map[string]any, *httptest.ResponseRecorder) {
			return a.token(f, "Authorization", bh("nope", secret))
		},
		"secret in form": func() (int, map[string]any, *httptest.ResponseRecorder) {
			g := exchange(code, v, basic)
			g.Set("client_secret", secret)
			return a.token(g)
		},
		"id only": func() (int, map[string]any, *httptest.ResponseRecorder) { return a.token(exchange(code, v, basic)) },
		"post by header": func() (int, map[string]any, *httptest.ResponseRecorder) {
			return a.token(f, "Authorization", bh(post.id, post.secret))
		},
	} {
		st, out, w := try()
		if st != 401 && st != 400 || out["error"] != "invalid_client" && out["error"] != "invalid_request" && out["error"] != "invalid_grant" {
			t.Errorf("%s: %d %v", name, st, out)
		}
		if name != "post by header" && name != "secret in form" && st == 401 && w.Header().Get("WWW-Authenticate") == "" && name != "id only" {
			t.Errorf("%s: no WWW-Authenticate for a failed Basic", name)
		}
	}
	if after := countWhere(t, pool, "token", "true"); after != before || countWhere(t, pool, "token", "kind = 'code' AND used_at IS NOT NULL") != 0 {
		t.Errorf("a failed authentication wrote: %d rows before, %d after", before, after)
	}
	if st, out, _ := a.token(f, "Authorization", bh(basic.id, secret)); st != 200 {
		t.Errorf("the right secret: %d %v", st, out)
	}
	// RFC 6749 2.3.1, 2.3.2: a public client has no secret; one sent by either way is 401 and the code is not used; with no PKCE it gets no code
	v2, chal2 := pkce()
	code2, _ := a.code(pub, "ann@example.com", chal2)
	g := exchange(code2, v2, pub)
	g.Set("client_secret", "whatever")
	if st, out, _ := a.token(g); st != 401 || out["error"] != "invalid_client" {
		t.Errorf("public client with a secret: %d %v", st, out)
	}
	g.Del("client_secret")
	if st, out, w := a.token(g, "Authorization", bh(pub.id, "whatever")); st != 401 || out["error"] != "invalid_client" || w.Header().Get("WWW-Authenticate") == "" {
		t.Errorf("public client by Basic with a made-up secret: %d %v %v", st, out, w.Header())
	}
	if st, out, _ := a.token(g); st != 200 {
		t.Errorf("public client by its id: %d %v", st, out)
	}
	v3, chal3 := pkce()
	code3, _ := a.code(pub, "ann@example.com", chal3)
	if st, out, _ := a.token(exchange(code3, v3, pub), "Authorization", bh(pub.id, "")); st != 200 { // an empty secret is no secret (2.3.1)
		t.Errorf("public client by Basic with an empty secret: %d %v", st, out)
	}
	if code, w := a.code(pub, "ann@example.com", ""); code != "" || !invalidRequestAt(w) { // signed in at a static client: the error is at its address
		t.Errorf("no PKCE: %d %v", w.Code, w.Header().Get("Location"))
	}
	// a public client uses PKCE whatever its row says (RFC 9700 2.1.1): pkce_required false is for a client that authenticates
	exec(t, pool, `UPDATE oauth_clients SET pkce_required = false WHERE client_id = $1`, pub.id)
	if code, _ := a.code(pub, "ann@example.com", ""); code != "" {
		t.Error("a public client with pkce_required false got a code with no challenge")
	}
}

func TestConsentIsAskedForEveryGrantAndAClientNameIsEscaped(t *testing.T) {
	t.Parallel()
	m, pool, asked := pm(t)
	servedWith(m) // the rig's identity-writes-grant: a person alone consents, an agent session is refused below
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	evil := newClient(t, pool, func(o *cOpts) { o.name = `<script>alert(1)</script>"x` })
	a := newAgent(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(evil, chal), nil)
	id := reqID(w)
	if w = a.login(id, "ann@example.com", goodPassword); w.Code != 303 {
		t.Fatalf("login %d", w.Code)
	}
	page := a.do("GET", "/consent?request="+url.QueryEscape(id), nil)
	body := page.Body.String()
	if page.Code != 200 || strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") || !strings.Contains(body, `id="submit_button"`) || !strings.Contains(body, `id="deny_button"`) {
		t.Errorf("consent page: %d %s", page.Code, body)
	}
	h := page.Header()
	csp := h.Get("Content-Security-Policy")
	if h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe-inline") || h.Get("X-Frame-Options") != "DENY" {
		t.Errorf("headers %v", h)
	}
	// CSRF: another origin, no token, a wrong token
	post := func(f url.Values, hdr ...string) int { return a.do("POST", "/consent", f, hdr...).Code }
	if c := post(a.consentForm(id, "approve"), "Origin", "https://evil.example"); c != 403 {
		t.Errorf("cross-origin consent: %d", c)
	}
	if c := post(url.Values{"request": {id}, "decision": {"approve"}}); c != 400 {
		t.Errorf("no csrf field: %d", c)
	}
	if c := post(url.Values{"request": {id}, "csrf": {strings.Repeat("a", 43)}, "decision": {"approve"}}); c != 400 {
		t.Errorf("wrong csrf: %d", c)
	}
	if n := countWhere(t, pool, "oauth_grants", "true"); n != 0 {
		t.Fatalf("a refused consent wrote %d grants", n)
	}
	// a session of the kind the policy does not name: no grant, the question was asked
	exec(t, pool, `UPDATE token SET principal_kind = 'agent' WHERE kind = 'browser'`)
	before := asked.n.Load()
	a.do("GET", "/consent?request="+url.QueryEscape(id), nil) // the page of the session as it is now, with its kind
	if c := post(a.consentForm(id, "approve")); c != 403 || countWhere(t, pool, "oauth_grants", "true") != 0 || asked.n.Load() == before {
		t.Errorf("an agent session consented: %d", c)
	}
	exec(t, pool, `UPDATE token SET principal_kind = 'person' WHERE kind = 'browser'`)
	// deny redirects an error with the state; approve gives the grant of the user for the client
	w = a.do("POST", "/consent", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"deny"}})
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "error=access_denied") || !strings.Contains(loc, "state=st-1") || !strings.Contains(loc, "iss=") {
		t.Errorf("deny: %d %s", w.Code, loc)
	}
	if code, _ := a.code(evil, "ann@example.com", chal); code == "" {
		t.Fatal("approve gave no code")
	}
	if n := countWhere(t, pool, "oauth_grants", "actor_id = $1 AND client_id = $2 AND revoked_at IS NULL", uid, evil.id); n != 1 {
		t.Errorf("%d live grants", n)
	}
}

func TestATrustedClientSkipsThePageNeverTheQuestion(t *testing.T) {
	t.Parallel()
	m, pool, asked := pm(t)
	servedWith(m) // the rig's identity-writes-grant: a person alone consents, a service session is refused below
	signed(t, m, "ann@example.com", goodPassword, true)
	trusted := newClient(t, pool, func(o *cOpts) { o.trusted = true })
	_, chal := pkce()
	a := newAgent(t, m)
	exec(t, pool, `UPDATE oauth_clients SET trusted = true`)
	// the session's kind is refused by the policy: no grant and no code
	w := a.do("GET", authz(trusted, chal), nil)
	if w = a.login(reqID(w), "ann@example.com", goodPassword); w.Code != 303 {
		t.Fatalf("login %d", w.Code)
	}
	exec(t, pool, `UPDATE token SET principal_kind = 'service' WHERE kind = 'browser'`)
	w = a.do("GET", w.Header().Get("Location"), nil)
	if w.Code != 403 || strings.Contains(w.Header().Get("Location"), "code=") || countWhere(t, pool, "oauth_grants", "true") != 0 || countWhere(t, pool, "token", "kind = 'code'") != 0 {
		t.Errorf("a trusted client got through a refused session: %d %v", w.Code, w.Header())
	}
	// allowed: no page, a code, one question (the write's own row)
	exec(t, pool, `UPDATE token SET principal_kind = 'person' WHERE kind = 'browser'`)
	before := asked.n.Load()
	code, w := a.code(trusted, "ann@example.com", chal)
	if code == "" || asked.n.Load() != before+1 || countWhere(t, pool, "oauth_grants", "true") != 1 {
		t.Errorf("a trusted client with an allowed session: %q %d %v", code, asked.n.Load()-before, w.Header())
	}
}

func TestTheBrowserSession_Cookie_Fixation_AndTheCSRFOfTheLogin(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	a := newAgent(t, m)
	w := a.do("GET", authz(c, chal), nil)
	id := reqID(w)
	planted := "z0bs_" + strings.Repeat("A", 43)
	a.cookies[cookieSession] = planted
	// cross-origin and token-less login posts are refused and no session is made
	a.do("GET", "/login?request="+id, nil)
	f := url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {goodPassword}}
	if w := a.do("POST", "/login", f, "Origin", "https://evil.example"); w.Code != 403 {
		t.Errorf("cross-origin login %d", w.Code)
	}
	f.Del("csrf")
	if w := a.do("POST", "/login", f); w.Code != 400 {
		t.Errorf("login without a csrf token %d", w.Code)
	}
	if n := countWhere(t, pool, "token", "kind = 'browser'"); n != 0 {
		t.Fatalf("%d sessions made by refused logins", n)
	}
	// the page of an unknown request, and a wrong password, make no session
	if w := a.login(id, "ann@example.com", "wrong password here"); w.Code != 401 || countWhere(t, pool, "token", "kind = 'browser'") != 0 {
		t.Errorf("wrong password %d", w.Code)
	}
	w = a.login(id, "ann@example.com", goodPassword)
	var ck *http.Cookie
	for _, x := range w.Result().Cookies() {
		if x.Name == cookieSession {
			ck = x
		}
	}
	if ck == nil || ck.Value == planted || !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" || ck.Domain != "" || ck.MaxAge <= 0 {
		t.Fatalf("session cookie %+v", ck)
	}
	var stored string
	if err := pool.QueryRow(context.Background(), `SELECT digest FROM token WHERE kind = 'browser'`).Scan(&stored); err != nil || stored != z0.DigestOf(ck.Value) {
		t.Errorf("the row is not the digest of the cookie: %v", err)
	}
	if _, err := m.Verify(context.Background(), ck.Value); err == nil {
		t.Error("the cookie is a bearer token")
	}
	// a second login rotates: the old row is revoked
	a.login(id, "ann@example.com", goodPassword)
	if n := countWhere(t, pool, "token", "kind = 'browser' AND deleted_at IS NULL"); n != 1 {
		t.Errorf("%d live browser sessions after two logins", n)
	}
	// idle and absolute lifetimes end the session
	exec(t, pool, `UPDATE token SET used_at = now() - interval '30 days' WHERE kind = 'browser'`)
	if w := a.do("GET", authz(c, chal), nil); !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("an idle session was accepted: %v", w.Header().Get("Location"))
	}
}

func TestAllowsAreRead_TheHookFillsTheClient(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{}.Hook()
	ctx := context.Background()
	rec := func() map[string]any {
		return map[string]any{"redirect_uris": []any{cb}, "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false, "source": sourceStatic, "signup_mode": signupModeClosed}
	}
	r := rec()
	if err := hook(ctx, z0.Request{Op: z0.OpCreate, Kind: z0.KindAgent, Actor: "bob"}, r); err != nil {
		t.Fatal(err)
	}
	if r["client_id"] == "" || r["source"] != sourceAPI {
		t.Errorf("create: %v", r)
	}
	// an update that changes nothing passes; one that lowers the ceiling passes
	old := map[string]any{}
	for k, v := range r {
		old[k] = v
	}
	n := rec()
	for k, v := range old {
		n[k] = v
	}
	n["name"] = "renamed"
	if err := hook(ctx, z0.Request{Op: z0.OpUpdate, Kind: z0.KindPerson, Actor: "ann", Old: old}, n); err != nil {
		t.Errorf("an update that leaves trusted alone: %v", err)
	}
	n["pkce_required"] = true
	n["trusted"] = false
	old["kind_ceiling"] = "service"
	n["kind_ceiling"] = "agent"
	if err := hook(ctx, z0.Request{Op: z0.OpUpdate, Kind: z0.KindPerson, Actor: "ann", Old: old}, n); err != nil {
		t.Errorf("a ceiling lowered: %v", err)
	}
	// client_id and owner do not change: they are Immutable, which the engine holds after the Hook (client_api_z0_test.go)
}

// seedFamily makes a grant and a live family of a client for a user, as a code redemption would.
func seedFamily(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string, c cfx) (refresh, gid string) {
	t.Helper()
	again := askAgain
	bs := liveSession(t, m, uid) // the consent reads its browser session in its Do; ended after it, so the seed leaves no live login of its own
	if err := again(func() error {
		return m.writeGrant(appCtx(m), bs, client{id: c.id, ceiling: "person", scopes: []string{"notes:read", "notes:write", "offline_access"}}, []string{"notes:read", "notes:write", "offline_access"}, []string{apiRes})
	}); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, endBrowserSQL, bs.digest)
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE actor_id = $1 AND client_id = $2 AND revoked_at IS NULL`, uid, c.id).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	var row string // the client's row, which the family names
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1`, c.id).Scan(&row)
	fam := newUUID()
	g := grant{family: fam, actor: uid, scopes: []string{"notes:read", "notes:write", "offline_access"}, aud: []string{apiRes}, amr: []string{"pwd"}, kind: "person", via: c.id, client: c.id, grantID: gid, clientRow: row}
	var p pair
	if err := again(func() error {
		return m.serializable(context.Background(), false, func(tx pgx.Tx) (e error) { p, e = m.insertPair(context.Background(), tx, g, g.aud); return e })
	}); err != nil {
		t.Fatal(err)
	}
	return p.refresh, gid
}

func TestARefreshIsJudgedAgainByTheClientAndTheGrant_Spec_RFC6749_6_RFC9700_4_14(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	ctx := context.Background()
	refresh := func(c cfx, rt string, extra ...string) (int, map[string]any) {
		f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {c.id}}
		for i := 0; i+1 < len(extra); i += 2 {
			f.Set(extra[i], extra[i+1])
		}
		st, out, _ := newAgent(t, m).token(f)
		return st, out
	}
	for name, tc := range map[string]struct {
		change func(c cfx, gid string)
		check  func(st int, out map[string]any)
	}{
		"plain": {func(cfx, string) {}, func(st int, out map[string]any) {
			if st != 200 {
				t.Errorf("plain: %d %v", st, out)
			}
			p, _ := m.Verify(ctx, out["access_token"].(string))
			if p.Kind != z0.KindPerson || len(p.Scopes) != 3 {
				t.Errorf("plain: %+v", p)
			}
		}},
		"ceiling lowered": {func(c cfx, _ string) {
			exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, c.id)
		}, func(st int, out map[string]any) {
			p, err := m.Verify(ctx, out["access_token"].(string))
			if st != 200 || err != nil || p.Kind != z0.KindAgent {
				t.Errorf("ceiling lowered: %d %v %+v", st, out, p)
			}
		}},
		"client scope removed": {func(c cfx, _ string) {
			exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'notes:read' WHERE client_id = $1`, c.id)
		}, func(st int, out map[string]any) {
			p, err := m.Verify(ctx, out["access_token"].(string))
			if st != 200 || err != nil || strings.Join(p.Scopes, " ") != "notes:read" {
				t.Errorf("scope removed: %d %v %+v", st, out, p)
			}
		}},
		"grant scope removed": {func(_ cfx, gid string) {
			exec(t, pool, `UPDATE oauth_grants SET scopes = 'notes:write' WHERE id = $1::uuid`, gid)
		}, func(st int, out map[string]any) {
			p, err := m.Verify(ctx, out["access_token"].(string))
			if st != 200 || err != nil || strings.Join(p.Scopes, " ") != "notes:write" {
				t.Errorf("grant scope removed: %d %v %+v", st, out, p)
			}
		}},
		"no scope left": {func(c cfx, _ string) {
			exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'other' WHERE client_id = $1`, c.id)
		}, func(st int, out map[string]any) {
			if st != 400 || out["error"] != "invalid_grant" {
				t.Errorf("no scope left: %d %v", st, out)
			}
		}},
		"client deleted": {func(c cfx, _ string) {
			exec(t, pool, `UPDATE oauth_clients SET deleted_at = now() WHERE client_id = $1`, c.id)
		}, func(st int, out map[string]any) {
			if st != 401 || out["error"] != "invalid_client" { // the endpoint does not know the client any more
				t.Errorf("client deleted: %d %v", st, out)
			}
		}},
		"grant revoked": {func(c cfx, _ string) {
			if _, err := m.RevokeGrant(appCtx(m), uid, c.id); err != nil {
				t.Fatal(err)
			}
		}, func(st int, out map[string]any) {
			if st != 400 || out["error"] != "invalid_grant" {
				t.Errorf("grant revoked: %d %v", st, out)
			}
		}},
		"grant deleted": {func(_ cfx, gid string) {
			exec(t, pool, `UPDATE oauth_grants SET deleted_at = now() WHERE id = $1::uuid`, gid)
		}, func(st int, out map[string]any) {
			if st != 400 || out["error"] != "invalid_grant" {
				t.Errorf("grant deleted: %d %v", st, out)
			}
		}},
	} {
		c := newClient(t, pool, nil)
		rt, gid := seedFamily(t, m, pool, uid, c)
		tc.change(c, gid)
		if name == "client deleted" { // below the endpoint: the rotation itself refuses, and ends the family
			if _, refused, err := m.rotate(ctx, rt, "", c.id, nil, false); err != nil || refused != "invalid_grant" || countWhere(t, pool, "token", "client_id = $1 AND deleted_at IS NULL", c.id) != 0 {
				t.Errorf("client deleted, rotate: %q %v", refused, err)
			}
		}
		st, out := refresh(c, rt)
		tc.check(st, out)
		if st == 400 && out["error"] == "invalid_grant" && countWhere(t, pool, "token", "client_id = $1 AND deleted_at IS NULL AND kind IN ('access', 'refresh')", c.id) != 0 {
			t.Errorf("%s: the family of a refused refresh is still live", name)
		}
	}
	// narrowing: a scope may only narrow; a scope the token lacks is invalid_scope and spends nothing
	c := newClient(t, pool, nil)
	rt, _ := seedFamily(t, m, pool, uid, c)
	if st, out := refresh(c, rt, "scope", "notes:read admin"); st != 400 || out["error"] != "invalid_scope" {
		t.Errorf("widening: %d %v", st, out)
	}
	st, out := refresh(c, rt, "scope", "notes:read")
	if p, _ := m.Verify(ctx, s2(out["access_token"])); st != 200 || strings.Join(p.Scopes, " ") != "notes:read" {
		t.Errorf("narrowing: %d %v", st, out)
	}
	// a refresh by another client, and by none, is refused; a client family is not a login's
	rt2, _ := seedFamily(t, m, pool, uid, c)
	other := newClient(t, pool, nil)
	if st, out := refresh(other, rt2); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("another client: %d %v", st, out)
	}
	if st, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt2}}); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("no client: %d %v", st, out)
	}
}

func s2(v any) string { s, _ := v.(string); return s }

// outOfLoad says a write gave up for want of time, nothing written: z0.ErrContention (the retry budget is spent). The caller asks again. A
// class 53 error (53200, the SSI bookkeeping full) is no load to retry away: the test server's max_pred_locks_per_transaction
// is the answer, and TestASessionsRequestsHoldFewSIReadLocks keeps what a request holds.
func outOfLoad(err error) bool { return errors.Is(err, z0.ErrContention) }

// askAgain runs f, and again while it gives up out of load ([outOfLoad]: nothing written), as a client of a 503 would, at most 20 times with a short
// pause that grows. Any other error, and the last out-of-load one, is returned: a write that failed is never taken as done.
func askAgain(f func() error) error {
	err := f()
	for try := 1; try < 20 && outOfLoad(err); try++ {
		time.Sleep(time.Duration(try) * 20 * time.Millisecond)
		err = f()
	}
	return err
}

func TestARevokeRacingARefreshLeavesNothingLive(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	ctx := appCtx(m)
	rounds := 1000
	if testing.Short() {
		rounds = 50
	}
	for i := range rounds {
		c := newClient(t, pool, nil)
		rt, gid := seedFamily(t, m, pool, uid, c)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			// The contract of a write that PostgreSQL would not serialize inside its time budget is z0.ErrContention, "nothing was ended,
			// try again" (a 503 the client retries): under the load of the parallel gate one round can spend the budget. The revoke is
			// asked again, as the client would, and what is asserted is what a revoke that SUCCEEDED leaves. The revoke returns every
			// failure to its caller (revokeAs: "NOT ended", the error wrapped), so a try that gave up left nothing half done: the same
			// holds for PostgreSQL running out of SSI bookkeeping under the load (SQLSTATE 53200, class 53), which only a retry answers.
			if err := askAgain(func() error { _, e := m.RevokeGrant(ctx, uid, c.id); return e }); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			// a refresh that lost to the budget changed nothing: the revoke ends the family either way
			if _, _, err := m.rotate(ctx, rt, "", c.id, nil, false); err != nil && !outOfLoad(err) {
				t.Error(err)
			}
		}()
		wg.Wait()
		if n := countWhere(t, pool, "token", "grant_id = $1::uuid AND deleted_at IS NULL", gid); n != 0 {
			t.Fatalf("round %d: %d live rows after the revoke and the refresh", i, n)
		}
	}
}

// revokeOthers alone (what end_other_sessions runs) keeps the applications' families; a reset ends them. A password change through its route also ends
// the grants and so their tokens: TestAPasswordChangeEndsTheGrantsAndSoTheApplicationsTokens.
func TestRevokeOthersKeepsClientFamiliesAndAResetEndsThemAndTheirCodes(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	ctx := context.Background()
	c := newClient(t, pool, nil)
	seedFamily(t, m, pool, uid, c)
	login, _ := m.loginPair(appCtx(m), uid, storedHash(t, pool, uid), "pwd")
	mine, _ := m.loginPair(appCtx(m), uid, storedHash(t, pool, uid), "pwd")
	_ = login
	famOf := func(tok string) (f string) {
		_ = pool.QueryRow(ctx, `SELECT family FROM token WHERE digest = $1`, z0.DigestOf(tok)).Scan(&f)
		return f
	}
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := revokeOthers(ctx, tx, uid, famOf(mine.access), m.idle(ctx)); return e }); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "token", "client_id = $1 AND deleted_at IS NULL", c.id); n != 2 {
		t.Errorf("a password change left %d of the client's rows live", n)
	}
	if _, err := m.Verify(ctx, login.access); err == nil {
		t.Error("a password change kept another login")
	}
	a := newAgent(t, m)
	_, chal := pkce()
	if code, _ := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatal("no code")
	}
	resetOf(t, m, uid)
	if n := countWhere(t, pool, "token", "actor_id = $1::uuid AND deleted_at IS NULL", uid); n != 0 {
		t.Errorf("a reset left %d rows live", n)
	}
	// a reset is a credential change: the grants older than its stamp are dead at its commit (every reader refuses them) and deleted after it
	if n := countWhere(t, pool, "oauth_grants", "revoked_at IS NULL AND deleted_at IS NULL"); n != 0 {
		t.Errorf("a reset left %d grants live", n)
	}
}
