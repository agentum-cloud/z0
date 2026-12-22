// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// Owner decision 2 (RFC 9700 4.14.2, ASVS 5.0 V10.4.5): a refresh token that was used and is presented again ends its family at once, for a
// public client and for a login's family; only an authenticated confidential client has the grace (identity.token.reuse_grace, 10 s).

// refreshAs presents rt at the token endpoint as c (nil: no client, a login's family).
func refreshAs(t *testing.T, m *Identity, c *cfx, rt string) (int, map[string]any) {
	t.Helper()
	f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}}
	if c != nil {
		f.Set("client_id", c.id)
		if c.secret != "" {
			f.Set("client_secret", c.secret)
		}
	}
	st, out, _ := newAgent(t, m).token(f)
	return st, out
}

// spentAgo says the token rt was used the given interval ago ("1 second").
func spentAgo(t *testing.T, pool *pgxpool.Pool, rt, ago string) {
	t.Helper()
	exec(t, pool, `UPDATE token SET used_at = now() - $2::interval WHERE digest = $1`, z0.DigestOf(rt), ago)
}

// liveOf is how many access and refresh tokens of the family of rt are not ended.
func liveOf(t *testing.T, pool *pgxpool.Pool, rt string) int {
	t.Helper()
	return countWhere(t, pool, "token", `kind IN ('access', 'refresh') AND deleted_at IS NULL AND family = (SELECT family FROM token WHERE digest = $1)`, z0.DigestOf(rt))
}

func wantRefused(t *testing.T, what string, st int, out map[string]any) {
	t.Helper()
	if st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("%s: %d %v, want 400 invalid_grant", what, st, out)
	}
}

func confidential(t *testing.T, pool *pgxpool.Pool) cfx {
	t.Helper()
	return newClient(t, pool, func(o *cOpts) { o.method, o.secret = authPost, "s3cret-s3cret-s3cret-"+randomID(8) })
}

func TestPublicReuseRevokesAtOnce(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	api := rs(t, pool, apiRes) // the resource server that asks /introspect about the access token of the successor
	// "not yet past": used_at is ahead of the database clock, so that any time test (used_at + 0 < now(), whatever the grace) misses the token;
	// only a rule with no time test revokes it (Lean strict_zero_misses_same_instant)
	for name, ago := range map[string]string{"1 s later": "1 second", "not yet past": "-1 second", "an hour later": "1 hour"} {
		r1, _ := seedFamily(t, m, pool, uid, c)
		st, out := refreshAs(t, m, &c, r1)
		if st != 200 {
			t.Fatalf("%s: the first refresh: %d %v", name, st, out)
		}
		r2, a2 := s2(out["refresh_token"]), s2(out["access_token"])
		if got := about(t, m, api, a2); got["active"] != true {
			t.Fatalf("%s: the access token of the successor is not active before the reuse: %v", name, got)
		}
		spentAgo(t, pool, r1, ago)
		st, out = refreshAs(t, m, &c, r1)
		wantRefused(t, name+": the spent token again", st, out)
		if _, err := m.Verify(context.Background(), a2); err == nil {
			t.Errorf("%s: the access token of the successor still verifies", name)
		}
		if got := about(t, m, api, a2); !inactive(got) {
			t.Errorf("%s: /introspect of the access token of the successor: %v, want only active false", name, got)
		}
		st, out = refreshAs(t, m, &c, r2)
		wantRefused(t, name+": the successor", st, out)
		if n := liveOf(t, pool, r1); n != 0 {
			t.Errorf("%s: %d tokens of the family are live", name, n)
		}
	}
}

func TestPublicConcurrentRefreshRevokesFamily(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	var resent atomic.Int32 // the rounds in which a refresh needed a second send
	const rounds = 20
	for i := range rounds {
		r1, _ := seedFamily(t, m, pool, uid, c)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var ok atomic.Int32
		var again atomic.Bool
		for range 2 {
			wg.Go(func() {
				<-start
				st, out := refreshAs(t, m, &c, r1)
				// 503 temporarily_unavailable (z0's own answer; RFC 6749 5.2 has no such code) is the answer of a request whose retry budget load
				// spent: it rolled back whole and decided nothing, so the client sends it again, as the second use that it then is; the property
				// is about the answers that decide
				for end := time.Now().Add(time.Minute); st == 503 && time.Now().Before(end); {
					again.Store(true)
					st, out = refreshAs(t, m, &c, r1)
				}
				if st == 200 {
					ok.Add(1)
				} else if st != 400 || out["error"] != "invalid_grant" {
					t.Errorf("round %d: %d %v", i, st, out)
				}
			})
		}
		close(start)
		wg.Wait()
		if ok.Load() > 1 {
			t.Errorf("round %d: %d refreshes of one token won", i, ok.Load())
		}
		if n := liveOf(t, pool, r1); n != 0 {
			t.Fatalf("round %d: %d tokens of the family are live, the winner's pair included", i, n)
		}
		if again.Load() {
			resent.Add(1)
		}
	}
	// a fault that made the racing second refresh always answer 503 would pass every round through the resend: the concurrent decision must
	// be proven at least once
	if resent.Load() == rounds {
		t.Fatalf("every one of %d rounds needed a resend: the concurrent decision was never proven", rounds)
	}
}

func TestReuseOtherFamilyLives(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a1, _ := seedFamily(t, m, pool, uid, c)
	b1, _ := seedFamily(t, m, pool, uid, c) // the same user and client, a second family
	if st, out := refreshAs(t, m, &c, a1); st != 200 {
		t.Fatal(st, out)
	}
	st, out := refreshAs(t, m, &c, a1)
	wantRefused(t, "the spent token of the first family", st, out)
	if st, out := refreshAs(t, m, &c, b1); st != 200 {
		t.Errorf("the other family: %d %v", st, out)
	}
}

// A login's family has no client to authenticate, so the argument for the grace (a confidential client that proved who it is) does not hold.
func TestLoginFamilyReuseRevokes(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	_, tk := loginAs(t, m, "ann@example.com")
	r1 := str(tk, "refresh_token")
	st, out := refreshAs(t, m, nil, r1)
	if st != 200 {
		t.Fatal(st, out)
	}
	st, out2 := refreshAs(t, m, nil, r1) // at once: no grace
	wantRefused(t, "the spent login token", st, out2)
	if _, err := m.Verify(context.Background(), s2(out["access_token"])); err == nil {
		t.Error("the successor's access token still verifies")
	}
	st, out2 = refreshAs(t, m, nil, s2(out["refresh_token"]))
	wantRefused(t, "the successor", st, out2)
	if n := liveOf(t, pool, r1); n != 0 {
		t.Errorf("%d tokens of the login family are live", n)
	}
}

func TestConfidentialKeepsGrace(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := confidential(t, pool)
	r1, _ := seedFamily(t, m, pool, uid, c)
	st, out := refreshAs(t, m, &c, r1)
	if st != 200 {
		t.Fatal(st, out)
	}
	r2, a2 := s2(out["refresh_token"]), s2(out["access_token"])
	for _, ago := range []string{"0 seconds", "9 seconds", "9.9 seconds"} { // a retry inside the grace is refused and ends nothing
		spentAgo(t, pool, r1, ago)
		st, out = refreshAs(t, m, &c, r1)
		wantRefused(t, ago+": inside the grace", st, out)
		if _, err := m.Verify(context.Background(), a2); err != nil {
			t.Errorf("%s: the successor was revoked: %v", ago, err)
		}
	}
	if st, out = refreshAs(t, m, &c, r2); st != 200 {
		t.Errorf("the successor does not refresh: %d %v", st, out)
	}
	spentAgo(t, pool, r1, "11 seconds")
	st, out = refreshAs(t, m, &c, r1)
	wantRefused(t, "after the grace", st, out)
	if n := liveOf(t, pool, r1); n != 0 {
		t.Errorf("%d tokens of the family are live after a theft outside the grace", n)
	}
}

// The grace belongs to the one who authenticated: a confidential client that presents a token of another party's family gets no grace and
// ends nothing of it (the token is not found for it).
func TestAGraceIsNotBorrowedByAnotherPresenter(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	conf, pub := confidential(t, pool), newClient(t, pool, nil)
	p1, _ := seedFamily(t, m, pool, uid, pub)
	st, out := refreshAs(t, m, &pub, p1)
	if st != 200 {
		t.Fatal(st, out)
	}
	spentAgo(t, pool, p1, "1 second")
	st, out2 := refreshAs(t, m, &conf, p1)
	wantRefused(t, "another client's spent token", st, out2)
	if st, out2 = refreshAs(t, m, &pub, s2(out["refresh_token"])); st != 200 {
		t.Errorf("the owner's family was touched by another client: %d %v", st, out2)
	}
	_, tk := loginAs(t, m, "bob@example.com")
	l1 := str(tk, "refresh_token")
	if st, out := refreshAs(t, m, nil, l1); st != 200 {
		t.Fatal(st, out)
	}
	spentAgo(t, pool, l1, "1 second")
	st, out2 = refreshAs(t, m, &conf, l1)
	wantRefused(t, "a login's spent token presented by a client", st, out2)
	if n := liveOf(t, pool, l1); n != 3 { // the login's access token and its successor's pair (the spent refresh token ended at its use)
		t.Errorf("a client ended a login family: %d live", n)
	}
}
