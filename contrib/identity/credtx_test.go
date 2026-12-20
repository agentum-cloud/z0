// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// W6-AF1 (z0-laws CredTx): a write that a credential or a session licenses reads that credential or session in its own transaction. The tests
// below are the Go-must list of the Lean phase (tools/briefs/VERDICT-lean-w6-af1.md), T1 and the change of a pending step in credtx_z0_test.go.

// liveSession makes a browser session of uid (browserOf: a login of the pages) and returns it as a page reads it.
func liveSession(t *testing.T, m *Identity, uid string) bsession {
	t.Helper()
	cookie, _, _ := browserOf(t, m, uid)
	bs, ok, err := m.browser(withCookie(cookie))
	if err != nil || !ok {
		t.Fatalf("the browser session of %s: %v %v", uid, ok, err)
	}
	return bs
}

// storedHash is the hash of the password of uid as a login's check reads it.
func storedHash(t *testing.T, pool *pgxpool.Pool, uid string) (h string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT hash FROM password WHERE user_id = $1 AND deleted_at IS NULL`, uid).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// resetTo does what a reset of the password of uid writes, in one Do (CredTx credReset): the stamp, every token ended, the open codes deleted, the
// keys, grants and links deleted, and the new password set. It returns the error of the Do, not t: a test runs it beside a login.
func resetTo(m *Identity, uid, password string) error {
	hash, err := m.hash.make(context.Background(), password)
	if err != nil {
		return err
	}
	return z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error {
		if e := m.endCredentialsOf(tx, uid, "proof", nil, false); e != nil {
			return e
		}
		return wrote(tx.SQL().Exec(tx.Context(), setPassword, uid, hash))
	})
}

// liveLogins counts the live rows of uid that a login of a first factor makes: tokens, browser sessions, pending steps and enrolments.
func liveLogins(t *testing.T, pool *pgxpool.Pool, uid string) int {
	return countWhere(t, pool, "token", "actor_id = $1::uuid AND client_id IS NULL AND deleted_at IS NULL", uid)
}

// T2 (probe RACE-1b, CredTx.checked_before_cut_issues_nothing): a password login whose check read the hash of before a reset issues nothing after
// the reset commits, and a login with the new password issues.
func TestAPasswordLoginCheckedBeforeAResetIssuesNothing(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	checked := storedHash(t, m.pool, uid)
	if err := resetTo(m, uid, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	if p, err := m.loginPair(appCtx(m), uid, checked, "pwd"); !errors.Is(err, errCannotAct) || p.access != "" {
		t.Fatalf("the issue of a login checked before the reset: %v %v, want errCannotAct", p.access != "", err)
	}
	if n := countWhere(t, m.pool, "token", "actor_id = $1::uuid", uid); n != 0 {
		t.Errorf("%d token rows made by the login of the old password", n)
	}
	p, err := m.loginPair(appCtx(m), uid, storedHash(t, m.pool, uid), "pwd")
	if err != nil {
		t.Fatalf("a login with the new password: %v", err)
	}
	if _, err := m.Verify(context.Background(), p.access); err != nil {
		t.Errorf("the token of the new password: %v", err)
	}
}

// holdSessions holds the table sessions in SHARE mode until the returned function is run: a login waits at the record of its session, after its
// check and after the first read of its issue.
func holdSessions(t *testing.T, pool *pgxpool.Pool) (release func()) {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release = func() { _ = tx.Rollback(context.Background()) }
	t.Cleanup(release)
	if _, err := tx.Exec(context.Background(), `LOCK TABLE sessions IN SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	return release
}

// T3 (the provider's page): a login of the page held between its check and its issue while a cut of the password commits answers the login page's
// 401 and makes no browser session; for a user with a second factor, a check of before the cut makes no pending row.
func TestAPageLoginAcrossACutMakesNoSession(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal), nil))
	a.do("GET", "/login?request="+url.QueryEscape(id), nil)
	form := url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {goodPassword}}
	release := holdSessions(t, pool)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- a.do("POST", "/login", form) }()
	waitForLocks(t, pool, 1)
	if err := resetTo(m, uid, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	release()
	var w *httptest.ResponseRecorder
	select {
	case w = <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("the login never ended")
	}
	if w.Code != http.StatusUnauthorized || a.cookies[cookieSession] != "" {
		t.Errorf("a page login across the cut: %d %v, want the login page's 401 and no session", w.Code, w.Header())
	}
	if n := countWhere(t, pool, "token", "actor_id = $1::uuid AND kind = 'browser'", uid); n != 0 {
		t.Errorf("%d browser sessions made by the password of before", n)
	}
	// a user with a second factor: the check of before, the cut, then the issue
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	factorOf(t, m, pool, bob, true)
	checked := storedHash(t, pool, bob)
	if err := resetTo(m, bob, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/login", nil).WithContext(appCtx(m))
	if err := m.startBrowser(httptest.NewRecorder(), req, bob, checked, amrPassword); !errors.Is(err, errCannotAct) {
		t.Errorf("a page login of a user with a factor, checked before the cut: %v, want errCannotAct", err)
	}
	if n := countWhere(t, pool, "token", "actor_id = $1::uuid AND kind IN ('mfa', 'browser')", bob); n != 0 {
		t.Errorf("%d pending rows or sessions made by the password of before", n)
	}
}

// T7 (CredTx.cut_leaves_no_old_password_session, a true pair with no hold; run it with -count=20): a login checked before and a reset run at once.
// Either the issue is refused, or it committed first and the reset ended it: no live login of the user is left from the password of before. Which
// order happens is the scheduler's (the issue usually commits first), so this test alone may never meet the guard; its deterministic halves are
// T1, T2, T3 and T9 (the cut commits first: the issue reads its password and is refused) and T10's reset (the issue commits first: the cut ends it).
func TestALoginRacingAResetLeavesNoSessionOfTheOldPassword(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	checked := storedHash(t, m.pool, uid)
	appCtx(m)
	var login, cut error
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { <-start; _, login = m.loginPair(appCtx(m), uid, checked, "pwd") })
	wg.Go(func() { <-start; cut = askAgain(func() error { return resetTo(m, uid, "a brand new password") }) })
	close(start)
	wg.Wait()
	if cut != nil {
		t.Fatalf("the reset: %v", cut)
	}
	if login != nil && !errors.Is(login, errCannotAct) && !outOfLoad(login) {
		t.Errorf("the login: %v", login)
	}
	if n := liveLogins(t, m.pool, uid); n != 0 {
		t.Errorf("%d live rows of a login by the password of before the reset (the login answered %v)", n, login)
	}
}

// Go-must 2 (CredTx nextH): every set of a password writes a hash never written before, so a hash the guard reads names one set alone.
func TestTwoSetsOfOnePasswordStoreTwoHashes(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	var seen []string
	for range 2 {
		if err := resetTo(m, uid, "the same new password"); err != nil {
			t.Fatal(err)
		}
		seen = append(seen, storedHash(t, m.pool, uid))
	}
	if seen[0] == seen[1] {
		t.Error("two sets of one password stored one hash")
	}
}

// Go-must 3 (probe P2, CredTx.rehash_keeps_concurrent_login): a rehash keeps the SHA-256 of the hash it replaced, never that hash; a login that checked
// the replaced hash still issues, two logins at once with a rehash due both answer 200, and a cut after the rehash leaves neither hash a login.
func TestARehashKeepsALoginOfTheHashItReplaced(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	old := oldHash(t, m.hash, goodPassword, 8192, 1)
	stale := func() {
		exec(t, m.pool, `UPDATE password SET hash = $1, rehashed_from = NULL WHERE user_id = $2`, old, uid)
	}
	stale()
	if c, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Fatalf("the login that rehashes: %d %s", c, body)
	}
	fresh := storedHash(t, m.pool, uid)
	var digest, weak int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE rehashed_from = encode(sha256(convert_to($2, 'UTF8')), 'hex')),
		count(*) FILTER (WHERE hash = $2 OR rehashed_from = $2) FROM password WHERE user_id = $1`, uid, old).Scan(&digest, &weak); err != nil {
		t.Fatal(err)
	}
	if fresh == old || digest != 1 || weak != 0 {
		t.Fatalf("the rehash: replaced %v, the digest of the old hash kept %d, the old hash kept %d", fresh != old, digest, weak)
	}
	if _, err := m.loginPair(appCtx(m), uid, old, "pwd"); err != nil { // a login that checked the hash before the rehash
		t.Errorf("a login of the replaced hash: %v", err)
	}
	stale()
	served(m)
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i], _, _ = post(m, "/auth/login", "192.0.2.2:1", cr("ann@example.com", goodPassword)) })
	}
	wg.Wait()
	if codes[0] != 200 || codes[1] != 200 {
		t.Errorf("two logins at once with a rehash due: %v, want both 200", codes)
	}
	rehashed := storedHash(t, m.pool, uid)
	if err := resetTo(m, uid, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{old, rehashed} {
		if _, err := m.loginPair(appCtx(m), uid, h, "pwd"); !errors.Is(err, errCannotAct) {
			t.Errorf("a login checked before the reset: %v, want errCannotAct", err)
		}
	}
	if n := countWhere(t, m.pool, "password", "user_id = $1 AND rehashed_from IS NOT NULL", uid); n != 0 {
		t.Error("a set of the password kept the digest of a replaced hash")
	}
}

// T4 (probe RACE-2, CredTx.logout_then_consent_writes_nothing): a consent whose browser session ended after the request read it writes no grant
// and is errNotAllowed. With the session live, the record's amr and auth_time are the live row's, whatever the request read.
func TestAConsentReadsItsSessionInItsTransaction(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	cl, aud := client{id: c.id, ceiling: "person", scopes: []string{"notes:read"}}, []string{apiRes}
	bs := liveSession(t, m, uid)
	exec(t, pool, endBrowserSQL, bs.digest) // the logout, between consentSubmit's read and the Do
	if n := countWhere(t, pool, "token t", "t.digest = $1 AND identity.session_live(t, NULL)", bs.digest); n != 0 {
		t.Fatal("the control: the session is live after its logout")
	}
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:read"}, aud); !errors.Is(err, errNotAllowed) {
		t.Errorf("a consent after its session's logout: %v, want errNotAllowed", err)
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Errorf("a consent after the logout wrote %q", got)
	}
	bs = liveSession(t, m, uid)
	seen := bs
	seen.amr, seen.authTime = []string{"otp"}, time.Unix(0, 0) // what the request read: never what the record holds
	if err := m.writeGrant(appCtx(m), seen, cl, []string{"notes:read"}, aud); err != nil {
		t.Fatal(err)
	}
	var amr, rowAMR string
	var at, rowAt time.Time
	if err := pool.QueryRow(context.Background(), `SELECT g.consent_amr, g.consent_auth_time, b.amr, b.auth_time FROM oauth_grants g, token b
		WHERE g.actor_id = $1 AND g.deleted_at IS NULL AND b.digest = $2`, uid, bs.digest).Scan(&amr, &at, &rowAMR, &rowAt); err != nil {
		t.Fatal(err)
	}
	if amr != rowAMR || !at.Equal(rowAt) {
		t.Errorf("the record holds %q at %v, the live session %q at %v", amr, at, rowAMR, rowAt)
	}
}

// T5 (probe RACE-3, CredTx.client_change_then_consent): the scopes a consent records are the client's of its own transaction: a client narrowed since
// the request read it records only what it may still have. A ceiling lowered since the request read it is refused: the principal the rows judge
// has the kind of before, and a record never holds another kind than its principal's.
func TestAConsentRecordsTheClientOfItsTransaction(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.scopes = "notes:read offline_access" }) // narrowed since the request read it
	seen := client{id: c.id, ceiling: "person", scopes: []string{"notes:read", "notes:write"}}
	bs := liveSession(t, m, uid)
	if err := m.writeGrant(appCtx(m), bs, seen, []string{"notes:read", "notes:write"}, []string{apiRes}); err != nil {
		t.Fatal(err)
	}
	if got := grants(t, pool, uid); !slices.Equal(got, []string{c.id + " " + apiRes + " notes:read"}) {
		t.Errorf("the record of a consent to a narrowed client: %q, want notes:read alone", got)
	}
	lowered := newClient(t, pool, func(o *cOpts) { o.ceiling = "agent" })
	if err := m.writeGrant(appCtx(m), bs, client{id: lowered.id, ceiling: "person", scopes: []string{"notes:read"}}, []string{"notes:read"}, []string{apiRes}); !errors.Is(err, errNotAllowed) {
		t.Errorf("a consent whose client's ceiling was lowered since the request: %v, want errNotAllowed", err)
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1", lowered.id); n != 0 {
		t.Error("a consent recorded a kind that is not its principal's")
	}
}

// T6 (CredTx.consent_needs_live, the step-up): a step-up whose browser session ended after the request read it makes no pending row and sends the
// person to the login page; with the session live it makes the pending row of the live session's user.
func TestAStepUpReadsItsSessionInItsTransaction(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	factorOf(t, m, pool, uid, true)
	c := newClient(t, pool, nil)
	cl, ok, err := m.client(context.Background(), pool, c.id)
	if err != nil || !ok {
		t.Fatalf("the client: %v %v", ok, err)
	}
	a := areq{client: c.id, redirect: cb, scopes: []string{"notes:read"}, audience: []string{apiRes}, mfa: true}
	step := func(bs bsession) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		m.stepUp(w, httptest.NewRequest("GET", "/consent", nil).WithContext(appCtx(m)), "the-request", a, cl, bs, "unmet_authentication_requirements", false)
		return w
	}
	pending := func() int { return countWhere(t, pool, "token", "actor_id = $1::uuid AND kind = 'mfa'", uid) }
	bs := liveSession(t, m, uid)
	exec(t, pool, endBrowserSQL, bs.digest) // the logout, between the request's read and the step-up
	if w := step(bs); w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), loginPath) || pending() != 0 {
		t.Errorf("a step-up after its session's logout: %d %v, %d pending rows", w.Code, w.Header(), pending())
	}
	if w := step(liveSession(t, m, uid)); w.Code != http.StatusOK || pending() != 1 {
		t.Errorf("a step-up of a live session: %d, %d pending rows", w.Code, pending())
	}
}

// T8 (CredTx.code_before_cut_issues_nothing): the login of a code of a mail is issued in the Do that spends the code. Two resets by two codes of one
// user at once: the one that commits first ends the other's code, so the other answers as a used code and issues nothing; one family is left, the
// winner's. The other order: a login by a code commits, and a later reset ends it. The spend and the session are one transaction (one xmin), so no
// reset commits between them.
func TestAnEmailCodeLoginIssuesInTheDoThatSpendsTheCode(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	ch1, c1 := askOTP(t, m, b, "192.0.2.1:1", "ann@example.com", "reset")
	ch2, c2 := askOTP(t, m, b, "192.0.2.2:1", "ann@example.com", "reset")
	release := holdPasswordRow(t, m.pool, uid)
	var wg sync.WaitGroup
	codes, bodies := make([]int, 2), make([]string, 2)
	for i, a := range [][3]string{{ch1, c1, "first new password"}, {ch2, c2, "second new password"}} {
		wg.Go(func() {
			codes[i], bodies[i] = prove(m, fmt.Sprintf("10.9.1.%d:1", i+1), a[0], "ann@example.com", "reset", a[1], a[2])
		})
	}
	waitForLocks(t, m.pool, 2)
	release()
	wg.Wait()
	win := slices.Index(codes, 200)
	if win < 0 || codes[1-win] != 401 || !strings.Contains(bodies[1-win], invalidCodeBody) { // the loser runs again and finds its code deleted
		t.Fatalf("two resets at once: %v %q, want 200 and the 401 of a used code", codes, bodies)
	}
	var families int
	if err := m.pool.QueryRow(ctx, `SELECT count(DISTINCT family) FROM token WHERE actor_id = $1 AND client_id IS NULL AND deleted_at IS NULL`, uid).Scan(&families); err != nil || families != 1 {
		t.Errorf("live families after two resets: %d %v, want the winner's alone", families, err)
	}
	if strings.Contains(bodies[1-win], "access_token") {
		t.Errorf("the reset that lost answered a token: %s", bodies[1-win])
	}
	// the other order: the login of a code commits first, a later reset ends it
	first := tokenOfBody(t, bodies[win])
	ch3, c3 := askOTP(t, m, b, "192.0.2.3:1", "ann@example.com", "reset")
	c, body := prove(m, "192.0.2.4:1", ch3, "ann@example.com", "reset", c3, "third new password")
	if c != 200 {
		t.Fatalf("the later reset: %d %s", c, body)
	}
	if _, err := m.Verify(ctx, first); err == nil {
		t.Error("a login by a code outlived a later reset")
	}
	var spent, issued int64
	if err := m.pool.QueryRow(ctx, `SELECT (SELECT xmin::text::bigint FROM otp WHERE id_digest = $1), (SELECT xmin::text::bigint FROM token WHERE digest = $2)`,
		idDigest(ch3), digestOf(tokenOfBody(t, body))).Scan(&spent, &issued); err != nil || spent != issued {
		t.Errorf("the spend of the code (xmin %d) and its session (xmin %d) are not one transaction: %v", spent, issued, err)
	}
}

// tokenOfBody is the access token of the answer of a login.
func tokenOfBody(t *testing.T, body string) string {
	t.Helper()
	const key = `"access_token":"`
	i := strings.Index(body, key)
	if i < 0 {
		t.Fatalf("no access token in %s", body)
	}
	rest := body[i+len(key):]
	return rest[:strings.IndexByte(rest, '"')]
}

// T9 (the proof of an address, the pre-hijack case) and T10 (the cut's own login): a password login whose check read the hash of the one who signed up
// with another's address issues nothing after the owner proves the address (the row is gone), and the proof's own login, issued after the cut in its
// Do, lives after the commit. The same for a reset: its own login lives, every login of before is ended.
func TestTheLoginOfAProofOrAResetLivesAndTheOldPasswordIssuesNothing(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	ctx := context.Background()
	uid := signed(t, m, "victim@example.com", "the strangers password", false)
	checked := storedHash(t, m.pool, uid)
	ch, code := askOTP(t, m, b, "192.0.2.1:1", "victim@example.com", "verify")
	c, body := prove(m, "192.0.2.2:1", ch, "victim@example.com", "verify", code)
	if c != 200 {
		t.Fatalf("the proof of the address: %d %s", c, body)
	}
	if _, err := m.Verify(ctx, tokenOfBody(t, body)); err != nil {
		t.Errorf("the proof's own login after its commit: %v", err)
	}
	if _, err := m.loginPair(appCtx(m), uid, checked, "pwd"); !errors.Is(err, errCannotAct) {
		t.Errorf("a login checked before the proof: %v, want errCannotAct", err)
	}
	if n := countWhere(t, m.pool, "token", "actor_id = $1::uuid AND deleted_at IS NULL AND amr LIKE '%pwd%'", uid); n != 0 {
		t.Errorf("%d live rows of the stranger's password", n)
	}
	// a reset: the login of before ends, the reset's own lives
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	before, err := m.loginPair(appCtx(m), ann, storedHash(t, m.pool, ann), "pwd")
	if err != nil {
		t.Fatal(err)
	}
	ch, code = askOTP(t, m, b, "192.0.2.3:1", "ann@example.com", "reset")
	if c, body = prove(m, "192.0.2.4:1", ch, "ann@example.com", "reset", code, "a brand new password"); c != 200 {
		t.Fatalf("the reset: %d %s", c, body)
	}
	if _, err := m.Verify(ctx, tokenOfBody(t, body)); err != nil {
		t.Errorf("the reset's own login after its commit: %v", err)
	}
	if _, err := m.Verify(ctx, before.access); err == nil {
		t.Error("a login of before the reset still authenticates")
	}
}

// Review L1: a password login that names no hash is refused before any read or write, so the guard never fails open by its shape (amr holds "pwd",
// alone or beside another method); a login of another first factor names none and issues.
func TestAPasswordIssueWithNoHashIssuesNothing(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	for _, amr := range [][]string{{amrPassword}, {amrEmail, amrPassword}} {
		err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(dtx z0.Tx) error {
			_, _, e := m.issueLogin(dtx, uid, "", amr, time.Minute, m.pairWriter(newUUID(), new(pair)))
			return e
		})
		if !errors.Is(err, errCannotAct) {
			t.Errorf("an issue of %v with no hash: %v, want errCannotAct", amr, err)
		}
	}
	if p, err := m.loginPair(appCtx(m), uid, "", amrPassword); !errors.Is(err, errCannotAct) || p.access != "" {
		t.Errorf("a password login with no hash: %v %v, want errCannotAct", p.access != "", err)
	}
	if n := countWhere(t, m.pool, "token", "actor_id = $1::uuid", uid); n != 0 {
		t.Errorf("%d token rows made by a password login with no hash", n)
	}
	if _, err := m.loginPair(appCtx(m), uid, "", amrEmail); err != nil {
		t.Errorf("a login of a code of a mail, no hash: %v", err)
	}
}

// Review L3: an error of the issue of a code's login (here a coded error of core, as a create of the session record that names a user the module
// cannot get answers) is the login's: 503 as [Identity.session] answers it, never the 403 of a sign-up's link. The whole Do rolled back, so the code
// is still good, and the reset it carries was not written.
func TestAFailedIssueOfACodesLoginIsAnsweredAsTheLogin(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	ch, code := askOTP(t, m, b, "192.0.2.1:1", "ann@example.com", "reset")
	hash := storedHash(t, m.pool, uid)
	coded := z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error {
		_, e := tx.Create("session", map[string]any{"id": newUUID(), "user_id": newUUID(), "kind": sessionLogin})
		return e
	})
	if z0.Code(coded) == "" {
		t.Fatalf("the control: a create of a session for no user: %v, want a coded error", coded)
	}
	next := m.askIn
	m.askIn = func(ctx context.Context, tx pgx.Tx, req z0.Request, who z0.Principal) error {
		if req.Resource == "session" {
			return coded
		}
		return next(ctx, tx, req, who)
	}
	c, body := prove(m, "192.0.2.2:1", ch, "ann@example.com", "reset", code, "a brand new password")
	if c != http.StatusServiceUnavailable || strings.Contains(body, "sign-up") {
		t.Errorf("a code whose login failed to issue: %d %s, want the 503 of the login", c, body)
	}
	if storedHash(t, m.pool, uid) != hash || liveLogins(t, m.pool, uid) != 0 {
		t.Error("a code whose login failed to issue kept the reset or a login")
	}
	m.askIn = next
	if c, body = prove(m, "192.0.2.3:1", ch, "ann@example.com", "reset", code, "a brand new password"); c != http.StatusOK {
		t.Errorf("the code after its failed issue rolled back: %d %s, want 200", c, body)
	}
}
