// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
	"github.com/agentum-cloud/z0/pgtest"
)

// The prune of the passkey challenges at READ COMMITTED (challengesToPrune; laws Passkey.prune_commutes_later, prune_invisible_run,
// challenge_once_pruned): the tests of the law's Go list.

// pkRig is a provider module with a user who has a passkey.
type pkRig struct {
	m    *Identity
	pool *pgxpool.Pool
	uid  string
	key  *webauthntest.Authenticator
}

func newPKRig(t *testing.T) pkRig {
	t.Helper()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	key := webauthntest.New(webauthntest.ES256, userHandle(uid))
	passkeyOf(t, m, uid, key)
	return pkRig{m, pool, uid, key}
}

// options makes the challenge of a login by the passkey alone.
func (r pkRig) options(t *testing.T) string {
	t.Helper()
	c, body, _ := post(r.m, r.m.cfg.Prefix+"/login/passkey/options", "192.0.2.10:1", map[string]any{})
	var o struct{ Challenge string }
	if c != 200 || json.Unmarshal([]byte(body), &o) != nil || o.Challenge == "" {
		t.Fatalf("the options: %d %s", c, body)
	}
	return o.Challenge
}

// answer is the authenticator's answer to the challenge ch, as the body of POST {Prefix}/login/passkey.
func (r pkRig) answer(ch string) map[string]any {
	r.key.Count++
	return r.key.AuthenticationJSON(ch, r.m.opt.origins[0], r.m.opt.rpID)
}

// login posts body as a login by the passkey alone and returns the status.
func (r pkRig) login(body map[string]any, remote string) int {
	c, _, _ := post(r.m, r.m.cfg.Prefix+"/login/passkey", remote, body)
	return c
}

// expiresIn moves the end of the challenge ch to now() plus d (negative: past) and returns it.
func (r pkRig) expiresIn(t *testing.T, ch string, d time.Duration) (at time.Time) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `UPDATE passkey_challenge SET expires_at = now() + $2::float8 * interval '1 second' WHERE digest = $1 RETURNING expires_at`,
		challengeDigest(ch), d.Seconds()).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

// past waits until the database's clock is past at.
func (r pkRig) past(t *testing.T, at time.Time) {
	t.Helper()
	for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(50 * time.Millisecond) {
		var after bool
		if err := r.pool.QueryRow(context.Background(), `SELECT clock_timestamp() > $1`, at).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if after {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the database's clock never passed the challenge's end")
		}
	}
}

// logins is how many access tokens the user holds.
func (r pkRig) logins(t *testing.T) (n int) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM token WHERE actor_id = $1 AND kind = 'access'`, r.uid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// spent is what a held spend's passkeyFactor answered.
type spent struct {
	who string
	ok  bool
	err error
}

// spendHeld judges the answer to ch by passkeyFactor in a Do of the module, as a login by the passkey alone does, and returns once it is held on
// its first run, before the spend (before) or after it; release lets it go on (and is run at the end of the test).
func (r pkRig) spendHeld(t *testing.T, ch string, before bool) (release func(), done <-chan spent) {
	t.Helper()
	b, _ := json.Marshal(r.answer(ch))
	var in assertionIn
	if err := json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	a, ok := decodeAssertion(in)
	if !ok {
		t.Fatal("the authenticator's answer does not decode")
	}
	h, gate, d := make(chan struct{}), make(chan struct{}), make(chan spent, 1)
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	ctx := appCtx(r.m)
	go func() {
		first := true
		hold := func() {
			if first {
				first = false
				close(h)
				<-gate
			}
		}
		var s spent
		s.err = z0.Do(ctx, z0.AsHandler(r.m.self), func(dtx z0.Tx) (e error) {
			if before {
				hold()
			}
			s.who, s.ok, e = r.m.passkeyFactor(dtx.Context(), dtx, a, "", "")
			if !before {
				hold()
			}
			return e
		}, z0.RetryFor(pgtest.Patience)) // the hold is the test's (seconds), counted in the budget of the first run; a real spend's lasts milliseconds
		d <- s
	}()
	select {
	case <-h:
	case s := <-d:
		t.Fatalf("the spend ended before it was held: %+v", s)
	case <-time.After(pgtest.Patience):
		t.Fatal("the spend never came to its hold")
	}
	return release, d
}

// pruned is what the challenges' prune answered: how many rows went.
type pruned struct {
	n   int64
	err error
}

// prune runs the chunks of the challenges' prune in a goroutine; done is closed when it ends, and *p is then its answer.
func (r pkRig) prune() (done <-chan struct{}, p *pruned) {
	d, p := make(chan struct{}), &pruned{}
	go func() {
		defer close(d)
		p.n, p.err = r.m.pruneRows(context.Background(), challengesToPrune, z0.ReadCommittedTx()) // as prune runs it (TestThePasskeyChallengePruneRunsAtReadCommitted)
	}()
	return d, p
}

// The prune deletes only the expired challenges, at READ COMMITTED (named by its BEGIN: the database's default is serializable here), and the
// spends beside it stay in their ceremony's SERIALIZABLE transaction: the live challenge is spent once, the expired one is refused (401, no 5xx).
func TestThePasskeyChallengePruneRunsAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes a setting of the database and adds a trigger
	r := newPKRig(t)
	ctx := context.Background()
	for _, q := range []string{
		`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = serializable', current_database()); END $$`,
		`CREATE TABLE identity.iso_log (op text, iso text)`,
		`CREATE FUNCTION identity.iso_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO identity.iso_log VALUES (TG_TABLE_NAME || ' ' || TG_OP, current_setting('transaction_isolation')); RETURN NULL; END $$`,
		`CREATE TRIGGER iso_note AFTER DELETE ON passkey_challenge FOR EACH ROW EXECUTE FUNCTION identity.iso_note()`,
	} {
		exec(t, r.pool, q)
	}
	r.pool.Reset() // the new connections take the database's default
	noted := func(want string) {
		t.Helper()
		rows, err := r.pool.Query(ctx, `DELETE FROM identity.iso_log RETURNING op, iso`)
		if err != nil {
			t.Fatal(err)
		}
		ops, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Op, Iso string }])
		if err != nil {
			t.Fatal(err)
		}
		if len(ops) != 1 || ops[0].Iso != want {
			t.Errorf("the deletes of passkey_challenge noted %v, want one at %s", ops, want)
		}
	}
	live, expired := r.options(t), r.options(t)
	r.expiresIn(t, expired, -time.Second)
	if _, err := r.m.prune(appCtx(r.m)); err != nil {
		t.Fatal(err)
	}
	noted("read committed")
	var left string
	if err := r.pool.QueryRow(ctx, `SELECT string_agg(digest, ' ') FROM passkey_challenge`).Scan(&left); err != nil || left != challengeDigest(live) {
		t.Fatalf("the challenges after the prune: %q (%v), want the live one", left, err)
	}
	body := r.answer(live)
	if c := r.login(body, "192.0.2.11:1"); c != 200 {
		t.Fatalf("the login by the live challenge: %d", c)
	}
	noted("serializable")
	if c := r.login(body, "192.0.2.12:1"); c != 401 {
		t.Errorf("the live challenge again: %d, want 401", c)
	}
	if c := r.login(r.answer(expired), "192.0.2.13:1"); c != 401 {
		t.Errorf("the pruned challenge: %d, want 401", c)
	}
	if n := r.logins(t); n != 1 {
		t.Errorf("%d logins, want the one", n)
	}
}

// A prune and a spend of one challenge whose end comes between them, forced to overlap both ways: one of them deletes it, and the spend logs in at
// most once, with no 5xx. The spend first (its DELETE done, before its commit; its now() before the end): the prune's chunk waits for the row, finds
// it gone and deletes nothing, and the spend is accepted. The prune first (its chunk done, before its commit): the spend's DELETE waits for the row
// and, once the prune commits, finds none (run again after a 40001 if its snapshot was older): 401, no login.
func TestAPruneAndASpendOfOneChallengeOverlapBothWays(t *testing.T) {
	t.Parallel()
	r := newPKRig(t)
	t.Run("the spend first", func(t *testing.T) {
		ch := r.options(t)
		end := r.expiresIn(t, ch, 2*time.Second)
		release, spend := r.spendHeld(t, ch, false)
		r.past(t, end)
		done, p := r.prune()
		waitingOn(t, r.pool, done) // the chunk waits for the row the spend deleted
		release()
		s := <-spend
		<-done
		if s.err != nil || !s.ok || s.who != r.uid {
			t.Errorf("the spend before the prune: %+v, want accepted for the user", s)
		}
		if p.err != nil || p.n != 0 {
			t.Errorf("the prune that waited for the spend: %d rows, %v, want none deleted", p.n, p.err)
		}
	})
	t.Run("the prune first", func(t *testing.T) {
		ch := r.options(t)
		r.past(t, r.expiresIn(t, ch, 0))
		before := r.logins(t)
		prune, _ := heldTx(t, r.pool, pgx.ReadCommitted, challengesToPrune, rowsPerChunk)
		done := make(chan struct{})
		var code int
		go func() { defer close(done); code = r.login(r.answer(ch), "192.0.2.14:1") }()
		waitingOn(t, r.pool, done) // the spend's DELETE waits for the row the prune deleted
		if err := prune.Commit(context.Background()); err != nil {
			t.Fatal(err)
		}
		<-done
		if code != 401 || r.logins(t) != before {
			t.Errorf("the spend after the prune: %d, %d new logins, want 401 and none", code, r.logins(t)-before)
		}
	})
}

// Passkey.prune_ahead_loses_valid, the late refusal (liveness only): a spend begun before its challenge's end, whose DELETE runs after a prune at or
// past that end committed, is refused, with no 5xx and no login, although its now() is before the end: a ceremony slower than its challenge's life.
func TestASpendBegunBeforeThePruneOfItsRowIsRefused(t *testing.T) {
	t.Parallel()
	r := newPKRig(t)
	ch := r.options(t)
	end := r.expiresIn(t, ch, 2*time.Second)
	release, spend := r.spendHeld(t, ch, true) // its transaction begun, its spend not run
	r.past(t, end)
	done, p := r.prune()
	<-done
	if p.err != nil || p.n != 1 {
		t.Fatalf("the prune past the challenge's end: %d rows, %v, want it deleted", p.n, p.err)
	}
	release()
	if s := <-spend; s.err != nil || s.ok || s.who != "" {
		t.Errorf("the spend begun before the prune: who %q ok %v, %v, want refused with no error", s.who, s.ok, s.err)
	}
}
