// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// W6-ISO part 1 (the inventory of the write transactions, ranks 1 to 3 and 7). Anomaly ruled out: a stranger who commits SERIALIZABLE transactions
// faster than any gate refuses them. Each committed SERIALIZABLE transaction stays tracked by PostgreSQL's SSI while an older one is open, so a flood
// of them makes unrelated writers abort as false pivots (the shape of the throttle's attempts, 18.8-P1b). A token, a code or a key that is no row at
// all cannot write anything, so it begins no such transaction: one point read on the pool says so first, and the miss is counted.

// txTrace is a pgx tracer that counts the transactions begun, by level: SERIALIZABLE (read-write or read only) and REPEATABLE READ READ ONLY.
type txTrace struct{ serial, readOnly atomic.Int64 }

func (x *txTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if l := strings.ToLower(strings.TrimSpace(d.SQL)); strings.HasPrefix(l, "begin") {
		switch {
		case strings.Contains(l, "isolation level serializable"):
			x.serial.Add(1)
		case strings.Contains(l, "repeatable read read only"):
			x.readOnly.Add(1)
		}
	}
	return ctx
}

func (*txTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// bogus is what a stranger sends: a token of the right shape that no row has.
func bogus(prefix string) string {
	t, _ := newToken(prefix)
	return t
}

// flood sends n of each kind of request a stranger can make with a guess, from one address: a refresh token (a login's family, a public client's), a
// code of a public client, and a revoke of a refresh token, an access token and a key (no client, and a public client). It returns the statuses.
func flood(t *testing.T, m *Identity, c cfx, n int) (statuses map[int]int) {
	t.Helper()
	statuses = map[int]int{}
	v, _ := pkce()
	for range n {
		for _, f := range []url.Values{
			{"grant_type": {"refresh_token"}, "refresh_token": {bogus(prefixRefresh)}},
			{"grant_type": {"refresh_token"}, "refresh_token": {bogus(prefixRefresh)}, "client_id": {c.id}},
			exchange(bogus(prefixCode), v, c),
		} {
			st, _, _ := newAgent(t, m).token(f)
			statuses[st]++
		}
		for _, tok := range []string{bogus(prefixRefresh), bogus(prefixAccess), bogus(prefixKey)} {
			statuses[revokeAt(m, url.Values{"token": {tok}}).Code]++
			statuses[revokeAt(m, url.Values{"token": {tok}, "client_id": {c.id}}).Code]++
		}
	}
	return statuses
}

// Ranks 1 to 3: a flood of bogus refresh tokens, codes and revokes begins no SERIALIZABLE transaction. The control is a real refresh, which does: the
// tracer sees them.
func TestABogusTokenBeginsNoSerializableTransaction(t *testing.T) {
	t.Parallel()
	tr := &txTrace{}
	pool := newDB(t, tr)
	m, _ := pmOn(t, pool)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	r1, _ := seedFamily(t, m, pool, uid, c)
	tr.serial.Store(0)
	statuses := flood(t, m, c, 40)
	if n := tr.serial.Load(); n != 0 {
		t.Errorf("%d SERIALIZABLE transactions for a flood of tokens, codes and keys that are no rows (statuses %v)", n, statuses)
	}
	if statuses[429] == 0 {
		t.Errorf("no request was refused 429: the misses are not counted (statuses %v)", statuses)
	}
	if st, out := refreshAs(t, m, &c, r1); st != 200 { // the control: a hit goes on into its SERIALIZABLE transaction, whatever the counters say
		t.Fatalf("the real refresh after the flood: %d %v", st, out)
	}
	if tr.serial.Load() == 0 {
		t.Error("the control: a real refresh began no SERIALIZABLE transaction, so the tracer sees none and the test above proves nothing")
	}
}

// Rank 2 and the count: each kind of miss is counted by the address, a public client's as a login's (identity.token.address_rate, not the five of a
// failed client authentication: W6-ISO part 1, L3), and answered 429 over the limit (400 invalid_grant, 200 for a revoke, before it); a hit from the
// same address is never refused for throttling (a stranger's junk in a public client's name must not stop its real request: the id of a public
// client is public).
func TestAMissIsCountedAndAHitIsNeverRefused(t *testing.T) {
	t.Parallel()
	v, chal := pkce()
	for name, c := range map[string]struct {
		miss func(t *testing.T, m *Identity, c cfx) (int, map[string]any)
		hit  func(t *testing.T, m *Identity, pool *pgxpool.Pool, c cfx, uid string) (int, map[string]any)
	}{
		"a login's refresh token": {
			miss: func(t *testing.T, m *Identity, _ cfx) (int, map[string]any) {
				return refreshAs(t, m, nil, bogus(prefixRefresh))
			},
			hit: func(t *testing.T, m *Identity, _ *pgxpool.Pool, _ cfx, _ string) (int, map[string]any) {
				return refreshAs(t, m, nil, str(login(t, m, "ann@example.com"), "refresh_token"))
			},
		},
		"a public client's refresh token": {
			miss: func(t *testing.T, m *Identity, c cfx) (int, map[string]any) {
				return refreshAs(t, m, &c, bogus(prefixRefresh))
			},
			hit: func(t *testing.T, m *Identity, pool *pgxpool.Pool, c cfx, uid string) (int, map[string]any) {
				r1, _ := seedFamily(t, m, pool, uid, c)
				return refreshAs(t, m, &c, r1)
			},
		},
		"a public client's code": {
			miss: func(t *testing.T, m *Identity, c cfx) (int, map[string]any) {
				st, out, _ := newAgent(t, m).token(exchange(bogus(prefixCode), v, c))
				return st, out
			},
			hit: func(t *testing.T, m *Identity, _ *pgxpool.Pool, c cfx, _ string) (int, map[string]any) {
				code, w := newAgent(t, m).code(c, "ann@example.com", chal)
				if code == "" {
					t.Fatalf("no code: %d %v", w.Code, w.Header())
				}
				st, out, _ := newAgent(t, m).token(exchange(code, v, c))
				return st, out
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			uid := signed(t, m, "ann@example.com", goodPassword, true)
			cl := newClient(t, pool, nil)
			limited := false
			for i := range 1100 { // identity.token.address_rate is 1000 a window
				st, out := c.miss(t, m, cl)
				if st == 429 {
					if out["error"] != "temporarily_unavailable" {
						t.Errorf("the 429 of a miss: %v", out)
					}
					if limited = i >= 1000; !limited { // a public client's miss is no failed authentication: not refused at five
						t.Fatalf("miss %d refused 429 before the address's 1000", i)
					}
					break
				}
				if st != 400 || out["error"] != "invalid_grant" {
					t.Fatalf("miss %d: %d %v, want 400 invalid_grant", i, st, out)
				}
			}
			if !limited {
				t.Fatal("1100 misses from one address were never refused: they are not counted")
			}
			if st, out := c.hit(t, m, pool, cl, uid); st != 200 {
				t.Errorf("a real request from the address the misses came from: %d %v, want 200 (a hit is never refused for throttling)", st, out)
			}
		})
	}
	t.Run("a revoke of a token that is none", func(t *testing.T) {
		t.Parallel()
		m, _, _ := pm(t)
		for i := range 1100 { // identity.token.address_rate is 1000 a window
			switch w := revokeAt(m, url.Values{"token": {bogus(prefixRefresh)}}); w.Code {
			case 200: // RFC 7009 2.2: a token that is none is answered 200
			case 429:
				if i == 0 {
					t.Fatal("the first revoke was refused")
				}
				return
			default:
				t.Fatalf("revoke %d: %d %s", i, w.Code, w.Body)
			}
		}
		t.Fatal("1100 revokes of tokens that are none were never refused: they are not counted")
	})
}

// The answer, its code and its text do not tell a stranger whether a token exists beyond what they told before: a token that exists and is the
// client's, one that is another client's, one that is spent and one that is none answer a refresh 400 invalid_grant, alike.
func TestAMissAndAHitOfAnotherAnswerAlike(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c, other := newClient(t, pool, nil), newClient(t, pool, nil)
	r1, _ := seedFamily(t, m, pool, uid, c)
	var bodies []string
	for name, rt := range map[string]string{"none": bogus(prefixRefresh), "another client's": r1} {
		who := c
		if name == "another client's" {
			who = other
		}
		st, out := refreshAs(t, m, &who, rt)
		wantRefused(t, name, st, out)
		bodies = append(bodies, str(out, "error"))
	}
	if bodies[0] != bodies[1] {
		t.Errorf("the answers differ: %v", bodies)
	}
	if n := liveOf(t, pool, r1); n == 0 {
		t.Error("another client's token was ended by a refresh that was not its own")
	}
	// the same for /revoke: 200 for a token that is none, as for the answer RFC 7009 2.2 gives
	if w := revokeAt(m, url.Values{"token": {bogus(prefixAccess)}}); w.Code != 200 {
		t.Errorf("revoke of a token that is none: %d", w.Code)
	}
}

// Rank 7: GET /account writes nothing, so it runs at REPEATABLE READ READ ONLY (one snapshot for its questions and reads, no predicate locks, it cannot
// abort), not at SERIALIZABLE: a page any holder of a session can reload as fast as they like adds no committer to the SSI pool. The page still lists
// the connected application, which the person's rows let them get (its name is the test of own_lists_test.go).
func TestTheAccountPageIsReadOnly(t *testing.T) {
	t.Parallel()
	tr := &txTrace{}
	pool := newDB(t, tr)
	m, _ := pmOn(t, pool)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := browse(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	tr.serial.Store(0)
	tr.readOnly.Store(0)
	for range 3 {
		w := a.do("GET", "/account", nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), c.id) {
			t.Fatalf("the account page: %d %s", w.Code, w.Body)
		}
	}
	if n := tr.serial.Load(); n != 0 {
		t.Errorf("%d SERIALIZABLE transactions for three loads of a page that writes nothing", n)
	}
	if tr.readOnly.Load() == 0 {
		t.Error("the page began no REPEATABLE READ READ ONLY transaction: the test sees none")
	}
}
