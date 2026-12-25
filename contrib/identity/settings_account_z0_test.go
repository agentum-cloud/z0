// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"
)

// storedRig is a tokRig whose app reads its settings from a stored table: set changes one at run time, as an administrator does.
type storedRig struct{ *tokRig }

func newStoredRig(t *testing.T, edit func(*identity.Config), send mail.Transport, opts ...identity.Option) *storedRig {
	t.Helper()
	return &storedRig{buildRig(t, rigSpec{edit: edit, send: send, opts: opts, stored: map[string]string{}})}
}

// set stores a value (JSON: a duration in milliseconds) for a key, active.
func (r *storedRig) set(t *testing.T, key, value string) {
	t.Helper()
	if _, err := r.pool.Exec(context.Background(), `INSERT INTO setting_rows (id, version, created_at, updated_at, key, value, status)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'active')
		ON CONFLICT (key) WHERE deleted_at IS NULL DO UPDATE SET value = $2, status = 'active'`, key, value); err != nil {
		t.Fatal(err)
	}
}

// settle waits for the second in which the app rereads the stored settings, for a test whose probe must not be repeated (it is throttled).
func settle() {
	time.Sleep(1500 * time.Millisecond) //testhygiene:ok the app rereads the stored settings once a second and a probe is itself counted by the throttle, so there is no probe to poll the reread with
}

// until polls f for the second the app takes to reread the stored settings, and then some.
func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

func (r *storedRig) signupStatus(t *testing.T, email, pw string) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/auth/signup", "", jsonOf(map[string]string{"email": email, "password": pw}))
	return c, out
}

// identity.signup.open: stored true opens the route, stored false closes it, with no restart; none stored is the Config field.
func TestSignupOpenIsASetting(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, func(c *identity.Config) { c.SignupOpen = false }, nil)
	if c, _ := r.signupStatus(t, "a@example.com", "correct horse battery"); c != 404 {
		t.Fatalf("the Config field closes it: %d", c)
	}
	r.set(t, "identity.signup.open", "true")
	until(t, "signup open", func() bool { c, _ := r.signupStatus(t, "a@example.com", "correct horse battery"); return c == 202 })
	r.set(t, "identity.signup.open", "false")
	until(t, "signup closed", func() bool { c, _ := r.signupStatus(t, "b@example.com", "correct horse battery"); return c == 404 })
}

// identity.throttle.window of a day holds for a day: five wrong passwords of three hours ago still stop the sixth try after the prune of the
// attempts has run, and rows older than any count are gone. With nothing stored the prune takes what is older than two hours, as ever.
func TestAThrottleWindowOfADayOutlivesThePrune(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, nil, nil)
	r.set(t, "identity.throttle.window", "86400000")
	settle()
	for i := range 5 {
		if c, _ := r.login(t, "ann@example.com", "a wrong password"); c != 401 {
			t.Fatalf("try %d: %d", i+1, c)
		}
	}
	age := func(d string) {
		t.Helper()
		if _, err := r.pool.Exec(context.Background(), `UPDATE attempt SET at = at - $1::interval`, d); err != nil {
			t.Fatal(err)
		}
	}
	prune := func(want int) {
		t.Helper()
		if err := r.m.PruneAttempts(); err != nil {
			t.Fatal(err)
		}
		if n := r.count(t, `SELECT count(*) FROM attempt`); (n > 0) != (want > 0) {
			t.Fatalf("%d attempts after the prune, want some %v", n, want > 0)
		}
	}
	age("3 hours")
	prune(1)
	if c, _ := r.login(t, "ann@example.com", "a wrong password"); c != 429 {
		t.Errorf("the sixth try inside the day: %d, want 429", c)
	}
	age("26 hours")
	prune(0)

	d := newStoredRig(t, nil, nil)
	if c, _ := d.login(t, "ann@example.com", "a wrong password"); c != 401 {
		t.Fatal(c)
	}
	if _, err := d.pool.Exec(context.Background(), `UPDATE attempt SET at = at - interval '3 hours'`); err != nil {
		t.Fatal(err)
	}
	if err := d.m.PruneAttempts(); err != nil {
		t.Fatal(err)
	}
	if n := d.count(t, `SELECT count(*) FROM attempt`); n != 0 {
		t.Errorf("%d attempts of three hours ago are left with the period of 15 minutes", n)
	}
}

// identity.login.allow_unverified, both ways, and the Config field when nothing is stored.
func TestAllowUnverifiedLoginIsASetting(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, nil, nil)
	if c, _ := r.signupStatus(t, "a@example.com", "correct horse battery"); c != 202 {
		t.Fatal(c)
	}
	if c, _ := r.login(t, "a@example.com", "correct horse battery"); c != 401 {
		t.Fatalf("unverified, none stored: %d", c)
	}
	r.set(t, "identity.login.allow_unverified", "true")
	settle() // a refused login is counted by the throttle: no polling
	if c, _ := r.login(t, "a@example.com", "correct horse battery"); c != 200 {
		t.Fatalf("unverified, stored true: %d", c)
	}
	r.set(t, "identity.login.allow_unverified", "false")
	settle()
	if c, _ := r.login(t, "a@example.com", "correct horse battery"); c != 401 {
		t.Fatalf("unverified, stored false: %d", c)
	}

	d := newStoredRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true }, nil)
	if c, _ := d.signupStatus(t, "a@example.com", "correct horse battery"); c != 202 {
		t.Fatal(c)
	}
	if c, _ := d.login(t, "a@example.com", "correct horse battery"); c != 200 {
		t.Errorf("the Config field is the default: %d", c)
	}
}

// identity.otp.ttl changes the answer and the end of the row.
func TestOTPTTLIsASetting(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, nil, nil)
	r.set(t, "identity.otp.ttl", "120000")
	until(t, "expires_in 120", func() bool {
		_, out := r.signupStatus(t, fmt.Sprintf("a%d@example.com", time.Now().UnixNano()), "correct horse battery")
		return out["expires_in"] == float64(120)
	})
	var secs float64
	if err := r.pool.QueryRow(context.Background(), `SELECT extract(epoch FROM expires_at - now()) FROM otp ORDER BY created_at DESC LIMIT 1`).Scan(&secs); err != nil || secs > 121 || secs < 100 {
		t.Errorf("the row ends in %v s: %v", secs, err)
	}
}

// identity.otp.attempts: 5 takes a fifth guess that 3 refuses.
func TestOTPAttemptsIsASetting(t *testing.T) {
	t.Parallel()
	guess := func(r *storedRig, mails inbox, email string, wrong int) int {
		ch, code := r.signup(t, mails, email, "correct horse battery")
		for range wrong {
			if c, _ := r.prove(t, ch, email, "verify", "00000000", ""); c != 401 {
				t.Fatalf("a wrong guess: %d", c)
			}
		}
		c, _ := r.prove(t, ch, email, "verify", code, "")
		return c
	}
	mails := make(inbox, 20)
	r := newStoredRig(t, nil, mails.send)
	if c := guess(r, mails, "a@example.com", 3); c != 401 {
		t.Fatalf("3 wrong guesses spend a challenge: %d", c)
	}
	r.set(t, "identity.otp.attempts", "5")
	settle()
	if c := guess(r, mails, "b@example.com", 4); c != 200 {
		t.Errorf("a fifth guess at 5 attempts: %d", c)
	}
}

// identity.otp.digits: 6 sends a 6 digit code that verifies.
func TestOTPDigitsIsASetting(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newStoredRig(t, nil, mails.send)
	ch, code := r.signup(t, mails, "a@example.com", "correct horse battery")
	if len(code) != 8 {
		t.Fatalf("the default is 8 digits: %q", code)
	}
	if c, _ := r.prove(t, ch, "a@example.com", "verify", code, ""); c != 200 {
		t.Fatalf("verify: %d", c)
	}
	r.set(t, "identity.otp.digits", "6")
	settle()
	ch, code = r.signup(t, mails, "b@example.com", "correct horse battery")
	if len(code) != 6 {
		t.Fatalf("6 digits wanted: %q", code)
	}
	if c, _ := r.prove(t, ch, "b@example.com", "verify", code, ""); c != 200 {
		t.Errorf("verify a 6 digit code: %d", c)
	}
}

// A code made at 8 digits is still good after identity.otp.digits is lowered to 6 (verify takes every length of the bounds), and the 400
// of a code outside them names the bounds, not a number.
func TestALoweredDigitsCutsNoPendingCode(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 200) // the polls below send mails nobody reads
	r := newStoredRig(t, nil, mails.send)
	ch, code := r.signup(t, mails, "a@example.com", "correct horse battery")
	if len(code) != 8 {
		t.Fatalf("the default is 8 digits: %q", code)
	}
	r.set(t, "identity.otp.digits", "6")
	r.set(t, "identity.password.min_length", "12")
	// The settings are read in one snapshot, so 12 in force (written last) says 6 digits is too: the wait polls a signup that sends nothing once
	// it is. Then one new code must have 6 digits, else the lowering never took effect and the test would say nothing.
	until(t, "12 in force", func() bool { c, _ := r.signupStatus(t, "p@example.com", "elevenchar!"); return c == 400 })
	if c, _ := r.signupStatus(t, "q@example.com", "twelve chars!"); c != 202 {
		t.Fatalf("signup after the change: %d", c)
	}
	for m := mails.next(t); ; m = mails.next(t) { // the mails of the polls come first
		if m.To == "q@example.com" {
			if len(m.Code) != 6 {
				t.Fatalf("a code made after the lowering has %d digits, want 6", len(m.Code))
			}
			break
		}
	}
	if c, out := r.prove(t, ch, "a@example.com", "verify", "1234567", ""); c != 401 {
		t.Fatalf("a wrong code of a length of the bounds is judged, not refused as malformed: %d %v", c, out)
	}
	// core's refusal now: errors[0] at /code, wrong_type, the pattern (the bounds) in its detail
	c, out := r.prove(t, ch, "a@example.com", "verify", "12345", "")
	errs, _ := out["errors"].([]any)
	var first map[string]any
	if len(errs) > 0 {
		first, _ = errs[0].(map[string]any)
	}
	if c != 400 || first["field"] != "/code" || first["code"] != "wrong_type" || !strings.Contains(fmt.Sprint(first["detail"]), "6,10") {
		t.Fatalf("a 5 digit code is malformed, at /code, and the detail names the bounds: %d %v", c, out)
	}
	if c, out := r.prove(t, ch, "a@example.com", "verify", code, ""); c != 200 {
		t.Errorf("the 8 digit code made before the change: %d %v", c, out)
	}
}

// The OpenAPI document writes the bounds of the settings (a code of 6 to 10 digits, a password of at least the floor 8), never the value
// running now.
func TestTheDocumentWritesTheBoundsOfTheSettings(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, nil, nil)
	r.set(t, "identity.otp.digits", "6")
	r.set(t, "identity.password.min_length", "12")
	// the values are read in one snapshot, so 12 in force (written last) says 6 digits is too; the document must say the bounds, not these
	until(t, "12 in force", func() bool { c, _ := r.signupStatus(t, "x@example.com", "elevenchar!"); return c == 400 })
	_, tk := r.user(t, "ann@example.com")
	c, doc, _ := r.do(t, "GET", "/openapi.json", s(tk, "access_token"), "")
	if c != 200 {
		t.Fatal(c)
	}
	b, _ := json.Marshal(doc["paths"])
	b2, _ := json.Marshal(doc["components"])
	text := string(b) + string(b2)
	for _, bad := range []string{"8-digit", "[0-9]{8}", "8 to 1024"} {
		if strings.Contains(text, bad) {
			t.Errorf("the document holds %q", bad)
		}
	}
	for _, want := range []string{"[0-9]{6,10}", `"minLength":8`, "at least 8 characters"} {
		if !strings.Contains(text, want) {
			t.Errorf("the document lacks %q", want)
		}
	}
}

// identity.otp.send_rate: 1 refuses the second send of a pair.
func TestOTPSendRateIsASetting(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newStoredRig(t, nil, mails.send)
	r.set(t, "identity.otp.send_rate", "1")
	body := jsonOf(map[string]string{"email": "a@example.com", "purpose": "reset"})
	settle()
	c1, _, _ := r.do(t, "POST", "/auth/otp", "", body)
	c2, _, _ := r.do(t, "POST", "/auth/otp", "", body)
	if c1 != 202 || c2 != 429 {
		t.Errorf("the second send of a pair at a rate of 1: %d then %d", c1, c2)
	}
}

// identity.password.min_length: 12 refuses an 11 character new password, and a stored 10 character one still logs in.
func TestPasswordMinLengthIsASetting(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true }, nil)
	if c, _ := r.signupStatus(t, "a@example.com", "tenchars!!"); c != 202 {
		t.Fatalf("10 characters at the default floor: %d", c)
	}
	r.set(t, "identity.password.min_length", "12")
	until(t, "11 characters refused", func() bool { c, _ := r.signupStatus(t, "b@example.com", "elevenchar!"); return c == 400 })
	if c, _ := r.signupStatus(t, "c@example.com", "twelve chars!"); c != 202 {
		t.Errorf("12 characters: %d", c)
	}
	if c, _ := r.login(t, "a@example.com", "tenchars!!"); c != 200 {
		t.Errorf("a stored shorter password still logs in: %d", c)
	}
}
