// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// The module's writes of a user are its own actions, claimed with Only: a person's own POST of a user is refused though every row allows it, and
// no field of a user that is the module's (the verified flag, the factors, the address, the stamp of a credential change) is set by the API.
func TestAPersonsDirectCreateOfAUserIsRefusedByTheHook(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	_, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	before := r.count(t, `SELECT count(*) FROM users`)
	for name, body := range map[string]string{
		"a user made by hand":     `{"email":"eve@example.com","email_key":"eve@example.com"}`,
		"a verified user":         `{"email":"eve@example.com","email_key":"eve@example.com","email_verified_at":"2001-01-01T00:00:00Z"}`,
		"a user with a factor":    `{"email":"eve@example.com","email_key":"eve@example.com","mfa_confirmed_at":"2001-01-01T00:00:00Z"}`,
		"a user with the stamp":   `{"email":"eve@example.com","email_key":"eve@example.com","credentials_changed_at":"2001-01-01T00:00:00Z"}`,
		"a user with a wrong key": `{"email":"eve@example.com","email_key":"EVE@example.com"}`,
	} {
		if c, out, _ := r.do(t, "POST", "/users", access, body); c < 400 || c >= 500 {
			t.Errorf("%s: %d %v, want a refusal of the Hook though every row allows it", name, c, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM users`); n != before {
		t.Errorf("%d users, was %d: the API made one", n, before)
	}
}

// A row that does not let a person create a user (here one that names both addresses: the start asks the rows with an address of its own, and a
// table with no row for the create stops the start) makes the sign-up fail LOUDLY (503, logged), the same for a new and a taken address, so the
// failure tells nothing of who exists, and nothing is made.
func TestADenyRowMakesSignupFailLoudly(t *testing.T) {
	t.Parallel()
	const denySignups = `{"key":"no-signups","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"email","in":["taken@example.com","fresh@example.com"]}]},"then":{"effect":"deny"}}`
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, identity.ShippedEntry("user", identity.Keep("own-record", "identity-writes-user", "identity-reads-users", "identity-resets-factors"), identity.Before(denySignups)))
	r.sql(t, `INSERT INTO users (id, version, created_at, updated_at, email, email_key, person) VALUES (gen_random_uuid(), 1, now(), now(), 'taken@example.com', 'taken@example.com', true)`)
	users := r.count(t, `SELECT count(*) FROM users`)
	var codes [2]int
	var details [2]any
	for i, email := range []string{"taken@example.com", "fresh@example.com"} {
		c, out, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"`+email+`","password":"my own password 1"}`)
		codes[i], details[i] = c, out["detail"]
	}
	if codes[0] != 503 || codes[1] != 503 || details[0] != details[1] {
		t.Errorf("a taken address answered %d %v, a new one %d %v: want the same 503", codes[0], details[0], codes[1], details[1])
	}
	if n := r.count(t, `SELECT count(*) FROM users`); n != users {
		t.Errorf("%d users, was %d: a refused sign-up made one", n, users)
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE purpose = 'verify'`); n != 0 {
		t.Errorf("%d challenges after a refused sign-up, want none", n)
	}
}

// Two sign-ups of one new address at the same time: one user, one create row with the user as its actor, both answers 202, no 5xx (the loser of
// the race runs again, finds the key taken and answers as a taken address does).
func TestTwoSignupsOfOneNewAddressMakeOneUser(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	var wg sync.WaitGroup
	codes := make([]int, 2) // the throttle of an address allows a few a window
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(r.srv.URL+"/auth/signup", "application/json", strings.NewReader(`{"email":"`+r.email+`","password":"`+r.pw+`"}`))
			if err != nil {
				return
			}
			codes[i] = resp.StatusCode
			_ = resp.Body.Close()
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != 202 {
			t.Errorf("sign-up %d answered %d, want 202", i, c)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = 'ann@example.com'`); n != 1 {
		t.Errorf("%d users of the address, want 1", n)
	}
	id := r.userID(t, r.email)
	r.newest(t, 0, "create", id, 1, id)
}
