// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// box is a Sender that keeps what it is given.
type box struct{ ch chan Message }

func newBox() *box { return &box{ch: make(chan Message, 200)} }

func (b *box) send(_ context.Context, m Message) error { b.ch <- m; return nil }

func (b *box) next(t *testing.T) Message {
	t.Helper()
	select {
	case m := <-b.ch:
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("no message was sent")
		return Message{}
	}
}

// none checks that nothing is sent (it waits a little: the Sender runs in a goroutine).
func (b *box) none(t *testing.T, why string) {
	t.Helper()
	select {
	case m := <-b.ch:
		t.Errorf("%s: a message was sent: %s to %s", why, m.Purpose, m.To)
	case <-time.After(200 * time.Millisecond):
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// logs captures what the module logs for the length of the test. It swaps slog.Default, so its tests stay serial: TestNoHashInOutput
// is parallel and swaps it too, and parallel tests run only after the serial ones are done.
func logs(t *testing.T) *syncBuf {
	t.Helper()
	buf := &syncBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

var challengeRe = regexp.MustCompile(`"challenge":"[A-Za-z0-9_-]{43}"`)

func shape(body string) string { return challengeRe.ReplaceAllString(body, `"challenge":"X"`) }

func challengeOf(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		Challenge string `json:"challenge"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || len(out.Challenge) != 43 || out.ExpiresIn != 600 {
		t.Fatalf("not a challenge: %s %v", body, err)
	}
	return out.Challenge
}

func otpBodyOf(email, purpose string) creds { return creds{"email": email, "purpose": purpose} }

var codeRe = regexp.MustCompile(`^[0-9]{8}$`)

// A signup of a new address sends a verify code; of a taken one, a message with no code to the address the user has. The Sender runs after
// the commit (the row is there when it is called), the answer holds the challenge and not the code, the logs hold neither.
func TestSignupSendsTheMail(t *testing.T) {
	out := logs(t)
	b := newBox()
	var m *Module
	var seen int
	m = newModule(t, newDB(t, nil), func(c *Config) {
		c.Sender = func(ctx context.Context, msg Message) error {
			if msg.Purpose == PurposeVerify { // after the commit: the row is visible from another connection
				_ = m.pool.QueryRow(ctx, `SELECT count(*) FROM identity.otp WHERE user_id IS NOT NULL`).Scan(&seen)
			}
			return b.send(ctx, msg)
		}
	})
	signed(t, m, "Taken@Example.com", goodPassword, true)
	c, body, _ := post(m, "/auth/signup", "192.0.2.1:1", cr("New@Example.com", goodPassword), "Accept-Language", "vi-VN")
	if c != 202 {
		t.Fatal(c, body)
	}
	ch := challengeOf(t, body)
	msg := b.next(t)
	if msg.To != "New@Example.com" || msg.Purpose != PurposeVerify || !codeRe.MatchString(msg.Code) || msg.ExpiresIn != 10*time.Minute || msg.Locale != "vi-VN" {
		t.Errorf("message: %+v", msg)
	}
	if seen != 1 {
		t.Errorf("the Sender ran before the commit: %d rows", seen)
	}
	if strings.Contains(body, msg.Code) {
		t.Error("the code is in the answer")
	}
	if c, body, _ = post(m, "/auth/signup", "192.0.2.2:1", cr("taken@example.com", goodPassword)); c != 202 {
		t.Fatal(c, body)
	}
	msg2 := b.next(t)
	if msg2.To != "Taken@Example.com" || msg2.Purpose != PurposeAccountExists || msg2.Code != "" {
		t.Errorf("message to the owner: %+v", msg2)
	}
	var n int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM identity.otp WHERE user_id IS NULL AND email = 'taken@example.com'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("a challenge for a taken address must have no user: %d %v", n, err)
	}
	time.Sleep(50 * time.Millisecond)
	for _, secret := range []string{msg.Code, ch} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("the logs hold %q", secret)
		}
	}
	// the table holds digests, never the code or the challenge
	var hits int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM identity.otp o WHERE o::text LIKE '%' || $1 || '%' OR o::text LIKE '%' || $2 || '%'`, msg.Code, ch).Scan(&hits); err != nil || hits != 0 {
		t.Errorf("plaintext in the table: %d %v", hits, err)
	}
}

// POST /otp answers a known and an unknown address with the same status and body shape, runs the same statements and takes the same time
// class; only the known one gets a mail; the row of an unknown one has no user.
func TestOTPDoesNotTellWhoIsKnown(t *testing.T) {
	// Not parallel (as every test that records the statements): under load the outbox runner's claim falls into the recording.
	rec := &recorder{}
	b := newBox()
	m := newModule(t, newDB(t, rec), func(c *Config) { c.Sender = b.send })
	if w := b.next(t); w.To != "warm-up@example.net" { // the sign-up newModule runs for a recorder's pool
		t.Fatalf("the warm-up mail: %+v", w)
	}
	signed(t, m, "known@example.com", goodPassword, false)
	signed(t, m, "verified@example.com", goodPassword, true)
	post(m, "/auth/otp", "192.0.2.77:1", otpBodyOf("warm@example.com", "reset")) // the first request pays for the caches
	for _, purpose := range []string{"verify", "reset"} {
		var codes []int
		var bodies []string
		var stmts [][]string
		var took []time.Duration
		for _, email := range []string{"known@example.com", "unknown@example.com", "verified@example.com"} {
			rec.take()
			start := time.Now()
			c, body, _ := post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf(email, purpose))
			took = append(took, time.Since(start))
			codes, bodies, stmts = append(codes, c), append(bodies, shape(body)), append(stmts, rec.take())
		}
		for i := 1; i < 3; i++ {
			if codes[i] != 202 || codes[0] != 202 || bodies[i] != bodies[0] || !strings.Contains(bodies[0], `"expires_in":600`) {
				t.Errorf("%s: %v %v", purpose, codes, bodies)
			}
			if strings.Join(stmts[i], "\n") != strings.Join(stmts[0], "\n") {
				t.Errorf("%s: the statements differ:\n%s\n--\n%s", purpose, strings.Join(stmts[0], "\n"), strings.Join(stmts[i], "\n"))
			}
			if (took[0]*4 < took[i] || took[i]*4 < took[0]) && (took[0]-took[i] > 20*time.Millisecond || took[i]-took[0] > 20*time.Millisecond) {
				t.Errorf("%s: %v", purpose, took)
			}
		}
		msg := b.next(t) // the known address
		if msg.To != "known@example.com" || msg.Purpose != purpose || !codeRe.MatchString(msg.Code) {
			t.Errorf("%s: %+v", purpose, msg)
		}
		if purpose == "reset" { // a reset is for a verified user too
			if m2 := b.next(t); m2.To != "verified@example.com" || m2.Purpose != "reset" {
				t.Errorf("reset of a verified user: %+v", m2)
			}
		}
		b.none(t, "unknown and verified addresses for "+purpose)
	}
	var n int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM identity.otp WHERE user_id IS NULL`).Scan(&n); err != nil || n != 4 {
		t.Errorf("rows with no user: %d %v, want warm-up, unknown x2 and verified x1 for verify", n, err)
	}
	for _, bad := range []any{otpBodyOf("known@example.com", "login"), otpBodyOf("known@example.com", ""), otpBodyOf("known@example.com", "change"), otpBodyOf("nope", "reset"), rawJSON(`{"email":"a@b.co","purpose":"reset","x":1}`)} {
		if c, body, _ := post(m, "/auth/otp", "192.0.2.9:1", bad); c != 400 {
			t.Errorf("%v: %d %s", bad, c, body)
		}
	}
}

// Sends are throttled by (email, address) 5 an hour and by email 20 an hour, the same for a known and an unknown address; a later send
// never takes an earlier code away.
func TestOTPSendThrottle(t *testing.T) {
	t.Parallel()
	b := newBox()
	m := newModule(t, newDB(t, nil), func(c *Config) { c.Sender = b.send })
	signed(t, m, "known@example.com", goodPassword, false)
	var first string
	for _, email := range []string{"known@example.com", "unknown@example.com"} {
		var got []int
		var last string
		for i := 0; i < 7; i++ {
			c, body, h := post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf(email, "reset"))
			got = append(got, c)
			if c == 429 {
				if h.Get("Retry-After") == "" || !strings.Contains(body, "too_many_attempts") {
					t.Errorf("%s: %s %v", email, body, h)
				}
				last = shape(body)
			}
			if c == 202 && email == "known@example.com" && first == "" {
				first = challengeOf(t, body)
			}
		}
		if fmt.Sprint(got) != "[202 202 202 202 202 429 429]" || last == "" {
			t.Errorf("%s: %v", email, got)
		}
	}
	// the other address is not blocked by the first, and a later send does not touch the earlier code
	if c, body, _ := post(m, "/auth/otp", "192.0.2.2:1", otpBodyOf("known@example.com", "reset")); c != 202 {
		t.Fatal(c, body)
	}
	var open, attempts int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE used_at IS NULL AND expires_at > now()), max(attempts) FROM identity.otp WHERE email = 'known@example.com'`).Scan(&open, &attempts); err != nil || open != 6 || attempts != 0 {
		t.Errorf("open codes %d attempts %d %v: a later send must keep the earlier ones", open, attempts, err)
	}
	// 20 an hour for one email, whoever asks: addresses 10.0.0.1.. 12 more (8 attempts are counted already, the blocked ones too)
	for i := 0; i < 12; i++ {
		if c, body, _ := post(m, "/auth/otp", fmt.Sprintf("198.51.100.%d:1", i), otpBodyOf("known@example.com", "reset")); c != 202 {
			t.Fatalf("send %d: %d %s", i, c, body)
		}
	}
	if c, _, _ := post(m, "/auth/otp", "203.0.113.7:1", otpBodyOf("known@example.com", "reset")); c != 429 {
		t.Errorf("the 21st send of an hour: %d", c)
	}
	if c, _, _ := post(m, "/auth/otp", "203.0.113.7:1", otpBodyOf("unknown@example.com", "reset")); c != 202 {
		t.Errorf("another email is not blocked: %d", c)
	}
	// signup shares the budget of sends: 5 an hour for one pair
	for i := 0; i < 5; i++ {
		post(m, "/auth/signup", "192.0.2.50:1", cr("sx@example.com", goodPassword))
	}
	if c, _, _ := post(m, "/auth/signup", "192.0.2.50:1", cr("sx@example.com", goodPassword)); c != 429 {
		t.Errorf("the 6th signup of a pair: %d", c)
	}
}

// A Sender that blocks, fails or panics changes nothing in the answer; a Sender that is nil sends nothing; past the slots the mail is
// dropped and the answer stays 202; the logs hold no code and no address.
func TestSenderCannotChangeTheAnswer(t *testing.T) {
	out := logs(t)
	release := make(chan struct{})
	var mode sync.Map
	m := newModule(t, newDB(t, nil), func(c *Config) {
		c.Sender = func(ctx context.Context, msg Message) error {
			switch v, _ := mode.Load("mode"); v {
			case "block":
				<-release
			case "fail":
				return errors.New("smtp down")
			case "panic":
				panic("boom")
			}
			return nil
		}
	})
	t.Cleanup(func() { close(release) })
	signed(t, m, "known@example.com", goodPassword, false)
	var bodies []string
	for i, md := range []string{"ok", "fail", "panic", "block"} {
		mode.Store("mode", md)
		start := time.Now()
		c, body, _ := post(m, "/auth/otp", fmt.Sprintf("192.0.2.%d:1", i+1), otpBodyOf("known@example.com", "reset"))
		if c != 202 || time.Since(start) > 2*time.Second {
			t.Errorf("%s: %d in %v", md, c, time.Since(start))
		}
		bodies = append(bodies, shape(body))
	}
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] || bodies[2] != bodies[3] {
		t.Errorf("answers differ: %v", bodies)
	}
	// 70 mails with the Sender blocked: the slots are 64, the rest is dropped, every answer is 202
	for i := 0; i < 70; i++ {
		email := fmt.Sprintf("u%d@example.com", i)
		signed(t, m, email, goodPassword, false)
		if c, body, _ := post(m, "/auth/otp", fmt.Sprintf("10.1.%d.1:1", i), otpBodyOf(email, "reset")); c != 202 {
			t.Fatalf("%d %s", c, body)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if !strings.Contains(out.String(), "too slow") {
		t.Error("a dropped message must be logged")
	}
	if strings.Contains(out.String(), "known@example.com") || regexp.MustCompile(`\b[0-9]{8}\b`).MatchString(out.String()) {
		t.Errorf("the logs hold an address or a code (a Sender's own error text is its business, not ours): %s", out.String())
	}
}

// A stopped pool answers 503 and sends nothing: a challenge that was not committed is never mailed.
func TestOTPStoppedPool(t *testing.T) {
	t.Parallel()
	b := newBox()
	pool := newDB(t, nil)
	m := newModule(t, pool, func(c *Config) { c.Sender = b.send })
	signed(t, m, "known@example.com", goodPassword, false)
	appCtx(m) // the app a sign-up writes through is made before the pool stops
	pool.Close()
	if c, body, _ := post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf("known@example.com", "reset")); c != 503 {
		t.Errorf("otp: %d %s", c, body)
	}
	if c, body, _ := post(m, "/auth/signup", "192.0.2.1:1", cr("n@example.com", goodPassword)); c != 503 {
		t.Errorf("signup: %d %s", c, body)
	}
	b.none(t, "a stopped pool")
}

// A Sender that is nil: the challenge is made, nothing is sent, nothing panics.
func TestNoSender(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "known@example.com", goodPassword, false)
	if c, body, _ := post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf("known@example.com", "reset")); c != 202 {
		t.Errorf("%d %s", c, body)
	}
}

// The proof of an address clears a password set before it and revokes every token and key of the user: a stranger who signed up with the
// address (and logged in where that is allowed) keeps nothing.
func TestMarkVerifiedClearsWhatWasSetBefore(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	id := signed(t, m, "victim@example.com", "the strangers password", false)
	if _, err := m.loginPair(ctx, id, "pwd"); err != nil {
		t.Fatal(err)
	}
	if changed, err := m.MarkVerified(appCtx(m), id, false); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	var live, pw int
	if err := m.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM identity.token WHERE actor = $1 AND revoked_at IS NULL), (SELECT count(*) FROM identity.password WHERE user_id = $1)`, id).Scan(&live, &pw); err != nil || live != 0 || pw != 0 {
		t.Errorf("live tokens %d, passwords %d %v", live, pw, err)
	}
	// a user who is verified already keeps what they have
	id2 := signed(t, m, "owner@example.com", goodPassword, true)
	if changed, err := m.MarkVerified(appCtx(m), id2, false); err != nil || changed {
		t.Fatalf("%v %v", changed, err)
	}
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM identity.password WHERE user_id = $1`, id2).Scan(&pw); err != nil || pw != 1 {
		t.Errorf("the password of a verified user: %d %v", pw, err)
	}
}

// The proof through the challenge of the sign-up keeps the password it set, and the tokens; the sign-up of a new address makes exactly
// one such challenge, a taken address none, and /otp and /email never do.
func TestSignupChallengeKeepsThePassword(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	id := signed(t, m, "owner@example.com", goodPassword, false)
	if _, err := m.loginPair(ctx, id, "pwd"); err != nil {
		t.Fatal(err)
	}
	if changed, err := m.MarkVerified(appCtx(m), id, true); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	var live, pw int
	if err := m.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM identity.token WHERE actor = $1 AND revoked_at IS NULL), (SELECT count(*) FROM identity.password WHERE user_id = $1)`, id).Scan(&live, &pw); err != nil || live != 2 || pw != 1 {
		t.Errorf("live tokens %d, passwords %d %v", live, pw, err)
	}
	post(m, "/auth/signup", "192.0.2.1:1", cr("new@example.com", goodPassword))
	post(m, "/auth/signup", "192.0.2.2:1", cr("new@example.com", goodPassword)) // taken now
	post(m, "/auth/otp", "192.0.2.3:1", otpBodyOf("new@example.com", "verify"))
	var n, withUser int
	if err := m.pool.QueryRow(ctx, `SELECT count(*), count(user_id) FROM identity.otp WHERE signup`).Scan(&n, &withUser); err != nil || n != 1 || withUser != 1 {
		t.Errorf("signup challenges %d, with a user %d %v", n, withUser, err)
	}
}

// A disabled or deleted user gets no code, and the answer is the same; a long Accept-Language is cut.
func TestOTPSkipsDisabledAndDeleted(t *testing.T) {
	t.Parallel()
	b := newBox()
	m := newModule(t, newDB(t, nil), func(c *Config) { c.Sender = b.send })
	ctx := context.Background()
	signed(t, m, "off@example.com", goodPassword, true)
	signed(t, m, "gone@example.com", goodPassword, true)
	signed(t, m, "on@example.com", goodPassword, true)
	if _, err := m.pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE email = 'off@example.com'`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pool.Exec(ctx, `UPDATE users SET deleted_at = now() WHERE email = 'gone@example.com'`); err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{"off@example.com", "gone@example.com"} {
		if c, body, _ := post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf(e, "reset")); c != 202 {
			t.Errorf("%s: %d %s", e, c, body)
		}
		b.none(t, e)
	}
	post(m, "/auth/otp", "192.0.2.2:1", otpBodyOf("on@example.com", "reset"), "Accept-Language", strings.Repeat("x", 300))
	if msg := b.next(t); len(msg.Locale) != 100 {
		t.Errorf("locale of %d bytes", len(msg.Locale))
	}
}

// One address may send 50 codes in 15 minutes to anyone; the budget of sends is shared by /signup and /otp for one pair.
func TestOTPAddressBudgetAndSharedPair(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	for i := 0; i < 50; i++ {
		if c, body, _ := post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf(fmt.Sprintf("n%d@example.com", i), "reset")); c != 202 {
			t.Fatalf("send %d: %d %s", i, c, body)
		}
	}
	if c, _, _ := post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf("n50@example.com", "reset")); c != 429 {
		t.Errorf("the 51st send of an address: %d", c)
	}
	for i := 0; i < 5; i++ {
		post(m, "/auth/otp", "192.0.2.2:1", otpBodyOf("shared@example.com", "reset"))
	}
	if c, _, _ := post(m, "/auth/signup", "192.0.2.2:1", cr("shared@example.com", goodPassword)); c != 429 {
		t.Errorf("a signup after five sends of the pair: %d", c)
	}
}

// The code is 8 digits whatever the number (leading zeros kept), the challenge 43 characters, and no two are alike.
func TestNewChallenge(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 3000; i++ {
		c := newChallenge(8)
		if !codeRe.MatchString(c.code) || len(c.text) != 43 || seen[c.text] || len(c.id) != 32 || len(c.digest) != 32 {
			t.Fatalf("%+v", c)
		}
		seen[c.text] = true
	}
}

// The proof of an unverified address ends every open challenge of the user (a change that an attacker's session opened, a reset); the
// sign-up's own proof leaves them.
func TestProofDeletesOpenChallenges(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	open := func(id string) (n int) {
		if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM identity.otp WHERE user_id = $1 AND used_at IS NULL`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, signup := range []bool{false, true} {
		email := fmt.Sprintf("u%v@example.com", signup)
		id := signed(t, m, email, goodPassword, false)
		post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf(email, "reset"))
		post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf(email, "verify"))
		if _, err := m.pool.Exec(ctx, `INSERT INTO identity.otp (id_digest, code_digest, user_id, email, purpose, family, expires_at)
			VALUES (sha256(('a' || $1::text)::bytea), sha256('b'), $1::uuid, 'x@example.com', 'change', gen_random_uuid(), now() + interval '10 minutes')`, id); err != nil {
			t.Fatal(err)
		}
		if n := open(id); n != 3 {
			t.Fatalf("open challenges %d", n)
		}
		if _, err := m.MarkVerified(appCtx(m), id, signup); err != nil {
			t.Fatal(err)
		}
		if n := open(id); (n == 0) == signup {
			t.Errorf("signup=%v: %d open challenges after the proof", signup, n)
		}
	}
}
