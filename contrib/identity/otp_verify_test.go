// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// askOTP makes a challenge for an address and returns it with its code, read from the mail.
func askOTP(t *testing.T, m *Identity, b *box, remote, email, purpose string) (challenge, code string) {
	t.Helper()
	c, body, _ := post(m, "/auth/otp", remote, otpBodyOf(email, purpose))
	if c != 202 {
		t.Fatalf("otp: %d %s", c, body)
	}
	return challengeOf(t, body), b.next(t).Code
}

func prove(m *Identity, remote, ch, email, purpose, code string, pw ...string) (int, string) {
	body := creds{"challenge": ch, "email": email, "purpose": purpose, "code": code}
	if len(pw) > 0 {
		body["password"] = pw[0]
	}
	c, out, _ := post(m, "/auth/otp/verify", remote, body)
	return c, out
}

func wrongCode(code string) string {
	if code == "00000000" {
		return "00000001"
	}
	return "00000000"
}

const invalidCodeBody = `"code":"invalid_code"`

func mailedModule(t *testing.T, edit func(*Config)) (*Identity, *box) {
	return mailedOn(t, newDB(t, nil), edit)
}

// mailedOn is newModule on pool whose mail goes to a box: the ONE place an internal test wires one, as the double of the mail plugin (the
// real path, the plugin's resource and Transport, is tested by the app rigs of the *_z0_test.go files).
func mailedOn(t *testing.T, pool *pgxpool.Pool, edit func(*Config)) (*Identity, *box) {
	b := newBox()
	m := newModule(t, pool, edit)
	m.enqueue = func(ctx context.Context, msg Message) { _ = b.send(ctx, msg) }
	return m, b
}

// One right code succeeds once; the code, the address, the purpose and the challenge are all bound; a used, an expired and a
// third-guessed challenge answer like any other wrong code; a body that is not a body is a 400.
func TestVerifyBindsEverything(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	ctx := context.Background()
	signed(t, m, "ann@example.com", goodPassword, true)
	ch, code := askOTP(t, m, b, "192.0.2.1:1", "ann@example.com", "reset")
	ch2, _ := askOTP(t, m, b, "192.0.2.1:1", "ann@example.com", "reset")
	other := "an other password 1"
	var failures []string
	for i, f := range []func() (int, string){
		func() (int, string) {
			return prove(m, "192.0.2.10:1", ch, "ann@example.com", "reset", wrongCode(code), other)
		},
		func() (int, string) { return prove(m, "192.0.2.11:1", ch, "bob@example.com", "reset", code, other) },
		func() (int, string) { return prove(m, "192.0.2.12:1", ch, "ANN@example.com ", "reset", code, other) },
		func() (int, string) { return prove(m, "192.0.2.13:1", ch2, "ann@example.com", "reset", code, other) }, // the code of another challenge
		func() (int, string) {
			return prove(m, "192.0.2.14:1", strings.Repeat("A", 43), "ann@example.com", "reset", code, other)
		},
	} {
		c, body := f()
		if c != 401 || !strings.Contains(body, invalidCodeBody) {
			t.Errorf("wrong %d: %d %s", i, c, body)
		}
		failures = append(failures, body)
	}
	for _, f := range failures[1:] {
		if f != failures[0] {
			t.Errorf("answers differ: %s / %s", f, failures[0])
		}
	}
	// the purpose: a reset code does not verify, and does not change (and counts no guess: no row of that purpose)
	for _, p := range []string{"verify", "change"} {
		if c, body := prove(m, "192.0.2.20:1", ch, "ann@example.com", p, code); c != 401 {
			t.Errorf("%s with a reset code: %d %s", p, c, body)
		}
	}
	var attempts int
	_ = m.pool.QueryRow(ctx, `SELECT attempts FROM otp WHERE id_digest = $1`, idDigest(ch)).Scan(&attempts)
	if attempts != 1 { // only the first wrong code was judged: the others were another address or a challenge
		t.Errorf("judged guesses: %d", attempts)
	}
	if c, body := prove(m, "192.0.2.21:1", ch, "ann@example.com", "reset", code, other); c != 200 {
		t.Fatalf("the right code: %d %s", c, body)
	}
	if c, _ := prove(m, "192.0.2.22:1", ch, "ann@example.com", "reset", code, other); c != 401 {
		t.Errorf("a used code: %d", c)
	}
	// expiry
	ch3, code3 := askOTP(t, m, b, "192.0.2.2:1", "ann@example.com", "reset")
	if _, err := m.pool.Exec(ctx, `UPDATE otp SET expires_at = now() - interval '1 second' WHERE id_digest = $1`, idDigest(ch3)); err != nil {
		t.Fatal(err)
	}
	if c, _ := prove(m, "192.0.2.23:1", ch3, "ann@example.com", "reset", code3, other); c != 401 {
		t.Errorf("an expired code: %d", c)
	}
	// the third wrong guess spends the challenge: the right code after it is refused
	ch4, code4 := askOTP(t, m, b, "192.0.2.3:1", "ann@example.com", "reset")
	for i := 0; i < 3; i++ {
		prove(m, fmt.Sprintf("192.0.2.%d:1", 30+i), ch4, "ann@example.com", "reset", wrongCode(code4), other)
	}
	if c, _ := prove(m, "192.0.2.40:1", ch4, "ann@example.com", "reset", code4, other); c != 401 {
		t.Errorf("the right code after 3 wrong ones: %d", c)
	}
	// shape: 400, whatever the data
	for _, bad := range []creds{
		{"challenge": ch, "email": "ann@example.com", "purpose": "reset", "code": code},                            // a reset with no password
		{"challenge": ch, "email": "ann@example.com", "purpose": "verify", "code": code, "password": goodPassword}, // a password for a verify
		{"challenge": ch, "email": "ann@example.com", "purpose": "login", "code": code},
		{"challenge": ch, "email": "ann@example.com", "purpose": "", "code": code},
		{"challenge": ch, "email": "ann@example.com", "purpose": "verify", "code": "123"},
		{"challenge": ch, "email": "ann@example.com", "purpose": "verify", "code": "1234567a"},
		{"challenge": "short", "email": "ann@example.com", "purpose": "verify", "code": code},
		{"challenge": ch, "email": "ann@example.com", "purpose": "reset", "code": code, "password": "short"},
	} {
		if c, body, _ := post(m, "/auth/otp/verify", "192.0.2.50:1", bad); c != 400 {
			t.Errorf("%v: %d %s", bad, c, body)
		}
	}
	if c, body, _ := post(m, "/auth/otp/verify", "192.0.2.51:1", creds{"challenge": ch, "email": "not an email", "purpose": "verify", "code": code}); c != 401 {
		t.Errorf("an address that is none: %d %s", c, body)
	}
}

// A challenge judges at most 3 guesses and one success, however many arrive at once. A reset hashes its new password before it is judged,
// and 8 hashes run at once (a slot not free in a second is a 503 with Retry-After 1, by design, not judged and nothing spent). A guess
// answered 503 is sent again, as a client would; any other answer than 200 and 401 fails the test.
func TestVerifyConcurrentGuesses(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	ctx := context.Background()
	signed(t, m, "ann@example.com", goodPassword, true)
	// make the app once here: the 40 goroutines then find it made and no z0.New runs concurrently
	served(m)
	for round, right := range []func(int) bool{ // how many send the right code: half, a fifth, the last one only, all; however many, only one may win
		func(i int) bool { return i%2 == 0 }, func(i int) bool { return i%5 == 0 }, func(i int) bool { return i == 39 }, func(int) bool { return true }} {
		ch, code := askOTP(t, m, b, fmt.Sprintf("192.0.2.%d:1", round+1), "ann@example.com", "reset")
		var wins, refused, hashBusy, dbBusy, others atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 40; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				guess := wrongCode(code)
				<-start
				if right(i) {
					guess = code
				}
				body := creds{"challenge": ch, "email": "ann@example.com", "purpose": "reset", "code": guess, "password": "a brand new password"}
				// each time from an address of its own: a guess that was not judged is counted by the throttle all the same, and a sixth one of the
				// same address is a 429
				tries := 0
				send := func() (int, string, http.Header) {
					tries++
					return post(m, "/auth/otp/verify", fmt.Sprintf("10.%d.%d.%d:1", round*16+tries/256, tries%256, i), body)
				}
				c, out, h := send()
				// a 503 is a bounded refusal that judged nothing (no hash slot free in a second, or a write the database could not serialize within
				// its budget on a loaded machine), and so is a 409 contention (its writes kept clashing): the client sends the guess again, so in the
				// end every guess is judged
				again := func() bool { return c == 503 || c == 409 && strings.Contains(out, `"code":"contention"`) }
				for end := time.Now().Add(pgtest.Patience); again() && time.Now().Before(end); c, out, h = send() {
					if h.Get("Retry-After") == "1" && strings.Contains(out, `"code":"unavailable"`) {
						hashBusy.Add(1)
					} else {
						dbBusy.Add(1)
					}
					time.Sleep(50 * time.Millisecond)
				}
				switch c {
				case 200:
					wins.Add(1)
				case 401:
					refused.Add(1)
				default:
					others.Add(1)
					t.Logf("round %d: another answer: %d %s", round, c, out)
				}
			}()
		}
		close(start)
		wg.Wait()
		var attempts int
		_ = m.pool.QueryRow(ctx, `SELECT attempts FROM otp WHERE id_digest = $1`, idDigest(ch)).Scan(&attempts)
		if wins.Load() > 1 || attempts > 3 || others.Load() != 0 {
			t.Errorf("round %d: %d successes, %d judged, %d other answers", round, wins.Load(), attempts, others.Load())
		}
		if wins.Load()+refused.Load() == 0 {
			t.Errorf("round %d: no guess was judged (%d answered 503 for want of a hash slot)", round, hashBusy.Load())
		}
		t.Logf("round %d: %d guesses sent again after a 503 for want of a hash slot, %d after a 503 or a 409 of the database", round, hashBusy.Load(), dbBusy.Load())
		if round == 3 && wins.Load() != 1 && wins.Load()+refused.Load() > 0 { // every judged guess is right: the first spends the challenge
			t.Errorf("round %d: %d successes of a code that is right every time", round, wins.Load())
		}
		// a 401 is a wrong guess judged or a guess after the third: with no success and 3 of them, the challenge is spent
		if wins.Load() == 0 && refused.Load() >= 3 && attempts != 3 {
			t.Errorf("round %d: no success, %d refused and %d judged guesses (%d answered 503 for want of a hash slot)", round, refused.Load(), attempts, hashBusy.Load())
		}
	}
}

// A verify makes the address verified, answers a login with the method otp, and the password of the sign-up still works; a verify of a user
// who is verified, disabled or deleted by now gets nothing; a reset for the old address after the address changed gets nothing.
func TestVerifyEffects(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	ctx := context.Background()
	c, body, _ := post(m, "/auth/signup", "192.0.2.1:1", cr("new@example.com", goodPassword))
	if c != 202 {
		t.Fatal(c, body)
	}
	ch, code := challengeOf(t, body), b.next(t).Code
	if c, _, _ := post(m, "/auth/login", "192.0.2.2:1", cr("new@example.com", goodPassword)); c != 401 {
		t.Errorf("login before the proof: %d", c)
	}
	c, body = prove(m, "192.0.2.3:1", ch, "new@example.com", "verify", code)
	if c != 200 || !strings.Contains(body, "access_token") || !strings.Contains(body, "refresh_token") {
		t.Fatalf("verify: %d %s", c, body)
	}
	var amr string
	if err := m.pool.QueryRow(ctx, `SELECT split_part(amr, ' ', 1) FROM token WHERE kind = 'access'`).Scan(&amr); err != nil || amr != "email" {
		t.Errorf("amr %q %v", amr, err)
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.4:1", cr("new@example.com", goodPassword)); c != 200 {
		t.Errorf("the password of the sign-up after its own proof: %d", c)
	}
	if err := m.pool.QueryRow(ctx, `SELECT split_part(amr, ' ', 1) FROM token WHERE kind = 'access' ORDER BY created_at DESC LIMIT 1`).Scan(&amr); err != nil || amr != "pwd" {
		t.Errorf("amr of a password login %q %v", amr, err)
	}
	var uid string
	_ = m.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email ='new@example.com'`).Scan(&uid)

	// a verify row of a user who is verified by now: the code is right and refused
	rows := func(purpose, email string) (string, string) { // a challenge inserted as /otp would have, for a user at any state
		ch := newChallenge(8)
		if _, err := m.pool.Exec(ctx, `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, expires_at)
			VALUES ($1, $2, $3, $4, $5, now() + interval '10 minutes')`, ch.id, ch.digest, uid, email, purpose); err != nil {
			t.Fatal(err)
		}
		return ch.text, ch.code
	}
	vch, vcode := rows("verify", "new@example.com")
	if c, body := prove(m, "192.0.2.5:1", vch, "new@example.com", "verify", vcode); c != 401 {
		t.Errorf("a verify code logs a verified user in: %d %s", c, body)
	}
	// the address of an unverified user that is another by now: a verify code of the old one is refused
	_, _ = m.pool.Exec(ctx, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, uid)
	vch, vcode = rows("verify", "new@example.com")
	_, _ = m.pool.Exec(ctx, `UPDATE users SET email = 'there@example.com' WHERE id = $1`, uid)
	if c, _ := prove(m, "192.0.2.9:1", vch, "new@example.com", "verify", vcode); c != 401 {
		t.Errorf("a verify for the old address: %d", c)
	}
	_, _ = m.pool.Exec(ctx, `UPDATE users SET email = 'new@example.com', email_verified_at = now() WHERE id = $1`, uid)
	// a disabled user
	rch, rcode := rows("reset", "new@example.com")
	_, _ = m.pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid)
	if c, _ := prove(m, "192.0.2.6:1", rch, "new@example.com", "reset", rcode, "a brand new password"); c != 401 {
		t.Errorf("a reset of a disabled user: %d", c)
	}
	_, _ = m.pool.Exec(ctx, `UPDATE users SET disabled_at = NULL WHERE id = $1`, uid)
	// a reset challenge of the old address, after the address changed (no deletion in between: the binding alone)
	rch, rcode = rows("reset", "new@example.com")
	_, _ = m.pool.Exec(ctx, `UPDATE users SET email = 'moved@example.com' WHERE id = $1`, uid)
	if c, _ := prove(m, "192.0.2.7:1", rch, "new@example.com", "reset", rcode, "a brand new password"); c != 401 {
		t.Errorf("a reset for the old address: %d", c)
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.8:1", cr("moved@example.com", goodPassword)); c != 200 {
		t.Errorf("the password after a refused reset: %d", c)
	}
}

// A refused code of a known and of an unknown address run the same statements and answer the same.
//
//testhygiene:serial as every test that records the statements: under load the outbox runner's claim falls into the recording
func TestVerifyRefusalDoesNotTellWhoIsKnown(t *testing.T) {
	rec := &recorder{}
	m, b := mailedOn(t, newDB(t, rec), nil)
	signed(t, m, "known@example.com", goodPassword, true)
	ch, code := askOTP(t, m, b, "192.0.2.1:1", "known@example.com", "reset")
	post(m, "/auth/otp/verify", "192.0.2.99:1", creds{"challenge": ch, "email": "warm@example.com", "purpose": "verify", "code": "00000000"})
	var stmts [2][]string
	var bodies [2]string
	for i, email := range []string{"known@example.com", "unknown@example.com"} {
		rec.take()
		var c int
		c, bodies[i], _ = post(m, "/auth/otp/verify", "192.0.2.2:1", creds{"challenge": ch, "email": email, "purpose": "verify", "code": wrongCode(code)})
		if c != 401 {
			t.Fatal(c)
		}
		stmts[i] = rec.take()
	}
	if bodies[0] != bodies[1] || strings.Join(stmts[0], "\n") != strings.Join(stmts[1], "\n") {
		t.Errorf("%s / %s\n%v\n%v", bodies[0], bodies[1], stmts[0], stmts[1])
	}
}

// holdPasswordRow locks the password of a user until the returned function is run: a transaction that writes it waits.
func holdPasswordRow(t *testing.T, pool *pgxpool.Pool, userID string) (release func()) {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release = func() { _ = tx.Rollback(context.Background()) }
	t.Cleanup(release)
	if tag, err := tx.Exec(context.Background(), `SELECT FROM password WHERE user_id = $1 FOR UPDATE`, userID); err != nil || tag.RowsAffected() != 1 {
		t.Fatal("hold the password row:", tag, err)
	}
	return release
}

// waitForLocks returns once n sessions of the test's database wait for a lock.
func waitForLocks(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	var got int
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got == n {
			return
		}
	}
	t.Fatalf("%d sessions wait for a lock, want %d", got, n)
}

// Two codes of one user that succeed at once: exactly one reset wins and it ends the other's challenge; two users changing to one address:
// one swaps, the other gets a conflict after the proof; the address stays unique.
func TestVerifyParallelSuccesses(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	ctx := context.Background()
	signed(t, m, "ann@example.com", goodPassword, true)
	ch1, c1 := askOTP(t, m, b, "192.0.2.1:1", "ann@example.com", "reset")
	ch2, c2 := askOTP(t, m, b, "192.0.2.2:1", "ann@example.com", "reset")
	// Both are made to overlap: each is held in its transaction. The first ends every open code of the user (the other's included) and then waits
	// at the password, its last write; the second waits at the user's row, before it holds its own code: if it held it, each would delete the
	// other's, a deadlock that can spend the retry budget (409 contention).
	var uid string
	if err := m.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email ='ann@example.com'`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	release := holdPasswordRow(t, m.pool, uid)
	var wg sync.WaitGroup
	var codes [2]int
	for i, a := range [][3]string{{ch1, c1, "first new password"}, {ch2, c2, "second new password"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = prove(m, fmt.Sprintf("10.9.0.%d:1", i), a[0], "ann@example.com", "reset", a[1], a[2])
		}()
	}
	waitForLocks(t, m.pool, 2)
	var free int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT FROM otp WHERE user_id = $1 AND used_at IS NULL FOR UPDATE SKIP LOCKED) f`, uid).Scan(&free); err != nil || free != 0 {
		t.Errorf("open codes the first reset has not ended before its password: %d %v", free, err)
	}
	release()
	wg.Wait()
	// exactly one wins; the other is refused, as a code the winner ended (401), a clash (409) or a write that ran out of time on a loaded machine (503)
	if wins := slices.Index(codes[:], 200); wins < 0 || codes[1-wins] != 401 && codes[1-wins] != 409 && codes[1-wins] != 503 {
		t.Errorf("two resets: %v", codes)
	}
	var open int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM otp WHERE user_id = $1 AND used_at IS NULL`, uid).Scan(&open); err != nil || open != 0 {
		t.Errorf("codes of the user the winning reset left open: %d %v", open, err)
	}
	// changes
	id1 := signed(t, m, "u1@example.com", goodPassword, true)
	id2 := signed(t, m, "u2@example.com", goodPassword, true)
	fam1, fam2 := newUUID(), newUUID()
	var chs [2]challenge
	for i, a := range [][2]string{{id1, fam1}, {id2, fam2}} {
		chs[i] = newChallenge(8)
		if _, err := m.pool.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at)
			VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'refresh', $2, $3, '', '', now(), 'pwd', now() + interval '1 hour')`, "t"+a[0], a[1], a[0]); err != nil {
			t.Fatal(err)
		}
		if _, err := m.pool.Exec(ctx, `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, family, expires_at)
			VALUES ($1, $2, $3, 'target@example.com', 'change', $4, now() + interval '10 minutes')`, chs[i].id, chs[i].digest, a[0], a[1]); err != nil {
			t.Fatal(err)
		}
	}
	for i := range chs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = prove(m, fmt.Sprintf("10.8.0.%d:1", i), chs[i].text, "target@example.com", "change", chs[i].code)
		}()
	}
	wg.Wait()
	if wins := slices.Index(codes[:], 204); wins < 0 || codes[1-wins] != 409 && codes[1-wins] != 503 { // the other: the address is taken, or its write ran out of time
		t.Errorf("two changes to one address: %v", codes)
	}
	var n int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email ='target@example.com'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("users with the address: %d %v", n, err)
	}
}

// A stopped pool is a 503, a blocked guess costs nothing.
func TestVerifyStoppedPool(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ch := newChallenge(8)
	served(m) // the app is made over the pool while it answers
	pool.Close()
	if c, body := prove(m, "192.0.2.1:1", ch.text, "ann@example.com", "verify", ch.code); c != 503 {
		t.Errorf("%d %s", c, body)
	}
}

// Five guesses from one address at one address' email, then the sixth waits, even with the right code.
func TestVerifyGuessThrottle(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	ch, code := askOTP(t, m, b, "192.0.2.1:1", "ann@example.com", "reset")
	var got []int
	for i := 0; i < 5; i++ {
		c, _ := prove(m, "192.0.2.9:1", ch, "ann@example.com", "reset", wrongCode(code), "a brand new password")
		got = append(got, c)
	}
	c, body, h := post(m, "/auth/otp/verify", "192.0.2.9:1", creds{"challenge": ch, "email": "ann@example.com", "purpose": "reset", "code": code, "password": "a brand new password"})
	if fmt.Sprint(got) != "[401 401 401 401 401]" || c != 429 || h.Get("Retry-After") == "" {
		t.Errorf("%v then %d %s", got, c, body)
	}
}

// A challenge that belongs to no user (an unknown address, a verified one, a taken one) never completes, even with its right code.
func TestVerifyDeadRowNeverCompletes(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	for i, purpose := range []string{"verify", "reset"} {
		ch := newChallenge(8)
		if _, err := m.pool.Exec(ctx, `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, expires_at)
			VALUES ($1, $2, NULL, 'ghost@example.com', $3, now() + interval '10 minutes')`, ch.id, ch.digest, purpose); err != nil {
			t.Fatal(err)
		}
		var pw []string
		if purpose == "reset" {
			pw = []string{"a brand new password"}
		}
		if c, body := prove(m, fmt.Sprintf("192.0.2.%d:1", i+1), ch.text, "ghost@example.com", purpose, ch.code, pw...); c != 401 || !strings.Contains(body, invalidCodeBody) {
			t.Errorf("%s: %d %s", purpose, c, body)
		}
	}
	var n int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a user appeared: %d %v", n, err)
	}
}

// A code of one purpose never completes another, in every direction, and the refused presentation does not spend the challenge nor count
// a guess.
func TestVerifyPurposesAreNeverInterchangeable(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, false)
	var before string
	_ = m.pool.QueryRow(ctx, `SELECT hash FROM password WHERE user_id = $1`, uid).Scan(&before)
	type row struct {
		ch   challenge
		kind string
	}
	var rows []row
	for _, kind := range []string{"verify", "reset", "change"} {
		ch := newChallenge(8)
		if _, err := m.pool.Exec(ctx, `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, family, expires_at)
			VALUES ($1, $2, $3, 'ann@example.com', $4, gen_random_uuid()::text, now() + interval '10 minutes')`, ch.id, ch.digest, uid, kind); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row{ch, kind})
	}
	n := 0
	for _, r := range rows {
		for _, as := range []string{"verify", "reset", "change"} {
			if as == r.kind {
				continue
			}
			n++
			var pw []string
			if as == "reset" {
				pw = []string{"a brand new password"}
			}
			if c, body := prove(m, fmt.Sprintf("10.7.0.%d:1", n), r.ch.text, "ann@example.com", as, r.ch.code, pw...); c != 401 || !strings.Contains(body, invalidCodeBody) {
				t.Errorf("a %s code as %s: %d %s", r.kind, as, c, body)
			}
		}
	}
	var spent, attempts int
	var after string
	_ = m.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE used_at IS NOT NULL), coalesce(sum(attempts), 0) FROM otp`).Scan(&spent, &attempts)
	_ = m.pool.QueryRow(ctx, `SELECT hash FROM password WHERE user_id = $1`, uid).Scan(&after)
	var verified bool
	_ = m.pool.QueryRow(ctx, `SELECT email_verified_at IS NOT NULL FROM users WHERE id = $1`, uid).Scan(&verified)
	if spent != 0 || attempts != 0 || after != before || verified {
		t.Errorf("spent %d, judged %d, password changed %v, verified %v", spent, attempts, after != before, verified)
	}
}

// The guesses are limited per pair (email, address) and per address, not per challenge: guesses spread over several challenges of one
// email from one address meet the limit all the same.
func TestVerifyGuessThrottleIsPerEmail(t *testing.T) {
	t.Parallel()
	m, b := mailedModule(t, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	var chs [3]string
	var codes [3]string
	for i := range chs {
		chs[i], codes[i] = askOTP(t, m, b, fmt.Sprintf("192.0.2.%d:1", i+1), "ann@example.com", "reset")
	}
	var got []int
	for i := 0; i < 6; i++ {
		c, _ := prove(m, "192.0.2.99:1", chs[i%3], "ann@example.com", "reset", wrongCode(codes[i%3]), "a brand new password")
		got = append(got, c)
	}
	if fmt.Sprint(got) != "[401 401 401 401 401 429]" {
		t.Errorf("%v", got)
	}
}
