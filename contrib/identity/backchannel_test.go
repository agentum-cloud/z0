// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// OpenID Connect Back-Channel Logout 1.0 (story 18.8-BCL): the test list of z0-laws Logout.lean, "The world the Go must make true", BCL-1 to
// BCL-8. Each test names the Go-must it holds and the laws it stands for.

// relyingParty is a client's backchannel_logout_uri: a TLS server of the test that keeps every logout token posted to it, the path it was posted
// to and its Content-Type, and answers status (500 to the next fails posts); a post to /hold is only counted and never answered (the client's
// time limit ends it), one to a path of rpLags is answered after its lag, counted in lagging (the most at once in lagMost), and one to /blip
// after 200 ms, the first of them after 1.5 s (blips counts them; never in lagging).
type relyingParty struct {
	srv              *httptest.Server
	status           atomic.Int32
	fails            atomic.Int32
	held             atomic.Int32
	blips            atomic.Int32
	lagging, lagMost atomic.Int32
	mu               sync.Mutex
	posts            []rpPost
}

// rpLags are the paths at which the relying party answers a post late: /lag a client that answers fast, but not at once; /slowish one that is
// slow but healthy (the review's Y3); /slow one that answers just within the time limit of a try (fetchTimeout), so it never fails (M-D5).
var rpLags = map[string]time.Duration{"/lag": 200 * time.Millisecond, "/slowish": 1200 * time.Millisecond, "/slow": 4900 * time.Millisecond}

// lag counts a lagging post in, and the most at once.
func (rp *relyingParty) lag() {
	n := rp.lagging.Add(1)
	for most := rp.lagMost.Load(); n > most && !rp.lagMost.CompareAndSwap(most, n); most = rp.lagMost.Load() {
	}
}

type rpPost struct{ token, path, contentType, userAgent string }

func (rp *relyingParty) got() []rpPost {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	return slices.Clone(rp.posts)
}

// bclWorld is a provider whose client c registered a backchannel_logout_uri at rp (reached through the module's one client of the addresses a
// stranger chose, its address rules lifted for the loopback the server is on) and whose client quiet registered none, with ann signed up.
type bclWorld struct {
	m        *Module
	pool     *pgxpool.Pool
	ann      string
	c, quiet cfx
	rp       *relyingParty
	uri      string
}

func newBCL(t *testing.T) *bclWorld {
	t.Helper()
	m, pool, _ := pm(t)
	rp := &relyingParty{}
	rp.status.Store(http.StatusOK)
	rp.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			rp.held.Add(1)
			_ = r.ParseForm() // the body read, the server watches the connection: the client's time limit closes it and ends this
			select {
			case <-r.Context().Done():
			case <-time.After(2 * fetchTimeout):
			}
			return
		}
		_ = r.ParseForm()
		if r.URL.Path == "/blip" { // a client that answers in 200 ms, but once took 1.5 s (the review's Y7)
			lag := 200 * time.Millisecond
			if rp.blips.Add(1) == 1 {
				lag = 1500 * time.Millisecond
			}
			select {
			case <-r.Context().Done():
			case <-time.After(lag):
			}
		}
		if lag := rpLags[r.URL.Path]; lag > 0 {
			rp.lag()
			select {
			case <-r.Context().Done():
			case <-time.After(lag):
			}
			rp.lagging.Add(-1)
		}
		rp.mu.Lock()
		rp.posts = append(rp.posts, rpPost{r.PostForm.Get("logout_token"), r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("User-Agent")})
		rp.mu.Unlock()
		if rp.fails.Add(-1) >= 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(int(rp.status.Load()))
	}))
	t.Cleanup(rp.srv.Close)
	certs := x509.NewCertPool()
	certs.AddCert(rp.srv.Certificate())
	_, port, _ := net.SplitHostPort(rp.srv.Listener.Addr().String())
	m.fetch = &fetcher{port: port, tlsConf: &tls.Config{RootCAs: certs}, dialOK: func(netip.Addr, string) bool { return true }, // before any app: no runner reads it yet
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}
	w := &bclWorld{m: m, pool: pool, rp: rp, ann: signed(t, m, "ann@example.com", goodPassword, true), c: oidcClient(t, pool, nil), quiet: oidcClient(t, pool, nil),
		uri: "https://rp.example.com:" + port + "/bcl"}
	exec(t, pool, `UPDATE oauth_clients SET backchannel_logout_uri = $2 WHERE client_id = $1`, w.c.id, w.uri)
	return w
}

// redeem gets a code for client c at the browser a (signing ann in first when a holds no session) and redeems it: the status and the answer.
func (w *bclWorld) redeem(t *testing.T, a *agent, c cfx, scope string) (int, map[string]any) {
	t.Helper()
	v, chal := pkce()
	code, last := a.code(c, "ann@example.com", chal, "scope", scope)
	if code == "" {
		t.Fatalf("no code for %s: %d %v", c.id, last.Code, last.Header())
	}
	st, out, _ := a.token(exchange(code, v, c))
	return st, out
}

// signIn is a browser of ann that redeemed a code of each client given (scope openid, with offline_access when offline): the browser, the id of
// its session record and the answers of the redemptions.
func (w *bclWorld) signIn(t *testing.T, offline bool, cs ...cfx) (*agent, string, []map[string]any) {
	t.Helper()
	scope := "openid"
	if offline {
		scope += " offline_access"
	}
	a := newAgent(t, w.m)
	var outs []map[string]any
	for _, c := range cs {
		st, out := w.redeem(t, a, c, scope)
		if st != http.StatusOK {
			t.Fatalf("the redemption for %s: %d %v", c.id, st, out)
		}
		outs = append(outs, out)
	}
	return a, w.sessionOf(t, a), outs
}

// sessionOf is the id of the session record of the browser a.
func (w *bclWorld) sessionOf(t *testing.T, a *agent) (sid string) {
	t.Helper()
	if err := w.pool.QueryRow(context.Background(), `SELECT session_id::text FROM token WHERE digest = $1`, digestOf(a.cookies[cookieSession])).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	return sid
}

// rows are the delivery rows of session sid for client (every one, whatever its state).
func (w *bclWorld) rows(t *testing.T, sid, client string) int {
	t.Helper()
	return countWhere(t, w.pool, "z0_outbox", "action = 'backchannel_logout' AND record_id = $1::uuid AND tags[1] = $2", sid, client)
}

// clients is the field clients of the record sid.
func (w *bclWorld) clients(t *testing.T, sid string) (list string) {
	t.Helper()
	if err := w.pool.QueryRow(context.Background(), `SELECT coalesce(clients, '') FROM sessions WHERE id = $1::uuid`, sid).Scan(&list); err != nil {
		t.Fatal(err)
	}
	return list
}

// refresh presents a refresh token of client c.
func (w *bclWorld) refresh(t *testing.T, c cfx, refresh string) (int, map[string]any) {
	t.Helper()
	st, out, _ := newAgent(t, w.m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}})
	return st, out
}

// logout signs the browser a out.
func (w *bclWorld) logout(t *testing.T, a *agent) {
	t.Helper()
	if code, out := signOutOf(w.m, a.cookies[cookieSession]); code != http.StatusOK || !out {
		t.Fatalf("the logout: %d", code)
	}
}

// sidOf is the sid of an ID token, and whether it has one.
func sidOf(t *testing.T, idToken string) (string, bool) {
	t.Helper()
	_, cl := claimsOf(t, idToken)
	s, ok := cl["sid"].(string)
	return s, ok
}

// until waits for ok, for at most pgtest.Patience.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// BCL-1 (Logout.issued_sid_listed): the redemption of a code lists its client in the record of the code's browser session, once, and its ID token's
// sid is that record's id.
func TestARedemptionListsItsClientOnceAndItsSidIsTheRecord(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	a, sid, outs := w.signIn(t, false, w.c, w.quiet)
	for i, out := range outs {
		if got, ok := sidOf(t, s2(out["id_token"])); !ok || got != sid {
			t.Errorf("redemption %d: sid %q, want the session record %s", i, got, sid)
		}
	}
	if got := w.clients(t, sid); got != w.c.id+" "+w.quiet.id {
		t.Fatalf("clients %q, want both, in order", got)
	}
	if st, out := w.redeem(t, a, w.c, "openid"); st != http.StatusOK {
		t.Fatalf("a second redemption of c: %d %v", st, out)
	}
	if got := w.clients(t, sid); got != w.c.id+" "+w.quiet.id {
		t.Errorf("after a second redemption of c, clients %q: a client is listed once", got)
	}
}

// BCL-1 (Logout.issue_needs_live, control join_unchecked_strands): a code redeemed after its browser session ended, or once it is idle past its
// limit, is invalid_grant: nothing is issued, the client is not listed, the code is not spent.
func TestACodeRedeemedAfterItsSessionEndedIsRefused(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"a logout", "idle past its limit"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			a, sid, _ := w.signIn(t, false, w.quiet)
			v, chal := pkce()
			code, last := a.code(w.c, "ann@example.com", chal, "scope", "openid")
			if code == "" {
				t.Fatalf("no code: %d", last.Code)
			}
			if end == "a logout" {
				w.logout(t, a)
			} else {
				exec(t, w.pool, `UPDATE token SET used_at = now() - interval '3 hours' WHERE session_id = $1::uuid AND kind = 'browser'`, sid)
			}
			st, out, _ := a.token(exchange(code, v, w.c))
			if st != http.StatusBadRequest || out["error"] != "invalid_grant" {
				t.Fatalf("the redemption: %d %v, want 400 invalid_grant", st, out)
			}
			if got := w.clients(t, sid); got != w.quiet.id {
				t.Errorf("clients %q, want quiet alone", got)
			}
			if n := countWhere(t, w.pool, "token", "client_id = $1 AND kind <> 'code'", w.c.id); n != 0 {
				t.Errorf("%d tokens issued to c", n)
			}
			if n := countWhere(t, w.pool, "token", "client_id = $1 AND kind = 'code' AND used_at IS NULL", w.c.id); n != 1 {
				t.Errorf("the code is spent (%d unspent): a refusal writes nothing", n)
			}
		})
	}
}

// BCL-1 (Logout.refresh_survives_end, refresh_after_end_no_sid, refresh_appends_nothing, refresh_writes_no_row; control
// strict_refresh_breaks_offline): while the session lives the refresh's ID token carries its sid; after a logout or the idle prune (neither revokes
// an offline_access token: S2b) the refresh is 200 with an ID token without sid, the record's clients unchanged and no new delivery row.
func TestARefreshAfterALogoutOrTheIdlePruneHasNoSid(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"a logout", "the idle prune"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			a, sid, outs := w.signIn(t, true, w.c)
			st, out := w.refresh(t, w.c, s2(outs[0]["refresh_token"]))
			if got, ok := sidOf(t, s2(out["id_token"])); st != http.StatusOK || !ok || got != sid {
				t.Fatalf("a refresh while the session lives: %d sid %q, want %s", st, got, sid)
			}
			if end == "a logout" {
				w.logout(t, a)
			} else {
				exec(t, w.pool, `UPDATE token SET used_at = now() - interval '3 hours' WHERE session_id = $1::uuid AND kind = 'browser'`, sid)
				if _, err := w.m.prune(appCtx(w.m)); err != nil {
					t.Fatal(err)
				}
			}
			if !recordEnded(t, w.pool, sid) || w.rows(t, sid, w.c.id) != 1 {
				t.Fatalf("the end: record ended %v, %d delivery rows for c", recordEnded(t, w.pool, sid), w.rows(t, sid, w.c.id))
			}
			all := countWhere(t, w.pool, "z0_outbox", "action = 'backchannel_logout'")
			_, code := claimsOf(t, s2(outs[0]["id_token"]))
			until(t, "the database's clock passes the second of the code's ID token, so the refresh's iat is its own", func() bool {
				return countRows(t, w.pool, `SELECT count(*) FROM (SELECT 1 WHERE now() >= to_timestamp($1::float8 + 1)) x`, code["iat"]) == 1
			})
			st, out = w.refresh(t, w.c, s2(out["refresh_token"]))
			if st != http.StatusOK || s2(out["id_token"]) == "" {
				t.Fatalf("the refresh after %s: %d %v, want 200 with an ID token", end, st, out)
			}
			if got, ok := sidOf(t, s2(out["id_token"])); ok {
				t.Errorf("the ID token of a refresh after the end carries sid %q", got)
			}
			_, cl := claimsOf(t, s2(out["id_token"]))
			if cl["aud"] != w.c.id || cl["sub"] != w.ann || cl["nonce"] != nil || cl["at_hash"] != atHash(s2(out["access_token"])) {
				t.Errorf("the refresh's ID token: %v", cl)
			}
			// OpenID Core 12.2: iss and auth_time are the code's ID token's, iat is the refresh's own
			_, first := claimsOf(t, s2(outs[0]["id_token"]))
			if cl["iss"] != "https://id.example.com" || cl["iss"] != first["iss"] || cl["auth_time"] == nil || cl["auth_time"] != first["auth_time"] {
				t.Errorf("the refresh's iss %v and auth_time %v, the code's %v and %v", cl["iss"], cl["auth_time"], first["iss"], first["auth_time"])
			}
			if iat, was := cl["iat"].(float64), first["iat"].(float64); iat <= was || iat > float64(time.Now().Unix()+1) {
				t.Errorf("the refresh's iat %v, the code's %v: a new instant", iat, was)
			}
			if got := w.clients(t, sid); got != w.c.id {
				t.Errorf("clients %q after the refresh, want c alone", got)
			}
			if n := countWhere(t, w.pool, "z0_outbox", "action = 'backchannel_logout'"); n != all {
				t.Errorf("%d delivery rows after the refresh, %d before", n, all)
			}
		})
	}
}

// BCL-1 (Logout.refresh_refused_after_mark, mark_revokes_all, refresh_rotates; control mark_refuses_refresh): end_sessions, a disable, a factor
// reset, a password reset, end_credentials of a proof and a reuse each revoke the client's family, so its refresh is invalid_grant with no ID
// token; a refresh token presented again after its accepted refresh is invalid_grant, with no ID token and no delivery row.
func TestARefreshAfterAMarkOrAReuseIsRefused(t *testing.T) {
	t.Parallel()
	ends := map[string]func(*bclWorld) error{
		"end_sessions": func(w *bclWorld) error {
			_, err := w.pool.Exec(context.Background(), `UPDATE users SET sessions_valid_after = now() WHERE id = $1`, w.ann)
			return err
		},
		"a disable": func(w *bclWorld) error {
			_, err := w.pool.Exec(context.Background(), `UPDATE users SET disabled_at = now(), sessions_valid_after = now() WHERE id = $1`, w.ann)
			return err
		},
		"a factor reset": func(w *bclWorld) error {
			return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { _, err := w.m.resetFactor(tx, w.ann); return err })
		},
		"a password reset": func(w *bclWorld) error {
			return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { return w.m.endCredentialsOf(tx, w.ann, "proof", nil, false) })
		},
		"end_credentials of a proof": func(w *bclWorld) error {
			return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { return w.m.endCredentialsOf(tx, w.ann, "proof", nil, true) })
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			_, _, outs := w.signIn(t, true, w.c)
			if err := end(w); err != nil {
				t.Fatal(err)
			}
			if st, out := w.refresh(t, w.c, s2(outs[0]["refresh_token"])); st != http.StatusBadRequest || out["error"] != "invalid_grant" || out["id_token"] != nil {
				t.Errorf("the refresh after %s: %d %v, want 400 invalid_grant", name, st, out)
			}
		})
	}
	t.Run("a reuse", func(t *testing.T) {
		t.Parallel()
		w := newBCL(t)
		_, sid, outs := w.signIn(t, true, w.c)
		first := s2(outs[0]["refresh_token"])
		if st, out := w.refresh(t, w.c, first); st != http.StatusOK {
			t.Fatalf("the first refresh: %d %v", st, out)
		}
		if st, out := w.refresh(t, w.c, first); st != http.StatusBadRequest || out["error"] != "invalid_grant" || out["id_token"] != nil {
			t.Errorf("the same refresh token again: %d %v, want 400 invalid_grant", st, out)
		}
		// a reuse revokes the client's family, which has no record of its own and lists no client: no delivery row, the browser session lives
		if n := w.rows(t, sid, w.c.id); n != 0 || recordEnded(t, w.pool, sid) {
			t.Errorf("after the reuse: %d delivery rows, record ended %v", n, recordEnded(t, w.pool, sid))
		}
	})
}

// BCL-1 (review lows L-c and L-d of the Lean verdict): the sid of a refresh is bound to its row's client and user. The refresh token of c is
// refused to quiet (its row's client); a refresh token of bob whose row names ann's session (which lists c) gets an ID token with no sid.
func TestTheSidOfARefreshIsBoundToItsRowsClientAndUser(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	_, sid, outs := w.signIn(t, true, w.c)
	if st, out := w.refresh(t, w.quiet, s2(outs[0]["refresh_token"])); st != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Errorf("c's refresh token presented by quiet: %d %v", st, out)
	}
	bob := signed(t, w.m, "bob@example.com", goodPassword, true)
	b := newAgent(t, w.m)
	v, chal := pkce()
	code, _ := b.code(w.c, "bob@example.com", chal, "scope", "openid offline_access")
	st, bobs, _ := b.token(exchange(code, v, w.c))
	if st != http.StatusOK {
		t.Fatalf("bob's redemption: %d %v", st, bobs)
	}
	exec(t, w.pool, `UPDATE token SET sid = $1 WHERE actor_id = $2::uuid AND client_id = $3`, sid, bob, w.c.id)
	st, out := w.refresh(t, w.c, s2(bobs["refresh_token"]))
	if st != http.StatusOK {
		t.Fatalf("bob's refresh: %d %v", st, out)
	}
	if got, ok := sidOf(t, s2(out["id_token"])); ok {
		t.Errorf("bob's ID token carries ann's session %q", got)
	}
}

// BCL-1 (Lean verdict L1: refresh_writes_no_row and refresh_after_end_no_sid assume it; control dup_id_rotation_ends): token.id is the primary
// key, so a second row of an id is refused.
func TestATokenIDIsThePrimaryKey(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	if n := countRows(t, pool, `SELECT count(*) FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
		WHERE i.indrelid = 'public.token'::regclass AND i.indisprimary AND i.indnatts = 1 AND a.attname = 'id'`); n != 1 {
		t.Fatalf("token.id is not the primary key (%d)", n)
	}
	uid := newUUID()
	exec(t, pool, `INSERT INTO users (id, version, created_at, updated_at, email, email_key) VALUES ($1, 1, now(), now(), 'pk@example.com', 'pk@example.com')`, uid)
	ins := `INSERT INTO token (id, digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at)
		VALUES ('00000000-0000-4000-8000-00000000c0de', encode(sha256(gen_random_uuid()::text::bytea), 'hex'), 'refresh', gen_random_uuid()::text, $1, '', '', now(), '', now() + interval '1 hour')`
	exec(t, pool, ins, uid)
	_, err := pool.Exec(context.Background(), ins, uid)
	if pe := (*pgconn.PgError)(nil); !errors.As(err, &pe) || pe.Code != "23505" {
		t.Errorf("a second token row of one id: %v, want 23505", err)
	}
}

// BCL-2 (Logout.logout_once_per_end, no_edge_repeats; control engine_events_miss_cut): every way a session ends writes exactly one delivery row for
// each listed client with a backchannel_logout_uri (c) and none for a client without one (quiet), and the client is told; a later write of the
// ended record writes no other.
func TestEveryEndOfASessionTellsEachListedClientOnce(t *testing.T) {
	t.Parallel()
	prune := func(w *bclWorld, sid, set string) error {
		if _, err := w.pool.Exec(context.Background(), `UPDATE token SET `+set+` WHERE session_id = $1::uuid AND kind = 'browser'`, sid); err != nil {
			return err
		}
		_, err := w.m.prune(appCtx(w.m))
		return err
	}
	moduleDeletesUsers := `{"key":"module-deletes-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`
	ends := map[string]struct {
		before func(*bclWorld)
		end    func(*bclWorld, *agent, string) error
	}{
		"a logout": {end: func(w *bclWorld, a *agent, _ string) error {
			if code, out := signOutOf(w.m, a.cookies[cookieSession]); code != http.StatusOK || !out {
				return errors.New("the logout failed")
			}
			return nil
		}},
		"the engine's delete (DELETE /sessions/{id})": {end: func(w *bclWorld, _ *agent, sid string) error {
			return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { _, err := tx.Delete("session", sid); return err })
		}},
		"end_sessions": {end: func(w *bclWorld, _ *agent, _ string) error {
			_, err := w.pool.Exec(context.Background(), `UPDATE users SET sessions_valid_after = now() WHERE id = $1`, w.ann)
			return err
		}},
		"a disable": {end: func(w *bclWorld, _ *agent, _ string) error {
			_, err := w.pool.Exec(context.Background(), `UPDATE users SET disabled_at = now(), sessions_valid_after = now() WHERE id = $1`, w.ann)
			return err
		}},
		"a factor reset": {end: func(w *bclWorld, _ *agent, _ string) error {
			return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { _, err := w.m.resetFactor(tx, w.ann); return err })
		}},
		"a password reset": {end: func(w *bclWorld, _ *agent, _ string) error {
			return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { return w.m.endCredentialsOf(tx, w.ann, "proof", nil, false) })
		}},
		"end_credentials of a proof": {end: func(w *bclWorld, _ *agent, _ string) error {
			return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { return w.m.endCredentialsOf(tx, w.ann, "proof", nil, true) })
		}},
		"the user's delete": {
			before: func(w *bclWorld) {
				servedWith(w.m, shippedFor(w.m, map[string][]func([]Row) []Row{"user": {After(moduleDeletesUsers)}}))
			},
			end: func(w *bclWorld, _ *agent, _ string) error {
				return z0.Do(appCtx(w.m), z0.AsHandler(w.m.self), func(tx z0.Tx) error { _, err := tx.Delete("user", w.ann); return err })
			}},
		"the prune of an idle session": {end: func(w *bclWorld, _ *agent, sid string) error {
			return prune(w, sid, `used_at = now() - interval '3 hours'`)
		}},
		"the prune of an expired session": {end: func(w *bclWorld, _ *agent, sid string) error {
			return prune(w, sid, `expires_at = now() - interval '1 second'`)
		}},
	}
	for name, e := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			if e.before != nil {
				e.before(w)
			}
			a, sid, _ := w.signIn(t, false, w.c, w.quiet)
			if n := w.rows(t, sid, w.c.id); n != 0 {
				t.Fatalf("%d delivery rows before the end", n)
			}
			if err := e.end(w, a, sid); err != nil {
				t.Fatal(err)
			}
			if !recordEnded(t, w.pool, sid) {
				t.Fatal("the record is not ended")
			}
			if c, q := w.rows(t, sid, w.c.id), w.rows(t, sid, w.quiet.id); c != 1 || q != 0 {
				t.Errorf("%d delivery rows for c (want 1), %d for quiet (want 0)", c, q)
			}
			exec(t, w.pool, `UPDATE sessions SET deleted_at = now(), last_used_at = now(), version = version + 1 WHERE id = $1::uuid`, sid)
			if n := w.rows(t, sid, w.c.id); n != 1 {
				t.Errorf("a write of the ended record: %d delivery rows for c, want still 1", n)
			}
			until(t, "the relying party is told", func() bool {
				return slices.ContainsFunc(w.rp.got(), func(p rpPost) bool { s, _ := sidOfToken(p.token); return s == sid })
			})
		})
	}
}

// sidOfToken is the sid of a compact JWS, unchecked.
func sidOfToken(tok string) (string, bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	var cl map[string]any
	if err != nil || json.Unmarshal(b, &cl) != nil {
		return "", false
	}
	s, ok := cl["sid"].(string)
	return s, ok
}

// BCL-2 (Lean verdict L5): a session record that has not ended is never removed: the statement is refused (Z0I04) and the record stays; once it
// has ended (and its rows are written) it may go.
func TestALiveSessionRecordIsNeverRemoved(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	_, sid, _ := w.signIn(t, false, w.c)
	exec(t, w.pool, `DELETE FROM token WHERE session_id = $1::uuid`, sid) // its tokens first: the foreign key is not what refuses
	_, err := w.pool.Exec(context.Background(), `DELETE FROM sessions WHERE id = $1::uuid`, sid)
	if code, _ := ruleCode(err); code != ruleSessionKept {
		t.Fatalf("the removal of a live record: %v, want %s", err, ruleSessionKept)
	}
	if n := countWhere(t, w.pool, "sessions", "id = $1::uuid", sid); n != 1 || w.rows(t, sid, w.c.id) != 0 {
		t.Fatalf("the record is gone (%d) or told (%d)", n, w.rows(t, sid, w.c.id))
	}
	exec(t, w.pool, `UPDATE sessions SET deleted_at = now() WHERE id = $1::uuid`, sid)
	exec(t, w.pool, `DELETE FROM sessions WHERE id = $1::uuid`, sid)
	if n := w.rows(t, sid, w.c.id); n != 1 {
		t.Errorf("%d delivery rows for the ended and removed record, want 1", n)
	}
}

// BCL-3 (Logout.logout_once_per_end under concurrency, W6-ISO part 2): a logout racing end_sessions, in both orders, writes exactly one delivery row
// for the listed client with an address and none for the other.
func TestALogoutRacingEndSessionsTellsEachClientOnce(t *testing.T) {
	t.Parallel()
	const mark = `UPDATE users SET sessions_valid_after = now() WHERE id = $1`
	for _, order := range []string{"the end first", "the logout first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			a, sid, _ := w.signIn(t, false, w.c, w.quiet)
			cookie := a.cookies[cookieSession]
			done := make(chan struct{})
			if order == "the end first" {
				end, _ := heldTx(t, w.pool, pgx.Serializable, mark, w.ann)
				var code int
				go func() { defer close(done); code, _ = signOutOf(w.m, cookie) }()
				waitingOn(t, w.pool, done)
				if err := end.Commit(context.Background()); err != nil {
					t.Fatal(err)
				}
				<-done
				if code != http.StatusOK {
					t.Fatalf("the logout: %d", code)
				}
			} else {
				logout, _ := heldTx(t, w.pool, pgx.ReadCommitted, endBrowserSQL, digestOf(cookie))
				var err error
				go func() {
					defer close(done)
					err = w.m.serializable(context.Background(), false, func(tx pgx.Tx) error { _, e := tx.Exec(context.Background(), mark, w.ann); return e })
				}()
				waitingOn(t, w.pool, done)
				if err := logout.Commit(context.Background()); err != nil {
					t.Fatal(err)
				}
				<-done
				if err != nil {
					t.Fatalf("the end: %v", err)
				}
			}
			if c, q := w.rows(t, sid, w.c.id), w.rows(t, sid, w.quiet.id); !recordEnded(t, w.pool, sid) || c != 1 || q != 0 {
				t.Errorf("%d delivery rows for c (want 1), %d for quiet (want 0), record ended %v", c, q, recordEnded(t, w.pool, sid))
			}
		})
	}
}

// BCL-3 (Logout.issued_sid_listed and logout_once_per_end under concurrency): a logout racing the redemption that appends a client. The redemption
// held first: the logout's end waits for the record, reads it again with the client listed, and writes its row. The logout held first (its end
// written): the redemption waits for the record, runs again after 40001, finds it ended and is refused. Never a missing or a doubled row.
func TestALogoutRacingARedemptionTellsTheClientOrRefusesIt(t *testing.T) {
	t.Parallel()
	t.Run("the redemption first", func(t *testing.T) {
		t.Parallel()
		w := newBCL(t)
		a, sid, _ := w.signIn(t, false, w.quiet)
		ctx := context.Background()
		join, err := w.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = join.Rollback(ctx) })
		var live int
		if err := join.QueryRow(ctx, joinSQL, sid, w.c.id, w.m.idle(ctx)).Scan(&live); err != nil || live != 1 {
			t.Fatalf("the append: %d %v", live, err)
		}
		done := make(chan struct{})
		var code int
		go func() { defer close(done); code, _ = signOutOf(w.m, a.cookies[cookieSession]) }()
		waitingOn(t, w.pool, done) // the logout's end of the record waits for the append's
		if err := join.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		<-done
		if code != http.StatusOK {
			t.Fatalf("the logout: %d", code)
		}
		if c := w.rows(t, sid, w.c.id); !recordEnded(t, w.pool, sid) || c != 1 {
			t.Errorf("%d delivery rows for the client the redemption listed, want 1 (record ended %v)", c, recordEnded(t, w.pool, sid))
		}
	})
	t.Run("the logout first", func(t *testing.T) {
		t.Parallel()
		w := newBCL(t)
		a, sid, _ := w.signIn(t, false, w.quiet)
		v, chal := pkce()
		code, _ := a.code(w.c, "ann@example.com", chal, "scope", "openid")
		ctx := context.Background()
		logout, err := w.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = logout.Rollback(ctx) })
		for _, q := range []string{endBrowserSQL, `SET CONSTRAINTS ALL IMMEDIATE`} { // the end of the record written now, not at the commit
			args := []any{digestOf(a.cookies[cookieSession])}
			if !strings.HasPrefix(q, "UPDATE") {
				args = nil
			}
			if _, err := logout.Exec(ctx, q, args...); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan struct{})
		var st int
		var out map[string]any
		go func() { defer close(done); st, out, _ = a.token(exchange(code, v, w.c)) }()
		waitingOn(t, w.pool, done) // the append waits for the logout's end of the record
		if err := logout.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		<-done
		if st != http.StatusBadRequest || out["error"] != "invalid_grant" {
			t.Errorf("the redemption after the logout: %d %v, want 400 invalid_grant", st, out)
		}
		if c, list := w.rows(t, sid, w.c.id), w.clients(t, sid); c != 0 || list != w.quiet.id {
			t.Errorf("%d delivery rows for the refused client, clients %q", c, list)
		}
	})
}

// endedReadsOutbox is a statement of a function body that reads z0_outbox, or writes it otherwise than by a plain insert.
var endedReadsOutbox = regexp.MustCompile(`(?i)(from|join|update|delete\s+from)\s+(public\.)?z0_outbox|on\s+conflict`)

// BCL-4 (Logout.step_reads_no_outbox, RT44): the end's rows are a plain INSERT. A SERIALIZABLE end of a listed session holds no predicate lock on
// z0_outbox, and the trigger's function reads nothing of it (no SELECT, no ON CONFLICT); core's fence (internal/postgres
// TestNoSerializableTransactionReadsTheOutbox) stays as it is.
func TestAnEndWritesItsRowsWithNoReadOfTheOutbox(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	_, sid, _ := w.signIn(t, false, w.c)
	ctx := context.Background()
	tx, err := w.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	if _, err := tx.Exec(ctx, `UPDATE sessions SET deleted_at = now() WHERE id = $1::uuid AND deleted_at IS NULL`, sid); err != nil {
		t.Fatal(err)
	}
	var locks int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation
		WHERE l.pid = pg_backend_pid() AND l.mode = 'SIReadLock' AND c.relname LIKE 'z0_outbox%'`).Scan(&locks); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if locks != 0 {
		t.Errorf("the end holds %d predicate locks on z0_outbox", locks)
	}
	if n := w.rows(t, sid, w.c.id); n != 1 {
		t.Errorf("%d delivery rows, want 1", n)
	}
	var body string
	if err := w.pool.QueryRow(ctx, `SELECT prosrc FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'identity' AND p.proname = 'session_ended'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "INSERT INTO public.z0_outbox") || endedReadsOutbox.MatchString(body) {
		t.Errorf("the trigger's function reads the outbox or is no plain insert:\n%s", body)
	}
}

// rowState is the status and the attempts of the delivery row of session sid for client.
func (w *bclWorld) rowState(t *testing.T, sid, client string) (status string, attempts int) {
	t.Helper()
	if err := w.pool.QueryRow(context.Background(), `SELECT status, attempts FROM z0_outbox WHERE action = 'backchannel_logout' AND record_id = $1::uuid AND tags[1] = $2`,
		sid, client).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	return status, attempts
}

// BCL-5 (Logout.tries_bounded, synthesis A7, matrix OIDC-BCL-2.5 and 2.8): a 200, a 204, a 400, a 404, a 405 or a 410 ends the row after one POST
// (the BCL review's L2 and L-D3: an address that takes no logout token is not posted to ten times); any other answer is a failed try, and a
// client that answers 500 gets exactly the handler's attempts (10) and the row is dead. The runner's back-off and the client's pause after a
// failure (bclPause) are cut short by the test (the due time of a pending row is moved to now and the client's clock a pause on, once its try
// has ended), never the count.
func TestADeliveryEndsOnA200OrA400AndIsDeadAfterItsAttempts(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusOK, http.StatusNoContent, http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusGone} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			w.rp.status.Store(int32(status))
			a, sid, _ := w.signIn(t, false, w.c)
			w.logout(t, a)
			until(t, "the row is delivered", func() bool { s, _ := w.rowState(t, sid, w.c.id); return s == "delivered" })
			if _, n := w.rowState(t, sid, w.c.id); n != 1 || len(w.rp.got()) != 1 {
				t.Errorf("%d attempts and %d posts, want 1 each", n, len(w.rp.got()))
			}
		})
	}
	t.Run("Internal Server Error", func(t *testing.T) {
		t.Parallel()
		w := newBCL(t)
		w.rp.status.Store(http.StatusInternalServerError)
		a, sid, _ := w.signIn(t, false, w.c)
		w.logout(t, a)
		end := time.Now().Add(4 * pgtest.Patience)
		for {
			status, _ := w.rowState(t, sid, w.c.id)
			if status == "dead" {
				break
			}
			if status == "pending" && countWhere(t, w.pool, "z0_outbox", "action = 'backchannel_logout' AND record_id = $1::uuid AND claimed_by IS NULL", sid) == 1 {
				w.later(w.c.id, bclPause) // the try has ended (its failure is stored before its row is retried): the pause is cut short with the back-off
				exec(t, w.pool, `UPDATE z0_outbox SET due_at = now() - interval '1 second' WHERE action = 'backchannel_logout' AND record_id = $1::uuid AND status = 'pending'`, sid)
			}
			if time.Now().After(end) {
				t.Fatalf("the row is %s after %d posts", status, len(w.rp.got()))
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, n := w.rowState(t, sid, w.c.id); n != 10 || len(w.rp.got()) != 10 {
			t.Errorf("%d attempts and %d posts before the row was dead, want 10 each", n, len(w.rp.got()))
		}
	})
}

// logoutEventOf is the delivery event of session sid of ann for client, ended now, as the runner hands it to the module's handler.
func (w *bclWorld) logoutEventOf(sid, client string) z0.Event {
	return z0.Event{ID: newUUID(), Resource: "session", Op: z0.OpDelete, RecordID: sid, Action: logoutAction, Tags: []string{client, w.ann}, At: time.Now()}
}

// later moves the clock of the module's posts to client d on: every instant it keeps of them (the starts in flight, the last failure, the last
// slow instant and its probe's slot) is moved d back, as if d had passed.
func (w *bclWorld) later(client string, d time.Duration) {
	w.m.bclMu.Lock()
	defer w.m.bclMu.Unlock()
	for i, p := range w.m.bclFlight {
		if p.client == client {
			w.m.bclFlight[i].start = p.start.Add(-d)
		}
	}
	if c := w.m.bcl[client]; c != nil {
		for _, at := range []*time.Time{&c.failed, &c.slow, &c.next} {
			if !at.IsZero() { // none stays none
				*at = at.Add(-d)
			}
		}
	}
}

// queue writes n delivery rows for client, of n sessions of ann that ended at the database's now, due at now plus due (an interval): as
// identity.session_ended writes them.
func (w *bclWorld) queue(t *testing.T, client string, n int, due string) {
	t.Helper()
	exec(t, w.pool, `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, actor, created_at, status, attempts, due_at, action, tags)
		SELECT gen_random_uuid(), 'identity', 'session', gen_random_uuid(), 'delete', 1, NULL, now(), 'pending', 0, now() + $4::interval, 'backchannel_logout', ARRAY[$1, $2]
		FROM generate_series(1, $3)`, client, w.ann, n, due)
}

// at points client's backchannel_logout_uri at the path of the relying party.
func (w *bclWorld) at(t *testing.T, client, path string) {
	t.Helper()
	exec(t, w.pool, `UPDATE oauth_clients SET backchannel_logout_uri = $2 WHERE client_id = $1`, client, strings.Replace(w.uri, "/bcl", path, 1))
}

// BCL-6 (Logout.minted_accepted, mint_shape, aud_binds, jti_per_try, id_token_not_logout; controls signed_at_end_expires, same_jti_retry_refused):
// each try signs a NEW logout token with the active key, and it passes the relying party's checks of Back-Channel Logout 2.6: the signature by the
// JWKS, typ logout+jwt, iss, aud the client, iat now, exp two minutes later, a jti that differs at each try, events with the logout member as a
// JSON object, sid and sub, no nonce; posted as a form. An ID token of the provider has no events (an RP never takes it for a logout token). The
// client's address is read at each try (a change is followed; none: no request), and a document's address too, while documents are on.
func TestALogoutTokenIsSignedAtEachTryAndPassesTheRPsChecks_Spec_OIDC_BCL_2_4_2_6(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	_, sid, outs := w.signIn(t, false, w.c)
	ctx := appCtx(w.m)
	for range 2 {
		before := time.Now().Add(-2 * time.Second)
		if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, w.c.id)); err != nil {
			t.Fatal(err)
		}
		if n := len(w.rp.got()); n == 0 {
			t.Fatal("nothing was posted")
		}
		p := w.rp.got()[len(w.rp.got())-1]
		if p.contentType != "application/x-www-form-urlencoded" || p.path != "/bcl" || p.userAgent != "z0-identity-backchannel-logout" { // a User-Agent that names no operator
			t.Errorf("posted as %q to %q by %q", p.contentType, p.path, p.userAgent)
		}
		if !verifiedBy(t, w.m, p.token, "RS256") {
			t.Fatal("the logout token does not verify with the JWKS")
		}
		h, cl := claimsOf(t, p.token)
		iat, exp := int64(cl["iat"].(float64)), int64(cl["exp"].(float64))
		ev, _ := cl["events"].(map[string]any)
		member, isObject := ev[logoutEvent].(map[string]any)
		if h["typ"] != "logout+jwt" || s2(h["kid"]) == "" || cl["iss"] != "https://id.example.com" || cl["aud"] != w.c.id || cl["sub"] != w.ann || cl["sid"] != sid ||
			s2(cl["jti"]) == "" || cl["nonce"] != nil || !isObject || len(member) != 0 || len(ev) != 1 || exp-iat != 120 || iat < before.Unix() || iat > time.Now().Unix()+1 {
			t.Errorf("header %v claims %v", h, cl)
		}
	}
	got := w.rp.got()
	if len(got) != 2 {
		t.Fatalf("%d posts", len(got))
	}
	_, first := claimsOf(t, got[0].token)
	_, second := claimsOf(t, got[1].token)
	if first["jti"] == second["jti"] {
		t.Error("two tries carry one jti")
	}
	// an ID token is no logout token: typ JWT and no events
	h, idc := claimsOf(t, s2(outs[0]["id_token"]))
	if _, has := idc["events"]; has || h["typ"] != "JWT" {
		t.Errorf("an ID token %v %v", h, idc)
	}
	// the address is read at each try
	exec(t, w.pool, `UPDATE oauth_clients SET backchannel_logout_uri = $2 WHERE client_id = $1`, w.c.id, strings.Replace(w.uri, "/bcl", "/moved", 1))
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, w.c.id)); err != nil || w.rp.got()[2].path != "/moved" {
		t.Errorf("after a change of the address: %v %v", err, w.rp.got())
	}
	exec(t, w.pool, `UPDATE oauth_clients SET backchannel_logout_uri = NULL WHERE client_id = $1`, w.c.id)
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, w.c.id)); err != nil || len(w.rp.got()) != 3 {
		t.Errorf("a client with no address: %v, %d posts", err, len(w.rp.got()))
	}
	// a document client: its cached address, while documents are on
	doc := "https://doc.example.com/c.json"
	exec(t, w.pool, `INSERT INTO client_metadata (id, version, created_at, updated_at, url, name, redirect_uris, post_logout_redirect_uris, scopes, fetched_at, expires_at, stale_until, backchannel_logout_uri)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, 'Doc', '[]', '[]', 'openid', now(), now() + interval '1 hour', now() + interval '1 hour', $2)`, doc, w.uri)
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, doc)); err != nil || len(w.rp.got()) != 3 {
		t.Errorf("a document's address with documents off: %v, %d posts", err, len(w.rp.got()))
	}
	w.m.reg.cimd.Default = true
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, doc)); err != nil || len(w.rp.got()) != 4 {
		t.Errorf("a document's address with documents on: %v, %d posts", err, len(w.rp.got()))
	} else if _, cl := claimsOf(t, w.rp.got()[3].token); cl["aud"] != doc {
		t.Errorf("the document client's token: aud %v", cl["aud"])
	}
}

// BCL-7 (Logout.dial_only_public; controls check_then_dial_rebinds, redirect_followed): the post goes through the CIMD fetcher's one client. A name
// that resolves to the loopback, 10/8, 169.254.169.254 or ::1, one that answers public then private, and a client that answers 302 to another
// address: no connection to a private address, nothing followed, and the try fails.
func TestTheLogoutPostNeverReachesAPrivateAddress(t *testing.T) {
	t.Parallel()
	var hits, target atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			target.Add(1)
			return
		}
		hits.Add(1)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	certs := x509.NewCertPool()
	certs.AddCert(srv.Certificate())
	real := newFetcher()
	real.tlsConf = &tls.Config{RootCAs: certs}
	form := url.Values{"logout_token": {"x"}}
	for name, ips := range map[string][]string{"loopback": {"127.0.0.1"}, "ten": {"10.1.2.3"}, "metadata": {"169.254.169.254"}, "v6 loopback": {"::1"}, "mixed": {"93.184.216.34", "127.0.0.1"}} {
		f := *real
		f.lookup = func(context.Context, string) ([]netip.Addr, error) {
			var as []netip.Addr
			for _, s := range ips {
				as = append(as, netip.MustParseAddr(s))
			}
			return as, nil
		}
		f.dialOK = func(a netip.Addr, _ string) bool { return !forbidden(a) } // the test server's port is not 443: the address rule is under test
		if _, err := f.post(t.Context(), "https://rp.example.com:"+port+"/bcl", form); err == nil {
			t.Errorf("%s: posted", name)
		}
	}
	var calls atomic.Int32 // a rebinding name: public at the lookup's check, private at the connect
	f := *real
	f.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	f.dialOK = func(a netip.Addr, _ string) bool { return calls.Add(1) == 1 || !forbidden(a) }
	if _, err := f.post(t.Context(), "https://rp.example.com:"+port+"/bcl", form); err == nil {
		t.Error("a name that changed its answer was posted to")
	}
	if hits.Load() != 0 {
		t.Fatalf("a private address was reached %d times", hits.Load())
	}
	// a client that answers 302: the status is the answer, the redirect is not followed, and the delivery's try fails
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", srv.URL+"/target")
		w.WriteHeader(http.StatusFound)
	}))
	defer redirect.Close()
	_, rport, _ := net.SplitHostPort(redirect.Listener.Addr().String())
	certs.AddCert(redirect.Certificate())
	open := *real
	open.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	open.dialOK = func(netip.Addr, string) bool { return true }
	if st, err := open.post(t.Context(), "https://rp.example.com:"+rport+"/bcl", form); err != nil || st != http.StatusFound || target.Load() != 0 {
		t.Errorf("a 302: %d %v, the target reached %d times", st, err, target.Load())
	}
	w := newBCL(t)
	open.port = rport
	w.m.fetch = &open
	exec(t, w.pool, `UPDATE oauth_clients SET backchannel_logout_uri = $2 WHERE client_id = $1`, w.c.id, "https://rp.example.com:"+rport+"/bcl")
	if err := w.m.collect(appCtx(w.m), nil, w.logoutEventOf(newUUID(), w.c.id)); err == nil || target.Load() != 0 {
		t.Errorf("a delivery answered 302: %v (a failed try, want an error), the target reached %d times", err, target.Load())
	}
}

// BCL-8 (Back-Channel Logout 2.2, the Lean verdict's L4): a backchannel_logout_uri is an absolute https address on port 443 with no fragment, at a
// registration (DCR), in a document (CIMD) and at the API's write (the Hook of oauth_client): http, a fragment, a relative address, another port
// and a user are each refused as invalid_client_metadata; a good one is kept and a registration answers it.
func TestALogoutAddressIsHTTPSOn443WithNoFragment_Spec_OIDC_BCL_2_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	hook := OAuthClient{}.Hook()
	admin := func(v string) error {
		return hook(context.Background(), z0.Request{Op: z0.OpCreate, Kind: z0.KindPerson, Actor: "a"}, map[string]any{"redirect_uris": []any{cb}, "token_endpoint_auth_method": authNone,
			"pkce_required": true, "trusted": false, "kind_ceiling": "agent", "signup": modeClosed, "backchannel_logout_uri": v})
	}
	meta := func(v any, cimd bool) *metaError {
		_, err := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "client_name": "RP", "backchannel_logout_uri": v}, cimd)
		return err
	}
	for _, bad := range []string{"http://rp.example/logout", "https://rp.example/logout#f", "/logout", "rp.example/logout", "https://rp.example:8443/logout",
		"https://u@rp.example/logout", "https:///logout", "HTTPS://rp.example/logout", "https://rp.example/a b"} {
		var fe z0.FieldError
		if err := admin(bad); !errors.As(err, &fe) || fe.Field != "/backchannel_logout_uri" || fe.Code != "invalid_client_metadata" {
			t.Errorf("the API's write of %q: %v", bad, err)
		}
		for _, cimd := range []bool{false, true} {
			if err := meta(bad, cimd); err == nil || err.code != "invalid_client_metadata" {
				t.Errorf("%q (document %v): %v", bad, cimd, err)
			}
		}
	}
	if err := meta(true, false); err == nil || err.code != "invalid_client_metadata" {
		t.Errorf("a uri that is no string: %v", err)
	}
	if _, err := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "backchannel_logout_session_required": "yes"}, false); err == nil {
		t.Error("a backchannel_logout_session_required that is no boolean")
	}
	for _, good := range []string{"https://rp.example/logout", "https://rp.example:443/logout?x=1"} {
		if err := admin(good); err != nil {
			t.Errorf("the API's write of %q: %v", good, err)
		}
		if err := meta(good, false); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	m.SetRegistration(true, 10, 100)
	registrationOpen(m)
	w := formThroughJSON(m, `{"redirect_uris":["`+cb+`"],"backchannel_logout_uri":"https://rp.example/logout","backchannel_logout_session_required":true}`)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusCreated || out["backchannel_logout_uri"] != "https://rp.example/logout" || out["backchannel_logout_session_required"] != true {
		t.Fatalf("a registration: %d %s", w.Code, w.Body)
	}
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND backchannel_logout_uri = 'https://rp.example/logout' AND backchannel_logout_session_required", out["client_id"]); n != 1 {
		t.Errorf("the registered client keeps its address (%d)", n)
	}
	if w := formThroughJSON(m, `{"redirect_uris":["`+cb+`"],"backchannel_logout_uri":"https://rp.example:8443/logout"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_client_metadata") {
		t.Errorf("a registration on another port: %d %s", w.Code, w.Body)
	}
}

// formThroughJSON posts a registration to the assembled app.
func formThroughJSON(m *Module, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", registerPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	served(m).ServeHTTP(w, req)
	return w
}

// The BCL review's M1 and its delta's property 2: a client whose address never answers delays another client's logout by at most bclSlow +
// fetchTimeout (and an idle runner's poll), whatever the number of its rows ahead. Twice bclRunners rows of c, whose address holds every post
// until the time limit of a try (fetchTimeout, 5 s), are due a second before one row of quiet, whose address answers at once (with one runner,
// 53488d9f, quiet waited 5 s for each row of c ahead of it). c is posted to only by the runners that claim its rows within bclSlow of its first
// post, at most bclRunners, each for at most fetchTimeout; a row claimed later waits for a slot of the slow lane (z0.RetryAt), then for the pause
// after c failed, their attempts given back: every row of c ends at one attempt for each post its address got, none at more, and waits for the
// end of the pause.
func TestASlowClientDelaysNoOtherClientsLogout(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	w.at(t, w.c.id, "/hold")
	w.at(t, w.quiet.id, "/bcl")
	served(w.m) // the app runs: the handler's runners
	const ahead = 2 * bclRunners
	w.queue(t, w.c.id, ahead, "-1 second")
	start := time.Now()
	w.queue(t, w.quiet.id, 1, "0 seconds")
	until(t, "quiet is told", func() bool { return len(w.rp.got()) > 0 })
	took := time.Since(start)
	t.Logf("quiet was told %s after its end, behind %d rows of a client that never answers (%d posts to it)", took.Round(time.Millisecond), ahead, w.rp.held.Load())
	if bound := bclSlow + fetchTimeout + time.Second; took >= bound+time.Second { // an idle runner polls each second; one more for the claims on a loaded machine
		t.Errorf("quiet was told %s after its end, behind c's held posts (bound %s)", took, bound)
	}
	until(t, "every row of c waits for the end of c's pause", func() bool {
		return countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND status = 'pending' AND due_at > now() + interval '30 seconds'", w.c.id) == ahead
	})
	held := int(w.rp.held.Load())
	if held < 1 || held > bclRunners {
		t.Errorf("c's address got %d posts, want 1 to %d: the runners that claimed its rows before it turned slow", held, bclRunners)
	}
	if one, more := countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND attempts = 1", w.c.id), countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND attempts > 1", w.c.id); one != held || more != 0 {
		t.Errorf("%d rows of c at one attempt (want %d, one per post) and %d at more: a wait spent an attempt", one, held, more)
	}
}

// The BCL review's delta, property 1 (H-D1, probe Y2): a client that answers fast is posted to by every runner that claims its rows, once per
// row and with no wait between: sixty rows of c, whose address answers each post at /lag (200 ms), drain in about a second (bound 5 s, against
// the 12 s one post at a time would take), with one post per row and two updates of each outbox row (its claim and its end; 110fc766 took 120 s
// for 24 of them, at 38.8 updates a row). revision counts the updates of a row.
func TestAFastClientDrainsAtItsOwnPace(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	w.at(t, w.c.id, "/lag")
	served(w.m)
	const n = 60
	start := time.Now()
	w.queue(t, w.c.id, n, "0 seconds")
	until(t, "every row is delivered", func() bool {
		return countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND status = 'delivered'", w.c.id) == n
	})
	took := time.Since(start)
	var updates float64
	if err := w.pool.QueryRow(context.Background(), `SELECT avg(revision - 1)::float8 FROM z0_outbox WHERE tags[1] = $1`, w.c.id).Scan(&updates); err != nil {
		t.Fatal(err)
	}
	posts := len(w.rp.got())
	t.Logf("%d rows: %d posts in %s, %.2f outbox updates a row, at most %d posts at once", n, posts, took.Round(time.Millisecond), updates, w.rp.lagMost.Load())
	if posts != n || took >= 5*time.Second || updates > 2.5 {
		t.Errorf("%d posts (want %d) in %s (bound 5 s), %.2f updates a row (bound 2.5)", posts, n, took, updates)
	}
}

// The BCL review's H-D7 (probes Y3 and Y5): a client that answers each post in 1.2 s (slow, but healthy) is posted to by the runners that claim
// its rows in its first second, then in the slow lane, beside its own posts: bclRunners/2 at once, its rows turned away waiting for the lane's
// slots, one by one, their attempts given back. Twenty rows drain within the first two rounds of posts; a hundred at the lane's pace, about
// 8 posts every 1.2 s, in 18 to 26 s (bound 40 s; one post at a time, the reviewer's design, takes about 120 s; c1431cb8 posted 46 in 150 s at
// 83 updates a row): one post and one attempt per row, and about 4 outbox updates a row on average (2 for a row posted at its first claim, 4
// for one that waited for a slot once; a row claimed a poll after its slot starts its post late, so the slots run a little ahead of the posts
// and a few rows wait twice: bound 4.5).
func TestASlowButHealthyClientDrainsAtTheSlowLanesPace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		n     int
		bound time.Duration
	}{{20, 10 * time.Second}, {100, 40 * time.Second}} {
		t.Run(strconv.Itoa(tc.n), func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			w.at(t, w.c.id, "/slowish")
			served(w.m)
			start := time.Now()
			w.queue(t, w.c.id, tc.n, "0 seconds")
			var lane, samples float64 // the posts in flight while the backlog lasts, past the first round (the review's L-D9)
			until(t, "every row is delivered", func() bool {
				done := countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND status = 'delivered'", w.c.id)
				if done >= 2*bclRunners && done < tc.n-bclRunners {
					lane, samples = lane+float64(w.rp.lagging.Load()), samples+1
				}
				return done == tc.n
			})
			took := time.Since(start)
			var updates float64
			var most int
			if err := w.pool.QueryRow(context.Background(), `SELECT avg(revision - 1)::float8, max(revision - 1) FROM z0_outbox WHERE tags[1] = $1`, w.c.id).Scan(&updates, &most); err != nil {
				t.Fatal(err)
			}
			posts, more := len(w.rp.got()), countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND attempts <> 1", w.c.id)
			t.Logf("%d rows: %d posts in %s, %.2f outbox updates a row (at most %d), at most %d posts at once, %.2f on average under the backlog (%v samples)",
				tc.n, posts, took.Round(time.Millisecond), updates, most, w.rp.lagMost.Load(), lane/max(samples, 1), samples)
			if posts != tc.n || more != 0 || took >= tc.bound || updates > 4.5 {
				t.Errorf("%d posts (want %d), %d rows not at one attempt, in %s (bound %s), %.2f updates a row (bound 4.5)", posts, tc.n, more, took, tc.bound, updates)
			}
		})
	}
}

// The BCL review's M-D5: slow clients together hold at most half of an instance's runners. Twenty client ids whose address answers each post
// in 4.9 s (/slow: never a failure, so never a pause) are first told one logout each (each new one holds the runners that claimed its rows in
// its first second), so that every one is known slow. Then each has six rows due: the posts to them in flight reach bclRunners/2 and never more,
// and a row of quiet (whose address answers at once) and a notice of the handler (the clean-up after an end_sessions), due behind that
// backlog, are each done within bclSlow and an idle runner's poll (1 s) of their due time; with no cap the twenty would hold all sixteen
// runners, and quiet would wait for one, up to 4.9 s.
func TestSlowClientsLeaveHalfTheRunners(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	w.at(t, w.quiet.id, "/bcl")
	slow := make([]string, 20)
	for i := range slow {
		slow[i] = oidcClient(t, w.pool, nil).id
		w.at(t, slow[i], "/slow")
		w.queue(t, slow[i], 1, "0 seconds")
	}
	served(w.m)
	start := time.Now()
	until(t, "every slow client is known slow, with no post in flight", func() bool { return w.knownSlow(slow) })
	known, burst := time.Since(start), w.rp.lagMost.Swap(0)
	const rows = 6
	for _, c := range slow {
		w.queue(t, c, rows, "0 seconds")
	}
	until(t, "half the runners post to the slow clients", func() bool { return w.rp.lagging.Load() >= bclRunners/2 })
	answered := len(w.rp.got())
	ctx := context.Background()
	var quietAt, noticeAt time.Time
	exec(t, w.pool, `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at, action)
		VALUES (gen_random_uuid(), 'identity', 'user', $1::uuid, 'patch', 1, now(), 'pending', 0, now(), 'end_sessions')`, w.ann)
	w.queue(t, w.quiet.id, 1, "0 seconds")
	due := time.Now()
	until(t, "quiet is told and the notice is done", func() bool {
		if quietAt.IsZero() && slices.ContainsFunc(w.rp.got(), func(p rpPost) bool { return p.path == "/bcl" }) {
			quietAt = time.Now()
		}
		if noticeAt.IsZero() && countWhere(t, w.pool, "z0_outbox", "action = 'end_sessions' AND status = 'delivered'") == 1 {
			noticeAt = time.Now()
		}
		return !quietAt.IsZero() && !noticeAt.IsZero()
	})
	until(t, "three rounds of the slow clients' posts are answered", func() bool { return len(w.rp.got()) >= answered+3*bclRunners/2 })
	var waited float64
	if err := w.pool.QueryRow(ctx, `SELECT avg(revision - 1)::float8 FROM z0_outbox WHERE tags[1] = ANY($1) AND status = 'delivered'`, slow).Scan(&waited); err != nil {
		t.Fatal(err)
	}
	most, more := w.rp.lagMost.Load(), countWhere(t, w.pool, "z0_outbox", "tags[1] = ANY($1) AND attempts > 1", slow)
	t.Logf("%d slow clients known slow after %s (their first posts at most %d at once); with %d rows of them due: quiet told after %s, the notice done after %s; %d posts to them in %s, at most %d at once; %.2f outbox updates a delivered row",
		len(slow), known.Round(time.Millisecond), burst, len(slow)*rows, quietAt.Sub(due).Round(time.Millisecond), noticeAt.Sub(due).Round(time.Millisecond),
		len(w.rp.got())-answered-1, time.Since(due).Round(time.Millisecond), most, waited)
	if bound := bclSlow + time.Second + time.Second; quietAt.Sub(due) >= bound || noticeAt.Sub(due) >= bound { // one more for the claims on a loaded machine
		t.Errorf("quiet told after %s, the notice done after %s (bound %s)", quietAt.Sub(due), noticeAt.Sub(due), bound)
	}
	if most != bclRunners/2 {
		t.Errorf("at most %d posts to the slow clients at once, want %d: half the runners", most, bclRunners/2)
	}
	if more != 0 {
		t.Errorf("%d rows of the slow clients past one attempt: a wait spent an attempt", more)
	}
}

// knownSlow says every client of cs is known slow or failing, with no post in flight.
func (w *bclWorld) knownSlow(cs []string) bool {
	w.m.bclMu.Lock()
	defer w.m.bclMu.Unlock()
	for _, c := range cs {
		if e := w.m.bcl[c]; e == nil || e.slow.IsZero() && e.failed.IsZero() {
			return false
		}
	}
	return len(w.m.bclFlight) == 0
}

// The BCL review's M-D8 (probe Y7): a client's wait in the slow lane does not grow with the backlog of the other clients. Twenty client ids whose
// address answers in 4.9 s (/slow), each known slow, have backlog rows each due; quiet (/blip) answers in 200 ms, but its first post took 1.5 s,
// so it is known slow. Once every row of the backlog has waited once, one row of quiet at a time is due, six times, for a backlog of 30 rows
// each and of 150: the slow posts run in rounds (places free together, and are taken together), so a row of quiet is told at the next round's
// end, which its row, due again a step after each claim, meets before the rows given later slots: the median within a round (fetchTimeout and
// a poll), the longest within three, whatever the backlog (bb6a89f5 had one cursor for every client, which 600 such rows pushed 5 minutes
// ahead: a row of quiet was not told within 300 s). The slow clients hold at most half the runners, and about that many on average while
// their rows wait (L-D9: with one cursor the lane ran one short, 7); no wait spends an attempt.
func TestABrieflySlowClientWaitsBehindNoOtherClientsBacklog(t *testing.T) {
	t.Parallel()
	for _, backlog := range []int{30, 150} {
		t.Run(strconv.Itoa(backlog), func(t *testing.T) {
			t.Parallel()
			w := newBCL(t)
			w.at(t, w.quiet.id, "/blip")
			slow := make([]string, 20)
			for i := range slow {
				slow[i] = oidcClient(t, w.pool, nil).id
				w.at(t, slow[i], "/slow")
				w.queue(t, slow[i], 1, "0 seconds")
			}
			served(w.m)
			until(t, "every slow client is known slow, with no post in flight", func() bool { return w.knownSlow(slow) })
			w.rp.lagMost.Store(0) // the first posts, before the ids were known, are the named residual of a new client
			for _, c := range slow {
				w.queue(t, c, backlog, "0 seconds")
			}
			told := func() int {
				return len(slices.DeleteFunc(w.rp.got(), func(p rpPost) bool { return p.path != "/blip" }))
			}
			w.queue(t, w.quiet.id, 1, "0 seconds") // the blip: quiet is not known yet, so it is posted at once, and is known slow after
			until(t, "the blip is answered and every row of the backlog has waited once", func() bool {
				return told() == 1 && countWhere(t, w.pool, "z0_outbox", "tags[1] = ANY($1) AND revision = 1", slow) == 0
			})
			var lane, samples float64
			var waits []time.Duration
			sample := func() {
				lane, samples = lane+float64(w.rp.lagging.Load()), samples+1
				time.Sleep(20 * time.Millisecond)
			}
			for try := range 6 {
				w.m.bclMu.Lock()
				e := w.m.bcl[w.quiet.id]
				known := e != nil && time.Now().Before(e.slow.Add(bclPause))
				w.m.bclMu.Unlock()
				in, before := w.rp.lagging.Load(), told()
				start := time.Now()
				w.queue(t, w.quiet.id, 1, "0 seconds")
				for told() == before && time.Since(start) < 20*time.Second {
					sample()
				}
				took := time.Since(start)
				for end := time.Now().Add(time.Second); time.Now().Before(end); { // a second between the rows
					sample()
				}
				t.Logf("try %d: quiet known slow %v, %d slow posts in flight at its row: told after %s", try, known, in, took.Round(time.Millisecond))
				if try == 0 && !known {
					t.Fatal("quiet is not known slow: its row never meets the slow lane")
				}
				waits = append(waits, took)
			}
			slices.Sort(waits)
			most, more := w.rp.lagMost.Load(), countWhere(t, w.pool, "z0_outbox", "tags[1] = ANY($1) AND attempts > 1", slow)
			t.Logf("backlog %d rows each: quiet told after %v; at most %d slow posts at once, %.2f on average over the tries", backlog, waits, most, lane/max(samples, 1))
			if median, longest := waits[len(waits)/2], waits[len(waits)-1]; median >= fetchTimeout+time.Second || longest >= 3*fetchTimeout {
				t.Errorf("quiet told after %v behind the others' backlog of %d rows each: the median %s (bound a round of the slow posts, %s), the longest %s (bound three rounds, %s)",
					waits, backlog, median, fetchTimeout+time.Second, longest, 3*fetchTimeout)
			}
			if most > bclRunners/2 || more != 0 {
				t.Errorf("at most %d posts to the slow clients at once (want at most %d), %d of their rows past one attempt", most, bclRunners/2, more)
			}
		})
	}
}

// The BCL review's delta, property 3 (M-D2): a failing client loses no logout while its row lives. Its first row's post answers 500; its three
// rows written after that wait for the end of the pause (z0.RetryAt), with no post and no attempt spent, and the first's retry waits too, its one
// attempt kept. Once the pause has passed (the module's clock moved a pause on, the due times moved to now) each row is posted once more and
// delivered: three at one attempt, the first at two.
func TestAPausedClientsRowsKeepTheirAttempts(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	served(w.m)
	w.rp.fails.Store(1)
	w.queue(t, w.c.id, 1, "0 seconds")
	until(t, "the first post fails", func() bool {
		return countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND last_error IS NOT NULL", w.c.id) == 1
	})
	w.queue(t, w.c.id, 3, "0 seconds")
	until(t, "every row waits for the end of the pause", func() bool {
		return countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND status = 'pending' AND due_at > now() + interval '30 seconds'", w.c.id) == 4
	})
	if n, zero := len(w.rp.got()), countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND attempts = 0", w.c.id); n != 1 || zero != 3 {
		t.Errorf("during the pause: %d posts (want the first only), %d rows at no attempt (want 3)", n, zero)
	}
	w.later(w.c.id, bclPause)
	exec(t, w.pool, `UPDATE z0_outbox SET due_at = now() WHERE tags[1] = $1 AND status = 'pending'`, w.c.id)
	until(t, "every row is delivered", func() bool {
		return countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND status = 'delivered'", w.c.id) == 4
	})
	if n, one, two := len(w.rp.got()), countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND attempts = 1", w.c.id),
		countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND attempts = 2", w.c.id); n != 5 || one != 3 || two != 1 {
		t.Errorf("after the pause: %d posts (want 5: the failed one, then one for each row), %d rows at one attempt (want 3), %d at two (want 1)", n, one, two)
	}
}

// The BCL review's delta, property 3: a row's life is bounded by time (bclLife from the end it tells of), not only by its attempts, so the rows of
// a client paused for ever end. A row older than bclLife ends with no request; a younger one is posted. Through the runner, the row's created_at is
// the event's At.
func TestALogoutRowPastItsLifeEndsWithNoRequest(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	ctx := appCtx(w.m)
	old := w.logoutEventOf(newUUID(), w.c.id)
	old.At = time.Now().Add(-bclLife)
	if err := w.m.collect(ctx, nil, old); err != nil || len(w.rp.got()) != 0 {
		t.Errorf("a row of bclLife ago: %v, %d posts, want none", err, len(w.rp.got()))
	}
	young := w.logoutEventOf(newUUID(), w.c.id)
	young.At = time.Now().Add(-bclLife + time.Minute)
	if err := w.m.collect(ctx, nil, young); err != nil || len(w.rp.got()) != 1 {
		t.Errorf("a row a minute short of bclLife: %v, %d posts, want one", err, len(w.rp.got()))
	}
	w.queue(t, w.c.id, 1, "1 hour") // not due before it is old
	exec(t, w.pool, `UPDATE z0_outbox SET created_at = now() - interval '6 hours 1 minute', due_at = now() WHERE tags[1] = $1`, w.c.id)
	until(t, "the old row ends", func() bool {
		return countWhere(t, w.pool, "z0_outbox", "tags[1] = $1 AND status = 'delivered'", w.c.id) == 1
	})
	if n := len(w.rp.got()); n != 1 {
		t.Errorf("%d posts, want the young row's only", n)
	}
}

// clockedAdmission is a module with no app whose admission of logout posts (bclAdmit) a test drives at t0 plus a duration: admits says a row of a
// client is posted, waits that it waits until the instant given, and kept that the client has an entry.
func clockedAdmission(t *testing.T) (m *Module, at func(time.Duration) time.Time, admits func(string, time.Duration) bool, waits func(string, time.Duration, time.Duration), kept func(string) bool) {
	m = &Module{}
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	at = func(d time.Duration) time.Time { return t0.Add(d) }
	admits = func(client string, d time.Duration) bool {
		t.Helper()
		_, ok := m.bclAdmit(client, at(d))
		return ok
	}
	waits = func(client string, d, until time.Duration) {
		t.Helper()
		if wait, ok := m.bclAdmit(client, at(d)); ok || !wait.Equal(at(until)) {
			t.Errorf("a row of %s at %s: posted %v, waits until %s, want until %s", client, d, ok, wait.Sub(t0), until)
		}
	}
	kept = func(client string) bool { _, ok := m.bcl[client]; return ok }
	return m, at, admits, waits, kept
}

// The admission of a post (bclAdmit and bclEnd, the module's clock driven by the test; the BCL review's H-D1 and H-D7): no client waits for its
// own posts in flight, fast or slow, and a post to a client that is slow (a post in flight for bclSlow, or one that took that long) counts in
// the slow lane; a post's length, within bclSlow and fetchTimeout, is the client's estimate. After a failure the rows wait for the end of the
// pause, then for one probe at a time (until it turns slow, then until its time limit) until a post is answered. A try that ended before its
// post says nothing of the client, and the hourly Prune drops only the entries that hold nothing.
func TestTheAdmissionOfALogoutPost(t *testing.T) {
	t.Parallel()
	m, at, admits, waits, kept := clockedAdmission(t)
	ms := time.Millisecond
	starts := []time.Duration{0, 100 * ms, 900 * ms, bclSlow, 1500 * ms}
	for _, d := range starts { // beside its posts in flight, the oldest past bclSlow too
		if !admits("c", d) {
			t.Errorf("a row of c at %s waits for its own posts", d)
		}
	}
	if held := m.bclFlight[len(m.bclFlight)-1].held; !held || m.bclFlight[0].held {
		t.Errorf("a post to c while its oldest is in flight for bclSlow counts in the slow lane %v, its first post %v", held, m.bclFlight[0].held)
	}
	m.bclEnd("c", at(0), at(1200*ms), true, false) // answered in 1.2 s: slow, its estimate 1.2 s
	if e := m.bcl["c"]; e == nil || !e.slow.Equal(at(1200*ms)) || e.est != 1200*ms {
		t.Fatalf("after a post of 1.2 s: %+v", e)
	}
	if !admits("c", 1300*ms) { // slow within bclPause, with posts in flight
		t.Error("a row of a slow client waits for its own posts")
	}
	for _, d := range append(starts[1:], 1300*ms) {
		m.bclEnd("c", at(d), at(d+200*ms), true, false)
	}
	if e := m.bcl["c"]; len(m.bclFlight) != 0 || e == nil || e.est != bclSlow || !e.slow.Equal(at(1200*ms)) {
		t.Errorf("after posts of 200 ms: %d in flight, %+v (the estimate at its floor bclSlow, slow still at 1.2 s)", len(m.bclFlight), e)
	}
	if !admits("down", 0) {
		t.Fatal("a first row waits")
	}
	m.bclEnd("down", at(0), at(5*time.Second), true, true) // failed at its time limit
	if e := m.bcl["down"]; e.est != fetchTimeout {
		t.Errorf("a failed post of 5 s: the estimate %s", e.est)
	}
	waits("down", 6*time.Second, 5*time.Second+bclPause) // the pause
	probe := 5*time.Second + bclPause
	if !admits("down", probe) {
		t.Error("the probe at the end of the pause waits")
	}
	waits("down", probe+10*ms, probe+bclSlow)        // one probe at a time: until it turns slow
	waits("down", probe+bclSlow, probe+fetchTimeout) // then until its time limit
	m.bclEnd("down", at(probe), at(probe+100*ms), true, false)
	if kept("down") {
		t.Error("an answered probe leaves the client's entry")
	}
	if !admits("mine", 0) {
		t.Fatal("a first row waits")
	}
	m.bclEnd("mine", at(0), at(10*time.Second), false, false) // ended before its post
	if kept("mine") {
		t.Error("a try that ended before its post leaves an entry")
	}
	admits("old", 0)
	m.bclEnd("old", at(0), at(ms), true, true)
	admits("new", 0)
	m.bclEnd("new", at(0), at(time.Hour), true, true)
	admits("busy", 0)
	m.bclEnd("busy", at(0), at(ms), true, true)
	admits("busy", time.Hour) // its probe in flight
	m.forgetLogoutClients(at(time.Hour + time.Second))
	if kept("old") || !kept("new") || !kept("busy") {
		t.Errorf("after the Prune: a failure older than the pause kept %v, one within it kept %v, one with its probe in flight kept %v", kept("old"), kept("new"), kept("busy"))
	}
}

// The BCL review's M-D5 and H-D7, the slow lane: the slow or failing clients together get a new post only while fewer than bclRunners/2 posts to
// them are in flight (a post admitted to such a client, or any post in flight for bclSlow or more). At that count a row of one waits for a slot
// of the lane, its own row too while its post is in flight. Each client has its own slots (M-D8), and its step is its post length over
// bclRunners/2 (for a client of no known length, twice its post's age so far): a row of a client with no other row waiting is tried again a
// step later, whatever another client's backlog; a row of a client whose rows wait comes after its last, from the instant the lane is expected
// to have a place (a post's end is its start plus its client's last post length), by its step times half the clients waiting (at least once),
// so its rows come due one by one, never at one instant. A client turned away is slow from that instant, never from a slot ahead. An answer
// keeps a client's last slot, a failure forgets it. A new client, and so a fast one, is posted to whatever the count; the rows of a failing
// client share one slot, its probe's, when the lane is expected to have a place, and it stays failing; a client slow only by its post in
// flight gets an entry. The end of a post frees its place.
func TestTheSlowClientsShareHalfTheRunners(t *testing.T) {
	t.Parallel()
	m, at, admits, waits, kept := clockedAdmission(t)
	ms := time.Millisecond
	slow := func(i int) string { return "slow" + string(rune('a'+i)) }
	const half = bclRunners / 2
	for i := range half + 2 { // known slow at t0: a post that took 2 s, their estimate
		m.bclAdmit(slow(i), at(-2*time.Second))
		m.bclEnd(slow(i), at(-2*time.Second), at(0), true, false)
	}
	m.bclAdmit("down", at(-bclPause-2*time.Second))
	m.bclEnd("down", at(-bclPause-2*time.Second), at(-bclPause), true, true) // failed a pause before t0, after 2 s
	for i := range half {
		if !admits(slow(i), ms) {
			t.Fatalf("%s with %d posts of slow clients in flight waits", slow(i), i)
		}
	}
	const step = 2 * time.Second / half      // a post of 2 s over the lane's half of the runners: 250 ms
	first := 2*time.Second + ms              // half in flight: the lane's first place is when the first ends, 1 ms + 2 s
	waits(slow(half), bclSlow, bclSlow+step) // half in flight, and no other row of it waits: a step later
	if e := m.bcl[slow(half)]; !e.slow.Equal(at(bclSlow)) || !e.next.Equal(at(bclSlow+step)) {
		t.Errorf("a client turned away: slow at %s (want at its turning away, never a slot ahead), its last slot %s (want %s)", e.slow.Sub(at(0)), e.next.Sub(at(0)), bclSlow+step)
	}
	m.bclEnd(slow(half-1), at(ms), at(1100*ms), true, false) // a place frees
	if !admits(slow(half), 1200*ms) {
		t.Fatalf("%s with %d posts of slow clients in flight waits", slow(half), half-1)
	}
	waits(slow(half), 1300*ms, 1300*ms+step) // its last slot is past: no other row of it waits
	for i := range 40 {                      // a backlog of a client whose post is in flight, alone in waiting: from the lane's first place, one by one a step apart, not that post's end
		waits(slow(half), 1300*ms, first+time.Duration(i)*step)
	}
	waits(slow(half+1), 1400*ms, 1400*ms+step) // another client's row: a step later, not behind that backlog (M-D8)
	waits(slow(half+1), 1450*ms, first)        // its next row: after its first, from the lane's first place (two clients waiting: once the step)
	if !admits("quiet", 1500*ms) {             // a new client beside a full lane
		t.Error("a new client waits for the slow clients")
	}
	m.bclEnd("quiet", at(1500*ms), at(1550*ms), true, false)
	waits("down", 1600*ms, first)            // a failing client after its pause: one slot, its probe's
	waits("down", 1700*ms, first)            // its other rows share it
	waits(slow(half+1), 1800*ms, first+step) // three clients waiting: once the step after its last
	if e := m.bcl["down"]; !e.slow.IsZero() || !e.failed.Equal(at(-bclPause)) {
		t.Errorf("a failed client turned away: %+v, want failed a pause before t0 and never slow", *e)
	}
	m.bclEnd(slow(0), at(ms), at(first), true, false) // a place frees
	probe := first
	if !admits("down", probe) {
		t.Error("the probe at its slot waits with a place free")
	}
	waits("down", probe+10*ms, probe+bclSlow) // its other rows wait for the probe
	if !admits("x", 1810*ms) {                // a new client
		t.Fatal("a new client waits")
	}
	waits(slow(half+1), 2800*ms, 2800*ms+step) // its last slot is past: a step later
	waits("x", 2820*ms, 2820*ms+2020*ms/half)  // x's post in flight for bclSlow: slow, of no known length (twice its age, 2.02 s)
	if e := m.bcl["x"]; !kept("x") || !e.slow.Equal(at(2820*ms)) || !e.next.Equal(at(2820*ms+2020*ms/half)) {
		t.Errorf("a client slow by its post in flight: entry %v, %+v, want slow from now and its slot kept", kept("x"), e)
	}
	m.bclEnd(slow(half), at(1200*ms), at(3200*ms), true, false)  // an answer keeps the slots its rows were given
	m.bclEnd(slow(half+1), at(2900*ms), at(3000*ms), true, true) // a failure forgets them: the probe's slot is chosen after the pause
	if a, b := m.bcl[slow(half)], m.bcl[slow(half+1)]; !a.next.Equal(at(first+39*step)) || !b.next.IsZero() {
		t.Errorf("the last slot after an answer %s (want %s), after a failure %s (want none)", a.next.Sub(at(0)), first+39*step, b.next.Sub(at(0)))
	}
	// the waiting clients share the lane: a row of a client whose rows wait comes after them by the step times half the clients waiting
	m, at, admits, waits, _ = clockedAdmission(t)
	for _, c := range []string{"k0", "k1", "k2", "k3", "k4", "k5", "k6", "k7", "a", "b", "c", "d"} {
		m.bclAdmit(c, at(-2*time.Second))
		m.bclEnd(c, at(-2*time.Second), at(0), true, false)
	}
	for i := range half {
		admits("k"+strconv.Itoa(i), 0)
	}
	waits("a", 100*ms, 100*ms+step)   // no other row of it waits: a step later
	waits("a", 100*ms, 2*time.Second) // alone in waiting: the lane's first place
	for _, c := range []string{"b", "c", "d"} {
		waits(c, 100*ms, 100*ms+step) // each client's first row: a step later, whatever a's rows
	}
	waits("a", 100*ms, 2*time.Second+2*step) // four clients waiting: twice the step after its last
	// more than bclRunners/2 in flight (a new client's post turned slow beside a full lane): the lane has a place once all but half - 1 have
	// ended, so the first slot is the second end expected, not the first
	m, at, admits, waits, _ = clockedAdmission(t)
	for i := range half + 1 {
		m.bclAdmit("k"+strconv.Itoa(i), at(-2*time.Second))
		m.bclEnd("k"+strconv.Itoa(i), at(-2*time.Second), at(0), true, false)
	}
	if !admits("u", 0) {
		t.Fatal("a new client waits")
	}
	for i := range half {
		if !admits("k"+strconv.Itoa(i), time.Duration(i+1)*100*ms) {
			t.Fatalf("k%d with %d posts of slow clients in flight waits", i, i)
		}
	}
	waits("k"+strconv.Itoa(half), bclSlow, bclSlow+step) // no other row of it waits: a step later
	waits("k"+strconv.Itoa(half), bclSlow, 2100*ms)      // its next row: u's post is expected to end at 2 s (twice its age), k0's at 100 ms + 2 s: the second
}

// The BCL review's M1, the pause: a post to a client that failed (an answer that ends nothing, a time limit, a refused address) leaves the client
// sent nothing for bclPause: its next row waits for the end of the pause (z0.RetryAt: no request, no attempt); another client is not paused. Once
// the pause has passed the client is posted to again, and an answer forgets the failure.
func TestAFailingClientIsSentNothingForAMinute(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	w.rp.fails.Store(1)
	_, sid, _ := w.signIn(t, false, w.c, w.quiet)
	w.at(t, w.quiet.id, "/bcl")
	ctx := appCtx(w.m)
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, w.c.id)); err == nil || len(w.rp.got()) != 1 {
		t.Fatalf("a 500: %v, %d posts", err, len(w.rp.got()))
	}
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, w.c.id)); err == nil || !strings.Contains(err.Error(), "called again at") || len(w.rp.got()) != 1 {
		t.Errorf("a row of c within the pause: %v, %d posts, want a wait with no request", err, len(w.rp.got()))
	}
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, w.quiet.id)); err != nil || len(w.rp.got()) != 2 {
		t.Errorf("another client during c's pause: %v, %d posts", err, len(w.rp.got()))
	}
	w.later(w.c.id, bclPause)
	if err := w.m.collect(ctx, nil, w.logoutEventOf(sid, w.c.id)); err != nil || len(w.rp.got()) != 3 {
		t.Errorf("a row of c after the pause: %v, %d posts", err, len(w.rp.got()))
	}
	w.m.bclMu.Lock()
	_, kept := w.m.bcl[w.c.id]
	w.m.bclMu.Unlock()
	if kept {
		t.Error("an answer keeps the failure")
	}
}

// The BCL review's L1: an empty backchannel_logout_uri (the empty string rather than NULL: the API's write and a document can store one) is no address, for a
// registered client and for a document client: an end writes no delivery row for it, as for none.
func TestAnEmptyLogoutAddressWritesNoRow(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	empty := oidcClient(t, w.pool, nil)
	exec(t, w.pool, `UPDATE oauth_clients SET backchannel_logout_uri = '' WHERE client_id = $1`, empty.id)
	doc := "https://doc.example.com/empty.json"
	exec(t, w.pool, `INSERT INTO client_metadata (id, version, created_at, updated_at, url, name, redirect_uris, post_logout_redirect_uris, scopes, fetched_at, expires_at, stale_until, backchannel_logout_uri)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, 'Doc', '[]', '[]', 'openid', now(), now() + interval '1 hour', now() + interval '1 hour', '')`, doc)
	a, sid, _ := w.signIn(t, false, w.c, w.quiet, empty)
	exec(t, w.pool, `UPDATE sessions SET clients = clients || ' ' || $2 WHERE id = $1::uuid`, sid, doc)
	w.logout(t, a)
	if c, q, e, d := w.rows(t, sid, w.c.id), w.rows(t, sid, w.quiet.id), w.rows(t, sid, empty.id), w.rows(t, sid, doc); c != 1 || q != 0 || e != 0 || d != 0 {
		t.Errorf("delivery rows: %d for c (want 1), %d for no address, %d for '', %d for a document's '' (want 0 each)", c, q, e, d)
	}
}

// The BCL review's L6: a password change from another session (changePassword's revokeOthers, which keeps the caller's family, and
// revokeClientTokens, in one transaction) ends the user's other browser session, which tells each listed client with an address once, and leaves
// the caller's own session live and untold.
func TestAPasswordChangeFromAnotherSessionTellsEachListedClientOnce(t *testing.T) {
	t.Parallel()
	w := newBCL(t)
	_, other, _ := w.signIn(t, false, w.c, w.quiet)
	mine, own, _ := w.signIn(t, false, w.c)
	var family string
	if err := w.pool.QueryRow(context.Background(), `SELECT family FROM token WHERE digest = $1`, digestOf(mine.cookies[cookieSession])).Scan(&family); err != nil {
		t.Fatal(err)
	}
	ctx := appCtx(w.m)
	if err := z0.Do(ctx, z0.AsHandler(w.m.self), func(dtx z0.Tx) error {
		if _, err := revokeOthers(ctx, dtx.SQL(), w.ann, family, w.m.idle(ctx)); err != nil {
			return err
		}
		return revokeClientTokens(ctx, dtx.SQL(), w.ann)
	}); err != nil {
		t.Fatal(err)
	}
	if c, q := w.rows(t, other, w.c.id), w.rows(t, other, w.quiet.id); !recordEnded(t, w.pool, other) || c != 1 || q != 0 {
		t.Errorf("the other session: ended %v, %d delivery rows for c (want 1), %d for quiet (want 0)", recordEnded(t, w.pool, other), c, q)
	}
	if recordEnded(t, w.pool, own) || w.rows(t, own, w.c.id) != 0 {
		t.Errorf("the caller's session: ended %v, %d delivery rows", recordEnded(t, w.pool, own), w.rows(t, own, w.c.id))
	}
	until(t, "c is told of the other session", func() bool {
		return slices.ContainsFunc(w.rp.got(), func(p rpPost) bool { s, _ := sidOfToken(p.token); return s == other })
	})
}
