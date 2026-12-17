// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// The Go-musts of z0-laws IdentityPredicates (story 18.8 P2): each test below is one of them, against PostgreSQL.

// browserOf makes a browser session of the user as a login of the pages does, and returns its cookie, digest and family.
func browserOf(t *testing.T, m *Module, uid string, old ...string) (cookie, digest, family string) {
	t.Helper()
	req := httptest.NewRequest("GET", "/", nil)
	for _, c := range old {
		req.AddCookie(&http.Cookie{Name: cookieSession, Value: c})
	}
	write, set := m.newBrowser(req)
	if err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(dtx z0.Tx) error { return write(dtx, uid, []string{amrPassword}) }); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	set(w)
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieSession {
			cookie = c.Value
		}
	}
	digest = digestOf(cookie)
	if err := m.pool.QueryRow(context.Background(), `SELECT family FROM token WHERE digest = $1`, digest).Scan(&family); err != nil {
		t.Fatal(err)
	}
	return cookie, digest, family
}

// withCookie is a request of the browser that holds the session cookie.
func withCookie(cookie string) *http.Request {
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: cookieSession, Value: cookie})
	return req
}

// onPage says the session family is on the account page of uid (sessionViews, the page's one filter, with the idle limit read now).
func onPage(t *testing.T, m *Module, uid, family string) bool {
	t.Helper()
	var views []sessionView
	if err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) (e error) {
		views, e = sessionViews(tx.Context(), tx.SQL(), uid, "", m.idle(tx.Context()))
		return e
	}); err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(views, func(v sessionView) bool { return strings.EqualFold(v.ID, family) })
}

// recordEnded says the session record of the family is off the resource's own list (deleted_at set).
func recordEnded(t *testing.T, pool *pgxpool.Pool, family string) bool {
	t.Helper()
	return countWhere(t, pool, "sessions", "id = $1::uuid AND deleted_at IS NOT NULL", family) == 1
}

// browserLiveNow is the consent's re-read of a browser session (browserLive) in a transaction of its own, with the idle limit read now.
func browserLiveNow(t *testing.T, m *Module, digest string) bool {
	t.Helper()
	var live bool
	if err := m.serializable(context.Background(), true, func(tx pgx.Tx) (e error) {
		_, live, e = browserLive(context.Background(), tx, digest, m.idle(context.Background()))
		return e
	}); err != nil {
		t.Fatal(err)
	}
	return live
}

// fresh is the read of freshBrowser (the account page's end, the enrolment's step-up, the consent's max_age) at the age w.
func fresh(t *testing.T, m *Module, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, digest string, w time.Duration) bool {
	t.Helper()
	var ok bool
	if err := q.QueryRow(context.Background(), freshBrowser, digest, m.idle(context.Background()), w.Seconds()).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// sqlState is the SQLSTATE of err, "" for none.
func sqlState(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return ""
}

// atMark sets the instant of every row of the user in table to the user's mark (users.column), so a row sits exactly at the cut.
func atMark(t *testing.T, pool *pgxpool.Pool, table, actor, column, uid string, plus time.Duration) {
	t.Helper()
	exec(t, pool, `UPDATE `+table+` SET created_at = (SELECT `+column+` FROM users WHERE id = $1) + $2::float8 * interval '1 second' WHERE `+actor+` = $1`, uid, plus.Seconds())
}

// Go-must 1: one function cut(kind, user), '-infinity' with no mark, read as created_at > cut by every verifier and <= cut by every prune: a row
// stamped exactly at the mark is refused and picked, one a microsecond above is live.
// Law: IdentityPredicates.cut_spellings
// Law: IdentityPredicates.no_coalesce_kills
func TestTheCutIsOneFunction(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test disables a trigger
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	uid, tk := loginAs(t, m, "ann@example.com")
	key := keyFor(t, pool, uid, "1 hour")
	var none, unknown bool
	if err := pool.QueryRow(ctx, `SELECT identity.cut('S', $1) = '-infinity' AND identity.cut('K', $1) = '-infinity' AND identity.cut('F', $1) = '-infinity', identity.cut('X', $1) = 'infinity'`, uid).Scan(&none, &unknown); err != nil || !none || !unknown {
		t.Fatalf("a user with no mark: %v %v %v", none, unknown, err)
	}
	verifies := func(tok string) bool { _, err := m.Verify(ctx, tok); return err == nil }
	if !verifies(str(tk, "access_token")) || !verifies(key) || !onPage(t, m, uid, famOf(t, pool, str(tk, "access_token"))) {
		t.Fatal("with no mark the login, the key and the session are not live")
	}
	exec(t, pool, `ALTER TABLE users DISABLE TRIGGER users_cut_tokens`) // the rows stay unrevoked: the cut alone refuses them
	exec(t, pool, `UPDATE users SET sessions_valid_after = now(), credentials_changed_at = now() WHERE id = $1`, uid)
	atMark(t, pool, "token", "actor_id", "sessions_valid_after", uid, 0)
	atMark(t, pool, "api_keys", "actor_id", "credentials_changed_at", uid, 0)
	if verifies(str(tk, "access_token")) || verifies(key) {
		t.Error("a row stamped exactly at the mark verifies")
	}
	if _, refused, err := m.rotate(ctx, str(tk, "refresh_token"), "", "", nil, false); err != nil || refused == "" {
		t.Errorf("a refresh token stamped at the mark rotates: %q %v", refused, err)
	}
	if n := countWhere(t, pool, "api_keys", "actor_id = $1 AND deleted_at IS NULL AND "+keysToPrune, uid); n != 1 {
		t.Errorf("the prune of the keys picks %d keys at the cut", n)
	}
	atMark(t, pool, "token", "actor_id", "sessions_valid_after", uid, time.Microsecond)
	atMark(t, pool, "api_keys", "actor_id", "credentials_changed_at", uid, time.Microsecond)
	if !verifies(str(tk, "access_token")) || !verifies(key) {
		t.Error("a row a microsecond above the mark does not verify")
	}
	atMark(t, pool, "token", "actor_id", "sessions_valid_after", uid, 0)
	if _, err := m.prune(ctx); err != nil {
		t.Fatal(err)
	}
	if fam := famOf(t, pool, str(tk, "access_token")); !recordEnded(t, pool, fam) {
		t.Error("the prune left the record of a family stamped at the mark")
	}
}

// keyFor makes an active key of the user as core's create leaves it (its digest, no minter left to check) and returns it; expires is an interval
// from now.
func keyFor(t *testing.T, pool *pgxpool.Pool, uid, expires string) string {
	t.Helper()
	key, _ := newToken(prefixKey)
	exec(t, pool, `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor_id, scopes, audience, kind, status, digest, minted_by_token, expires_at)
		VALUES (gen_random_uuid(), 1, now(), now(), 'k', $1, 'notes:read', 'x', 'agent', 'active', $2, '', now() + $3::interval)`, uid, z0.DigestOf(key), expires)
	return key
}

// linkFor makes a live link of the user to another provider's sign-in.
func linkFor(t *testing.T, pool *pgxpool.Pool, uid string) {
	t.Helper()
	exec(t, pool, `INSERT INTO login_identities (id, version, created_at, updated_at, issuer, subject, user_id) VALUES (gen_random_uuid(), 1, now(), now(), 'https://idp.example.com', $1, $2)`, uid, uid)
}

// famOf is the family of a token.
func famOf(t *testing.T, pool *pgxpool.Pool, tok string) (f string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT family FROM token WHERE digest = $1`, digestOf(tok)).Scan(&f); err != nil {
		t.Fatal(err)
	}
	return f
}

// Go-must 2: can_act beside the cut K in a key's read: a disabled user's key is refused, and works after an enable (a disable is no mark of a key).
// Law: IdentityPredicates.key_needs_canAct
func TestAKeyIsRefusedWhileItsUserIsDisabled(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	key := keyFor(t, pool, uid, "1 hour")
	if _, err := m.Verify(ctx, key); err != nil {
		t.Fatalf("the key of a user who can act: %v", err)
	}
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid)
	if _, err := m.Verify(ctx, key); !errors.Is(err, z0.ErrInvalidToken) {
		t.Errorf("a disabled user's key: %v", err)
	}
	exec(t, pool, `UPDATE users SET disabled_at = NULL WHERE id = $1`, uid)
	if _, err := m.Verify(ctx, key); err != nil {
		t.Errorf("the key after the enable: %v", err)
	}
}

// Go-must 3: a browser session unused past the idle limit is refused by browser(), by the consent's re-read and by freshBrowser, and is not on the account
// page (its record is still on the resource's list until the prune); one used within the limit is live everywhere.
// Law: IdentityPredicates.browser_sites_agree
// Law: IdentityPredicates.browserLive_drops_idle
func TestTheIdleLimitIsReadAtEverySite(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	cookie, d, fam := browserOf(t, m, uid)
	sites := func() (browser, reread, fresh_, page bool) {
		_, browser, err := m.browser(withCookie(cookie))
		if err != nil {
			t.Fatal(err)
		}
		return browser, browserLiveNow(t, m, d), fresh(t, m, pool, d, reauthWindow), onPage(t, m, uid, fam)
	}
	exec(t, pool, `UPDATE token SET used_at = now() - interval '1 hour' WHERE digest = $1`, d) // within the default limit of 2 hours
	if b, r, f, p := sites(); !b || !r || !f || !p {
		t.Errorf("a session used an hour ago: browser %v, re-read %v, fresh %v, listed %v", b, r, f, p)
	}
	exec(t, pool, `UPDATE token SET used_at = now() - interval '3 hours' WHERE digest = $1`, d)
	if b, r, f, p := sites(); b || r || f || p {
		t.Errorf("a session unused for 3 hours: browser %v, re-read %v, fresh %v, listed %v", b, r, f, p)
	}
	if recordEnded(t, pool, fam) {
		t.Error("a timed-out session's record left the resource's list before the prune")
	}
}

// Go-must 3: the limit each check is given is the setting as it reads it then, both ways, with no write in between: a limit lowered below a session's
// idle time ends it and its listing at the next read, a limit raised brings it back until the hourly prune removes it, and after the prune nothing does.
// Law: IdentityPredicates.idle_witness
// Law: IdentityPredicates.idle_raise_revives
// Law: IdentityPredicates.stored_idle_breaks
func TestTheIdleLimitDecidesAtTheCheck(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	_, d, fam := browserOf(t, m, uid)
	exec(t, pool, `UPDATE token SET used_at = now() - interval '1 hour' WHERE digest = $1`, d)
	live := func(idle time.Duration) (live, listed bool) {
		if err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
			_, ok, e := browserLive(ctx, tx.SQL(), d, idle.Seconds())
			views, e2 := sessionViews(ctx, tx.SQL(), uid, "", idle.Seconds())
			live, listed = ok, slices.ContainsFunc(views, func(v sessionView) bool { return strings.EqualFold(v.ID, fam) })
			return errors.Join(e, e2)
		}); err != nil {
			t.Fatal(err)
		}
		return live, listed
	}
	if l, p := live(2 * time.Hour); !l || !p {
		t.Fatal("a session used an hour ago is not live under a limit of 2 hours")
	}
	if l, p := live(30 * time.Minute); l || p {
		t.Errorf("the limit lowered below the idle time: live %v, listed %v", l, p)
	}
	if l, p := live(2 * time.Hour); !l || !p {
		t.Errorf("the limit raised again: live %v, listed %v; the prune has not removed the session", l, p)
	}
	if _, err := m.pruneLive(ctx, "sessions", "session", sessionsToPrune, (30 * time.Minute).Seconds()); err != nil {
		t.Fatal(err)
	}
	if l, p := live(2 * time.Hour); l || p || !recordEnded(t, pool, fam) {
		t.Errorf("after the prune under the lowered limit, the raised one: live %v, listed %v", l, p)
	}
}

// Go-must 3: the use's write holds only while the session is live under the limit read in that write's transaction: a use racing its own timeout (the
// limit lowered between the read and the write) writes nothing; a use within writes the row's and the record's last use together.
// Law: IdentityPredicates.touch_unchecked_revives
func TestAUseRacingItsTimeoutWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	_, d, fam := browserOf(t, m, uid)
	exec(t, pool, `UPDATE token SET used_at = now() - interval '90 seconds' WHERE digest = $1`, d)
	touch := func(idle time.Duration) int64 {
		var n int64
		if err := m.serializable(context.Background(), false, func(tx pgx.Tx) error {
			tag, e := tx.Exec(context.Background(), touchSQL, d, idle.Seconds())
			n = tag.RowsAffected()
			return e
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := touch(time.Minute); n != 0 || countWhere(t, pool, "token", "digest = $1 AND used_at < now() - interval '1 minute'", d) != 1 {
		t.Errorf("a use of a session past the limit wrote %d rows", n)
	}
	if n := touch(time.Hour); n != 1 {
		t.Fatalf("a use within the limit wrote %d rows", n)
	}
	if n := countWhere(t, pool, "sessions s", "s.id = $1::uuid AND s.last_used_at = (SELECT used_at FROM token WHERE digest = $2)", fam, d); n != 1 {
		t.Error("the record's last use is not its row's")
	}
}

// Go-must 4: one function login_fresh = session_live and now() <= auth_time + w: fresh at elapsed = w exactly at every site (tokenOf, freshBrowser of the
// account page, the enrolment's step-up and the consent's max_age), not a microsecond after; a browser session that expired or of a deleted user is not fresh.
// Law: IdentityPredicates.reauth_boundary
// Law: IdentityPredicates.freshBrowser_reads_less
func TestTheLoginIsFreshAtExactlyItsWindow(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid, tk := loginAs(t, m, "ann@example.com")
	p, err := m.Verify(ctx, str(tk, "access_token"))
	if err != nil {
		t.Fatal(err)
	}
	tokenID := p.Claims["token_id"].(string)
	_, d, _ := browserOf(t, m, uid)
	for _, past := range []time.Duration{0, time.Millisecond} {
		var access, browser bool
		if err := m.serializable(ctx, false, func(tx pgx.Tx) error { // one transaction: now() is the instant the ages are set from
			if _, e := tx.Exec(ctx, `UPDATE token SET auth_time = now() - $2::float8 * interval '1 second' WHERE actor_id = $1`, uid, (reauthWindow + past).Seconds()); e != nil {
				return e
			}
			row, found, e := tokenOf(ctx, tx, tokenID, uid)
			if !found {
				t.Fatalf("the access token is gone: %v", e)
			}
			access, browser = row.fresh, fresh(t, m, tx, d, reauthWindow)
			return e
		}); err != nil {
			t.Fatal(err)
		}
		if want := past == 0; access != want || browser != want {
			t.Errorf("a login %v past the window: the access token fresh %v, the browser session fresh %v, want %v", past, access, browser, want)
		}
	}
	exec(t, pool, `UPDATE token SET auth_time = now() WHERE actor_id = $1`, uid)
	if !fresh(t, m, pool, d, reauthWindow) {
		t.Fatal("a login of now is not fresh")
	}
	exec(t, pool, `UPDATE token SET expires_at = now() - interval '1 second' WHERE digest = $1`, d)
	if fresh(t, m, pool, d, reauthWindow) {
		t.Error("an expired browser session is fresh")
	}
	exec(t, pool, `UPDATE token SET expires_at = now() + interval '1 hour', deleted_at = NULL WHERE digest = $1`, d)
	exec(t, pool, `UPDATE users SET deleted_at = now() WHERE id = $1`, uid)
	if fresh(t, m, pool, d, reauthWindow) {
		t.Error("a deleted user's browser session is fresh")
	}
}

// Go-must 5: every issuing INSERT refuses a created_at at or below the user's cut S, read in its transaction; a login racing a mark aborts once (40001),
// and its run again, which keeps the Do's instant, is refused: no row and no record.
// Law: IdentityPredicates.login_at_cut_breaks
func TestAnIssueAtOrBelowTheCutWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET sessions_valid_after = now() WHERE id = $1`, uid)
	var mark time.Time
	if err := pool.QueryRow(ctx, `SELECT sessions_valid_after FROM users WHERE id = $1`, uid).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	errUndo := errors.New("undone")
	var session string // the live record the rows name (Go-must 6): the cut alone refuses them
	if err := pool.QueryRow(ctx, `INSERT INTO sessions (id, version, created_at, updated_at, user_id, kind) VALUES (gen_random_uuid(), 1, now(), now(), $1, 'login') RETURNING id::text`, uid).Scan(&session); err != nil {
		t.Fatal(err)
	}
	for _, at := range []struct {
		at   time.Time
		want int64
	}{{mark.Add(-time.Second), 0}, {mark, 0}, {mark.Add(time.Microsecond), 1}} {
		err := m.serializable(ctx, false, func(tx pgx.Tx) error {
			_, d := newToken(prefixAccess)
			a, e := tx.Exec(ctx, insAccess, d, session, uid, session, "", "", nil, "pwd", 60.0, "person", "", at.at)
			if e != nil {
				return e
			}
			_, d = newToken(prefixRefresh)
			r, e := tx.Exec(ctx, insRefresh, d, session, uid, session, "", "", nil, "pwd", 60.0, 600.0, "person", "", at.at)
			if e != nil {
				return e
			}
			if a.RowsAffected() != at.want || r.RowsAffected() != at.want {
				t.Errorf("an issue %v from the mark wrote %d and %d rows, want %d", at.at.Sub(mark), a.RowsAffected(), r.RowsAffected(), at.want)
			}
			return errUndo
		})
		if !errors.Is(err, errUndo) {
			t.Fatal(err)
		}
	}

	// the race: the login's snapshot is taken, the mark commits, then the login writes. The mark is stamped as the Hook of the user stamps it (users.go,
	// marksOf): with the instant of its own request, on the app's clock, a millisecond after the login's. It is never the database's now(): the
	// login's created_at is the host's z0.At, and a database clock that lags the host's (OrbStack's VM lags it by up to 10 ms under load, measured
	// 2026-12-17) would put the mark below the login and let it through (the flake of mg-p1b-9 and p1b-id2).
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	runs := 0
	var p pair
	err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(dtx z0.Tx) error {
		if runs++; runs == 1 {
			mark := z0.At(dtx.Context()).Add(time.Millisecond)
			if _, e := dtx.SQL().Exec(dtx.Context(), `SELECT 1 FROM users WHERE id = $1`, bob); e != nil { // the snapshot
				return e
			}
			if e := m.serializable(context.Background(), false, func(tx pgx.Tx) error { // the mark, a SERIALIZABLE writer of its own, commits
				_, e := tx.Exec(context.Background(), `UPDATE users SET sessions_valid_after = $2 WHERE id = $1`, bob, mark)
				return e
			}); e != nil {
				t.Fatal(e)
			}
		}
		return m.pairWriter(newUUID(), &p)(dtx, bob, []string{amrPassword})
	})
	if runs != 2 || !errors.Is(err, errCannotAct) {
		t.Errorf("a login racing a mark: %d runs, %v; want one abort and a refusal", runs, err)
	}
	if n := countWhere(t, pool, "token", "actor_id = $1 AND deleted_at IS NULL", bob); n != 0 || countWhere(t, pool, "sessions", "user_id = $1", bob) != 0 {
		t.Errorf("%d live rows or a record after the login that raced the mark", n)
	}
}

// Go-must 6: every path that revokes rows of a login or browser family ends its record in that transaction: off the resource's list (deleted_at) and off
// the account page at once; a live family is on both.
// Law: IdentityPredicates.revoke_ends_family
// Law: IdentityPredicates.listed_iff_live
// Law: IdentityPredicates.live_family_listed
// Law: IdentityPredicates.mirror_lists_dead
// Law: IdentityPredicates.later_tx_lists_dead
func TestEveryRevokeEndsTheRecordInItsTransaction(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	const deletesUsers = `{"key":"test-deletes-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`
	servedWith(m, shippedFor(m, map[string][]func([]Row) []Row{"user": {After(deletesUsers)}})) // the first app: the user's delete below is the module's, by a row of the test
	ctx := appCtx(m)
	inTx := func(q string, args ...any) {
		t.Helper()
		if err := m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := tx.Exec(ctx, q, args...); return e }); err != nil {
			t.Fatal(err)
		}
	}
	paths := map[string]func(uid, email string) (ended, kept string){
		"a family's revoke (a reuse, a refused refresh, a dead grant)": func(_, email string) (string, string) {
			fam := famOf(t, pool, str(login(t, m, email), "access_token"))
			inTx(revokeFamily, fam)
			return fam, ""
		},
		"the holder's /revoke of a refresh token": func(_, email string) (string, string) {
			tk := login(t, m, email)
			if ended, err := m.revokeToken(ctx, str(tk, "refresh_token"), ""); err != nil || !ended {
				t.Fatalf("revoke: %v %v", ended, err)
			}
			return famOf(t, pool, str(tk, "access_token")), ""
		},
		"a logout": func(uid, _ string) (string, string) {
			_, d, fam := browserOf(t, m, uid)
			inTx(endBrowserSQL, d)
			return fam, ""
		},
		"a new browser session ends the old one": func(uid, _ string) (string, string) {
			cookie, _, fam := browserOf(t, m, uid)
			_, _, kept := browserOf(t, m, uid, cookie)
			return fam, kept
		},
		"the other sessions of a user (revokeOthers)": func(uid, email string) (string, string) {
			mine := famOf(t, pool, str(login(t, m, email), "access_token"))
			other := famOf(t, pool, str(login(t, m, email), "access_token"))
			if err := m.serializable(ctx, false, func(tx pgx.Tx) error {
				n, e := revokeOthers(ctx, tx, uid, mine, m.idle(ctx))
				if e == nil && n != 1 {
					t.Errorf("revokeOthers counted %d live sessions, want 1", n)
				}
				return e
			}); err != nil {
				t.Fatal(err)
			}
			return other, mine
		},
		"a reset (identity.end_credentials)": func(uid, email string) (string, string) {
			fam := famOf(t, pool, str(login(t, m, email), "access_token"))
			inTx(`SELECT identity.end_credentials($1, false)`, uid)
			return fam, ""
		},
		"a mark (users_cut_tokens)": func(uid, _ string) (string, string) {
			_, _, fam := browserOf(t, m, uid)
			inTx(`UPDATE users SET sessions_valid_after = now() WHERE id = $1`, uid)
			return fam, ""
		},
		"the user's delete (the cascade to its records)": func(uid, email string) (string, string) {
			fam := famOf(t, pool, str(login(t, m, email), "access_token"))
			if err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error { _, e := tx.Delete("user", uid); return e }); err != nil {
				t.Fatal(err)
			}
			if n := countWhere(t, pool, "token", "family = $1 AND deleted_at IS NULL", fam); n != 0 {
				t.Errorf("%d rows of the family live after the user's delete", n)
			}
			return fam, ""
		},
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			email := "u" + newUUID()[:8] + "@example.com"
			uid := signed(t, m, email, goodPassword, true)
			ended, kept := path(uid, email)
			if !recordEnded(t, pool, ended) || onPage(t, m, uid, ended) {
				t.Errorf("the record of the ended family: ended %v, listed %v", recordEnded(t, pool, ended), onPage(t, m, uid, ended))
			}
			if kept != "" && (recordEnded(t, pool, kept) || !onPage(t, m, uid, kept)) {
				t.Errorf("the record of the live family: ended %v, listed %v", recordEnded(t, pool, kept), onPage(t, m, uid, kept))
			}
		})
	}
}

// Go-must 6: a write of a family's rows keeps the record with them: a refresh raises its end to the largest of the unrevoked rows, a browser family has one
// row (a second is refused by the unique index), and a used browser session's record has its row's last use.
// Law: IdentityPredicates.listed_iff_live
func TestARecordFollowsItsRows(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	_, tk := loginAs(t, m, "ann@example.com")
	fam := famOf(t, pool, str(tk, "access_token"))
	p, refused, err := m.rotate(ctx, str(tk, "refresh_token"), "", "", nil, false)
	if err != nil || refused != "" {
		t.Fatal(refused, err)
	}
	if n := countWhere(t, pool, "sessions", "id = $1::uuid AND deleted_at IS NULL AND expires_at = (SELECT max(expires_at) FROM token WHERE session_id = $1::uuid AND deleted_at IS NULL)", fam); n != 1 || p.refresh == "" {
		t.Error("the record's end is not the largest of its family's unrevoked rows after a refresh")
	}
	uid := signed(t, m, "bob@example.com", goodPassword, true)
	_, d, bfam := browserOf(t, m, uid)
	if _, err := pool.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, created_at)
		VALUES ($1, 'browser', $2, $3, '', '', now(), 'pwd', now() + interval '1 hour', 'person', now())`, digestOf("z0bs_second"), bfam, uid); sqlState(err) != "23505" {
		t.Errorf("a second row in a browser family: %v", err)
	}
	exec(t, pool, `UPDATE token SET used_at = now() - interval '5 minutes' WHERE digest = $1`, d)
	if n := countWhere(t, pool, "sessions", "id = $1::uuid AND last_used_at = (SELECT used_at FROM token WHERE digest = $2)", bfam, d); n != 1 {
		t.Error("the browser record's last use is not its row's")
	}
}

// Go-must 6: a session that timed out with no write stays on the resource's list, refused by every verifier, and one prune deletes every record with no
// live row while it leaves every live one (Lean D1: a prune that ended every record fails here).
// Law: IdentityPredicates.prune_leaves_live
func TestThePruneEndsTheDeadRecordsAndLeavesTheLive(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	uid, tk := loginAs(t, m, "ann@example.com")
	loginFam := famOf(t, pool, str(tk, "access_token"))
	exec(t, pool, `UPDATE token SET expires_at = now() - interval '1 second' WHERE family = $1 AND kind = 'access'`, loginFam) // the refresh lives on
	_, _, liveFam := browserOf(t, m, uid)
	idle, d, idleFam := browserOf(t, m, uid)
	exec(t, pool, `UPDATE token SET used_at = now() - interval '3 hours' WHERE digest = $1`, d)
	if _, ok, _ := m.browser(withCookie(idle)); ok || recordEnded(t, pool, idleFam) {
		t.Fatalf("a timed-out session: live %v, its record ended before the prune %v", ok, recordEnded(t, pool, idleFam))
	}
	if _, err := m.prune(ctx); err != nil {
		t.Fatal(err)
	}
	if !recordEnded(t, pool, idleFam) || countWhere(t, pool, "token", "family = $1 AND deleted_at IS NULL", idleFam) != 0 {
		t.Error("the prune left the record or a row of a timed-out session")
	}
	for name, fam := range map[string]string{"a login whose refresh token lives": loginFam, "a browser session in use": liveFam} {
		if recordEnded(t, pool, fam) || !onPage(t, m, uid, fam) {
			t.Errorf("%s: the prune ended its record", name)
		}
	}
}

// Go-must 7: a refresh and a revoke of one family racing: one aborts with 40001 and runs again; after both, in both orders, no row of the family verifies
// and its record is ended.
// Law: IdentityPredicates.revoke_ends_family
func TestARefreshRacingARevokeEndsTheFamily(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	begin := func() pgx.Tx {
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(ctx) })
		if _, err := tx.Exec(ctx, `SELECT 1`); err != nil { // the snapshot
			t.Fatal(err)
		}
		return tx
	}
	rotateIn := func(tx pgx.Tx, refresh string) (access string, err error) {
		var g grant
		var at time.Time
		var id, scopes, aud, amr string
		if err = tx.QueryRow(ctx, rotateSQL, digestOf(refresh), "").Scan(&id, &g.family, &g.actor, &scopes, &aud, &at, &amr, &g.kind, &g.via, &g.client, &g.session); err != nil {
			return "", err
		}
		g.scopes, g.aud, g.amr, g.authTime = strings.Fields(scopes), strings.Fields(aud), strings.Fields(amr), &at
		p, err := m.insertPair(ctx, tx, g, g.aud)
		return p.access, err
	}
	for _, refreshFirst := range []bool{true, false} {
		_, tk := loginAs(t, m, "u"+newUUID()[:8]+"@example.com")
		fam := famOf(t, pool, str(tk, "access_token"))
		refresh, revoke := begin(), begin()
		var first, second func() error
		var access string
		doRefresh := func() (e error) { access, e = rotateIn(refresh, str(tk, "refresh_token")); return e }
		doRevoke := func() error { _, e := revoke.Exec(ctx, revokeFamily, fam); return e }
		firstTx, secondTx := refresh, revoke
		if first, second = doRefresh, doRevoke; !refreshFirst {
			first, second, firstTx, secondTx = doRevoke, doRefresh, revoke, refresh
		}
		if err := first(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- second() }() // it waits on the row the first wrote
		if err := firstTx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		err := <-done
		if sqlState(err) != "40001" {
			t.Fatalf("refresh first %v: the second writer was not aborted: %v", refreshFirst, err)
		}
		_ = secondTx.Rollback(ctx)
		if err := m.serializable(ctx, false, func(tx pgx.Tx) error { // the run again
			if refreshFirst {
				_, e := tx.Exec(ctx, revokeFamily, fam)
				return e
			}
			_, e := rotateIn(tx, str(tk, "refresh_token"))
			if errors.Is(e, pgx.ErrNoRows) {
				return nil // a revoked parent rotates nothing
			}
			return e
		}); err != nil {
			t.Fatal(err)
		}
		for _, tok := range []string{str(tk, "access_token"), access} {
			if _, err := m.Verify(ctx, tok); tok != "" && err == nil {
				t.Errorf("refresh first %v: a token of the family verifies after both", refreshFirst)
			}
		}
		if countWhere(t, pool, "token", "family = $1 AND deleted_at IS NULL", fam) != 0 || !recordEnded(t, pool, fam) {
			t.Errorf("refresh first %v: a live row or a live record of the family", refreshFirst)
		}
	}
}

// Go-must 8: the proof of an address deletes, whatever the user holds, the password, the factor (on or pending) and its recovery codes, clears
// mfa_confirmed_at, revokes every row, and the keys and links go: holds_credential is false after it, the pre-hijacker's TOTP and recovery codes are
// refused, and the owner's new password logs in with no second step. The same for a pre-hijacker with a link and a factor and no password.
// Law: IdentityPredicates.proofNew_clears_holds
// Law: IdentityPredicates.proof_keeps_factor
func TestTheProofOfAnAddressEndsEveryCredential(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	recovery := strings.Repeat("R", recoveryChars)
	holds := func(uid string) (h bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT identity.holds_credential($1, $2)`, uid, m.idle(ctx)).Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	for _, withPassword := range []bool{true, false} {
		var uid string
		var tokens []string
		if withPassword { // a password, a session, a key, a link, a confirmed factor and its codes
			uid = signed(t, m, "pre"+newUUID()[:8]+"@example.com", goodPassword, false)
			p, err := m.loginPair(ctx, uid, amrPassword)
			if err != nil {
				t.Fatal(err)
			}
			tokens = append(tokens, p.access, keyFor(t, pool, uid, "1 hour"))
		} else { // a link and a factor, no password
			a, err := m.CreateUser(ctx, "pre"+newUUID()[:8]+"@example.com", false)
			if err != nil {
				t.Fatal(err)
			}
			uid = a.ID
		}
		linkFor(t, pool, uid)
		secret := factorOf(t, m, pool, uid, true, recovery)
		if !holds(uid) {
			t.Fatal("the pre-hijacker holds nothing before the proof")
		}
		if changed, err := m.MarkVerified(ctx, uid, false); err != nil || !changed {
			t.Fatal(changed, err)
		}
		if holds(uid) || countWhere(t, pool, "mfa", "user_id = $1", uid)+countWhere(t, pool, "recovery", "user_id = $1", uid)+countWhere(t, pool, "users", "id = $1 AND mfa_confirmed_at IS NOT NULL", uid) != 0 {
			t.Errorf("password %v: a credential, a factor row or a code is left after the proof", withPassword)
		}
		for _, j := range [][2]string{{totpNow(t, pool, secret), ""}, {"", recovery}} {
			if ok, err := m.Judge(ctx, uid, j[0], j[1]); ok || err != nil {
				t.Errorf("password %v: the pre-hijacker's second factor is accepted after the proof: %v", withPassword, err)
			}
		}
		for _, tok := range tokens {
			if _, err := m.Verify(ctx, tok); err == nil {
				t.Errorf("password %v: a token or key of before the proof verifies", withPassword)
			}
		}
		exec(t, pool, `INSERT INTO password (user_id, hash, changed_at) VALUES ($1, $2, now())`, uid, hashedOnce(t, m, "owner's own password"))
		if p, err := m.loginPair(ctx, uid, amrPassword); err != nil || p.access == "" {
			t.Errorf("password %v: the owner's login after the proof: %v", withPassword, err)
		}
	}
}

// Go-must 8 (review M1, notes c): a reset of an unverified address is the address's first proof: it ends the pre-hijacker's factor and recovery codes
// as a verify does, so the owner's reset answers the login itself and the owner's new password logs in with no second step. A verified user keeps the
// factor and its codes through every proof path: a reset (it answers mfa_required) and a verify (MarkVerified changes nothing).
// Law: IdentityPredicates.proofNew_clears_holds
// Law: IdentityPredicates.proof_keeps_factor
func TestOnlyTheFirstProofOfAnAddressEndsTheFactor(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	recovery := strings.Repeat("R", recoveryChars)
	reset := func(uid, email string) (int, string) { // a reset challenge of the user, as /otp makes it, proved with a new password
		ch := newChallenge(8)
		exec(t, pool, `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, expires_at) VALUES ($1, $2, $3, $4, 'reset', now() + interval '10 minutes')`,
			ch.id, ch.digest, uid, email)
		return prove(m, "192.0.2.201:1", ch.text, email, "reset", ch.code, "the owner's new password")
	}
	factor := func(uid string) (on bool, rows int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT identity.factor_on($1) AND mfa_confirmed_at IS NOT NULL FROM users WHERE id = $1`, uid).Scan(&on); err != nil {
			t.Fatal(err)
		}
		return on, countWhere(t, pool, "mfa", "user_id = $1", uid) + countWhere(t, pool, "recovery", "user_id = $1 AND used_at IS NULL", uid)
	}

	email := "pre" + newUUID()[:8] + "@example.com"
	pre := signed(t, m, email, goodPassword, false) // the pre-hijacker's password, factor and code
	factorOf(t, m, pool, pre, true, recovery)
	if c, body := reset(pre, email); c != 200 || !strings.Contains(body, "access_token") {
		t.Errorf("the owner's reset of an unverified address: %d %s, want the login with no second step", c, body)
	}
	if on, rows := factor(pre); on || rows != 0 {
		t.Errorf("the reset of an unverified address left the factor on %v, %d factor rows and codes", on, rows)
	}
	exec(t, pool, `DELETE FROM attempt`)
	if c, body, _ := post(m, "/auth/login", "192.0.2.200:1", cr(email, "the owner's new password")); c != 200 || !strings.Contains(body, "access_token") {
		t.Errorf("the owner's login after the reset: %d %s, want no second step", c, body)
	}

	email = "own" + newUUID()[:8] + "@example.com"
	owner := signed(t, m, email, goodPassword, true)
	factorOf(t, m, pool, owner, true, recovery)
	if c, body := reset(owner, email); c != 401 || !strings.Contains(body, "mfa_required") {
		t.Errorf("the reset of a verified address: %d %s, want mfa_required", c, body)
	}
	if changed, err := m.MarkVerified(ctx, owner, false); err != nil || changed {
		t.Errorf("a verify of a verified address: changed %v, %v", changed, err)
	}
	if on, rows := factor(owner); !on || rows != 2 {
		t.Errorf("a verified user's factor after a reset and a verify: on %v, %d factor rows and codes, want on and 2", on, rows)
	}
}

// Notes (b) of the review: a second factor is enrolled only on a verified address. The forced enrolment of a user whose address is not verified is
// refused (errUnverified: 403 verified_email_required) with no challenge written; a verified user gets one.
func TestAForcedEnrolmentNeedsAVerifiedAddress(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	for _, verified := range []bool{false, true} {
		uid := signed(t, m, "u"+newUUID()[:8]+"@example.com", goodPassword, verified)
		var challenge string
		err := m.serializable(ctx, false, func(tx pgx.Tx) (e error) {
			challenge, e = m.enrolStep(ctx, tx, uid, []string{amrPassword}, errSessionRefused, time.Minute)
			return e
		})
		n := countWhere(t, pool, "token", "actor_id = $1::uuid AND kind = 'enrol'", uid)
		if verified && (err != nil || challenge == "" || n != 1) || !verified && (!errors.Is(err, errUnverified) || challenge != "" || n != 0) {
			t.Errorf("verified %v: the enrolment answered %q, %v, with %d challenges", verified, challenge, err, n)
		}
	}
}

// Go-must 3 (review L5): a use whose write finds nothing to write (here a trigger of the test drops it, as a session that died between the read and the
// write does) is no use: browser() answers not live, though its read found the session live. A use whose write holds is live and moves the last use.
// Law: IdentityPredicates.touch_unchecked_revives
func TestAUseThatWritesNothingIsNotLive(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test makes a function and a trigger
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	cookie, d, _ := browserOf(t, m, uid)
	exec(t, pool, `UPDATE token SET used_at = now() - interval '90 seconds' WHERE digest = $1`, d) // live, and more than a minute old: the use writes
	exec(t, pool, `CREATE FUNCTION test_drop_touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`)
	exec(t, pool, `CREATE TRIGGER test_drop_touch BEFORE UPDATE ON token FOR EACH ROW EXECUTE FUNCTION test_drop_touch()`)
	if _, ok, err := m.browser(withCookie(cookie)); ok || err != nil {
		t.Errorf("a use whose write wrote nothing: live %v, %v", ok, err)
	}
	exec(t, pool, `DROP TRIGGER test_drop_touch ON token`)
	if _, ok, err := m.browser(withCookie(cookie)); !ok || err != nil || countWhere(t, pool, "token", "digest = $1 AND used_at > now() - interval '1 minute'", d) != 1 {
		t.Errorf("a use whose write holds: live %v, %v, or its last use did not move", ok, err)
	}
}

// confirmIn is the confirm of the factor of uid at the instant at, as confirmFactor and the Hook of confirm_factor write it in one transaction: the row
// proved by confirmSQL, then the one copy of "on", users.mfa_confirmed_at, only when the row was.
const confirmIn = `WITH f AS (` + confirmSQL + `) UPDATE users SET mfa_confirmed_at = $3 WHERE id = $1 AND EXISTS (SELECT 1 FROM f)`

// Go-must 8: a pre-hijacker's confirm racing the owner's proof: one aborts with 40001, and after both, in both orders, no factor is on.
// Law: IdentityPredicates.proofNew_clears_holds
func TestAConfirmRacingTheProofLeavesTheFactorOff(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	type execer interface {
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	}
	for _, confirmFirst := range []bool{true, false} {
		uid := signed(t, m, "pre"+newUUID()[:8]+"@example.com", goodPassword, false)
		factorOf(t, m, pool, uid, false)
		confirm := func(q execer) error { _, e := q.Exec(ctx, confirmIn, uid, int64(1), time.Now()); return e }
		proof := func(q execer) error { // the SQL of markVerified: the patch of the user (the Hook clears mfa_confirmed_at in it), then the end of the credentials
			if _, e := q.Exec(ctx, `UPDATE users SET email_verified_at = now(), credentials_changed_at = now(), mfa_confirmed_at = NULL WHERE id = $1`, uid); e != nil {
				return e
			}
			_, e := q.Exec(ctx, `SELECT identity.end_credentials($1, true)`, uid)
			return e
		}
		begin := func() pgx.Tx {
			tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tx.Rollback(ctx) })
			if _, err := tx.Exec(ctx, `SELECT 1`); err != nil {
				t.Fatal(err)
			}
			return tx
		}
		firstTx, secondTx := begin(), begin()
		first, second := confirm, proof
		if !confirmFirst {
			first, second = proof, confirm
		}
		if err := first(firstTx); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- second(secondTx) }()
		if err := firstTx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; sqlState(err) != "40001" {
			t.Fatalf("confirm first %v: the second was not aborted: %v", confirmFirst, err)
		}
		_ = secondTx.Rollback(ctx)
		if err := second(pool); err != nil { // the run again
			t.Fatal(err)
		}
		if n := countWhere(t, pool, "users", "id = $1 AND (identity.factor_on(id) OR mfa_confirmed_at IS NOT NULL)", uid); n != 0 {
			t.Errorf("confirm first %v: the factor is on after the proof", confirmFirst)
		}
	}
}

// Go-must 9: holds_credential, the one read of resolveOwner: each class alone holds (a password, a factor that is on, a live session row, a live key, a
// live link), and an expired key, a key or a link at the cut K, or a revoked row alone does not.
// Law: IdentityPredicates.owner_old_covers
// Law: IdentityPredicates.owner_old_stricter
func TestHoldsACredentialIsEachClassAlone(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m)
	key := func(uid, expires string) { keyFor(t, pool, uid, expires) }
	link := func(uid string) { linkFor(t, pool, uid) }
	cutK := func(uid string) {
		exec(t, pool, `UPDATE users SET credentials_changed_at = now() + interval '1 second' WHERE id = $1`, uid)
	}
	classes := map[string]struct {
		give  func(uid string)
		holds bool
	}{
		"nothing": {func(string) {}, false},
		"a password": {func(uid string) {
			exec(t, pool, `INSERT INTO password (user_id, hash, changed_at) VALUES ($1, 'x', now())`, uid)
		}, true},
		"a factor that is on": {func(uid string) { factorOf(t, m, pool, uid, true) }, true},
		"a pending factor":    {func(uid string) { factorOf(t, m, pool, uid, false) }, false},
		"a live session row": {func(uid string) {
			if _, err := m.loginPair(ctx, uid, amrEmail); err != nil {
				t.Fatal(err)
			}
		}, true},
		"a revoked session row": {func(uid string) {
			if _, err := m.loginPair(ctx, uid, amrEmail); err != nil {
				t.Fatal(err)
			}
			exec(t, pool, `UPDATE token SET deleted_at = now() WHERE actor_id = $1`, uid)
		}, false},
		"a live key":        {func(uid string) { key(uid, "1 hour") }, true},
		"an expired key":    {func(uid string) { key(uid, "-1 second") }, false},
		"a key at the cut":  {func(uid string) { key(uid, "1 hour"); cutK(uid) }, false},
		"a live link":       {func(uid string) { link(uid) }, true},
		"a link at the cut": {func(uid string) { link(uid); cutK(uid) }, false},
	}
	for name, c := range classes {
		a, err := m.CreateUser(ctx, "u"+newUUID()[:8]+"@example.com", false)
		if err != nil {
			t.Fatal(err)
		}
		c.give(a.ID)
		var held bool
		if err := pool.QueryRow(ctx, `SELECT identity.holds_credential($1, $2)`, a.ID, m.idle(ctx)).Scan(&held); err != nil {
			t.Fatal(err)
		}
		if held != c.holds {
			t.Errorf("%s: holds %v, want %v", name, held, c.holds)
		}
		// the site: the owner check refuses an unverified user who holds a credential, and takes one who holds none
		var got string
		err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) (e error) { got, e = m.resolveOwner(tx, a.ID); return e })
		if c.holds != (err != nil) || err == nil && !strings.EqualFold(got, a.ID) {
			t.Errorf("%s: the owner check answered %q, %v", name, got, err)
		}
	}
}

// Go-must 10: one copy of "a factor is on", users.mfa_confirmed_at above the cut F. A pending row made after a factor reset and confirmed with a stamp at
// or below the reset (a replica whose clock lags) is refused; one above is on at every reader: the second step of a login, the recovery codes, the
// summary of the user and the owner check.
// Law: IdentityPredicates.lagging_confirm_splits
// Law: IdentityPredicates.factor_column_exact
// Law: IdentityPredicates.factorOn_is_facLive
func TestALaggingConfirmIsRefused(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	// the reset stamped on the issuing clock, as the Hook of factor_reset stamps it (z0.At): a database clock that leads the host's put the mark above the
	// login's instant below, and the login made no step
	exec(t, pool, `UPDATE users SET factors_reset_at = $2 WHERE id = $1`, uid, time.Now())
	var reset time.Time
	if err := pool.QueryRow(ctx, `SELECT factors_reset_at FROM users WHERE id = $1`, uid).Scan(&reset); err != nil {
		t.Fatal(err)
	}
	if err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(dtx z0.Tx) error {
		_, e := pendingFactor(dtx, uid, make([]byte, totpBytes), "", reset.Add(time.Second), reset.Add(time.Hour)) // made after the reset
		return e
	}); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{reset.Add(-time.Second), reset} {
		exec(t, pool, confirmIn, uid, int64(1), at)
		if n := countWhere(t, pool, "users", "id = $1 AND (identity.factor_on(id) OR mfa_confirmed_at IS NOT NULL)", uid); n != 0 {
			t.Errorf("a confirm stamped %v from the reset turned the factor on", at.Sub(reset))
		}
	}
	exec(t, pool, confirmIn, uid, int64(1), reset.Add(2*time.Second))
	exec(t, pool, `INSERT INTO recovery (user_id, digest) VALUES ($1, encode(sha256('x'), 'hex'))`, uid)
	var on, held bool
	var left *int64
	if err := pool.QueryRow(ctx, `SELECT identity.factor_on(id) AND mfa_confirmed_at IS NOT NULL, recovery_left, identity.holds_credential(id, 0) FROM users WHERE id = $1`, uid).Scan(&on, &left, &held); err != nil || !on || left == nil || *left != 1 || !held {
		t.Fatalf("a confirm above the reset: on %v, recovery_left %v, holds %v, %v", on, left, held, err)
	}
	var challenge string
	if err := m.serializable(ctx, false, func(tx pgx.Tx) (e error) {
		challenge, e = m.pendingStep(ctx, tx, uid, []string{amrPassword}, time.Minute)
		return e
	}); err != nil || challenge == "" {
		t.Errorf("a login of a user whose factor is on asks no second step: %v", err)
	}
}
