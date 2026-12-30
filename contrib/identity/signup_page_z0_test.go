// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"
)

// The door of an application: who may make an account at the pages, and what the pages say to whoever comes for the first time.

// newEntryRig is an app with pages, mail and a client door in the mode given, which is the client of its pages when named.
func newEntryRig(t *testing.T, mode string, named bool) (*pagesRig, *invRig) {
	t.Helper()
	mails := make(inbox, 40)
	var opts []identity.Option
	if named {
		opts = append(opts, identity.WithPagesClient("door"))
	}
	p := newPagesRig(t, rigSpec{send: mails.send, opts: opts})
	addModeClient(t, p.pool, "door", mode)
	return p, &invRig{tokRig: p.tokRig, mails: mails}
}

// setMode writes the mode of the client door, as an admin's patch does.
func (r *invRig) setMode(t *testing.T, mode string) {
	t.Helper()
	r.sql(t, `UPDATE oauth_clients SET signup_mode = nullif($1, '') WHERE client_id = 'door'`, mode)
}

var signupLink = regexp.MustCompile(`id="signup_link" href="([^"]*)"`)

// apply sends the first form of the page of an account: an address and a password.
func (b *tab) apply(t *testing.T, request, email, password string, hdr ...string) answer {
	t.Helper()
	return b.form(t, "/signup", url.Values{"request": {request}, "username": {email}, "password": {password}}, hdr...)
}

const wantsAccount = "a password of my own"

// Where the client of the pages is open, the sign-in says so, and a visitor makes an account: an address and a password, then the code of the mail, and they
// are in, at the page they came for. The password then signs in alone. A code that is wrong stays in its field, and a password or an address that is refused is
// said at its own, the address kept.
func TestAVisitorMakesAnAccountAtThePages(t *testing.T) {
	t.Parallel()
	p, r := newEntryRig(t, "open", true)
	const email, from = "mai@example.com", "/app/x?y=1"
	b := p.tab()
	a := b.open(t, "/login?return="+url.QueryEscape(from))
	link := signupLink.FindStringSubmatch(a.body)
	if link == nil || link[1] != "/signup?request=%2Fapp%2Fx%3Fy%3D1" || strings.Contains(a.body, `id="first_time"`) {
		t.Fatalf("the sign-in of an open client: %s", a.body)
	}
	if a = b.open(t, link[1]); a.code != 200 || !strings.Contains(a.body, "Create an account") || !strings.Contains(a.body, `autocomplete="new-password"`) || one(t, hiddenRequest, a.body) != from {
		t.Fatalf("the page: %d %s", a.code, a.body)
	}
	if a = b.apply(t, from, "no address", wantsAccount); a.code != 400 || faultAt(t, a, "username") == "" || !strings.Contains(a.body, `value="no address"`) {
		t.Errorf("what is no address: %d %s", a.code, a.body)
	}
	for _, bad := range []string{"", "short", "mai12345", "2026MAI2026"} {
		if a = b.apply(t, from, email, bad); a.code != 400 || faultAt(t, a, "password") == "" || !strings.Contains(a.body, `value="`+email+`"`) {
			t.Errorf("the password %q: %d %s", bad, a.code, a.body)
		}
	}
	if n := r.users(t, email); n != 0 {
		t.Fatalf("a refused form made %d users", n)
	}
	a = b.apply(t, from, email, wantsAccount)
	const sent = "/signup?request=%2Fapp%2Fx%3Fy%3D1&sent=1"
	if a.code != 303 || a.to != sent || b.cookies[sessionCookie] != "" {
		t.Fatalf("the first form: %d %q %s", a.code, a.to, a.body)
	}
	code := r.mails.next(t)
	if code.To != email || code.Purpose != identity.PurposeVerify {
		t.Fatalf("the mail: %+v", code)
	}
	a = b.open(t, a.to)
	challenge := one(t, pageCode, a.body)
	if a.code != 200 || !strings.Contains(a.body, `value="`+email+`" readonly`) || !strings.Contains(a.body, `autocomplete="one-time-code"`) {
		t.Fatalf("the page of the code: %d %s", a.code, a.body)
	}
	if other := p.tab().open(t, sent); other.code != 200 || strings.Contains(other.body, email) || strings.Contains(other.body, `name="challenge"`) {
		t.Errorf("its address in another browser: %d %s", other.code, other.body)
	}
	prove := func(typed string) answer {
		return b.form(t, "/signup?sent=1", url.Values{"request": {from}, "challenge": {challenge}, "username": {email}, "code": {typed}})
	}
	if a = prove("00000000"); a.code != 401 || faultAt(t, a, "code") == "" || !strings.Contains(a.body, `value="00000000"`) || b.cookies[sessionCookie] != "" {
		t.Errorf("a wrong code: %d %s", a.code, a.body)
	}
	if a = prove(code.Code[:4] + " " + code.Code[4:]); a.code != 303 || a.to != from || b.cookies["__Host-z0_signup"] != "" {
		t.Fatalf("the code: %d %q %s", a.code, a.to, a.body)
	}
	b.in(t, "after the code of the sign-up")
	if a = b.open(t, "/app/who"); !strings.Contains(a.body, email) || !strings.Contains(a.body, `"email"`) {
		t.Errorf("who is in: %s", a.body)
	}
	if a = prove(code.Code); a.code != 401 {
		t.Errorf("the code a second time: %d", a.code)
	}
	again := p.tab()
	again.open(t, "/login?return=%2Fapp")
	if a = again.form(t, "/login", url.Values{"request": {"/app"}, "username": {email}, "password": {wantsAccount}}); a.code != 303 || a.to != "/app" {
		t.Errorf("the password by itself: %d %s", a.code, a.body)
	}
}

// Only a client that an admin has set open lets a visitor make an account, and only the client the application named, or that of the authorization request:
// a closed one, one by invitation, one with no mode, one that is not named, one that is not there and one that the address or the form asks for do not. The
// sign-in then has no word of it and tells how a password is got, and the page is a 404 with the look of the others, on opening and on sending.
// Law: Accounts.open_is_a_word
// Law: Accounts.account_through_admitted_door
func TestNoAccountIsMadeThroughAClientThatIsNotOpen(t *testing.T) {
	t.Parallel()
	p, r := newEntryRig(t, "closed", true)
	unnamed, u := newEntryRig(t, "open", false)
	shut := func(what string, p *pagesRig, r *invRig, request string, more url.Values) {
		t.Helper()
		b := p.tab()
		if a := b.open(t, "/login?return=%2Fapp"); strings.Contains(a.body, "signup") || strings.Contains(a.body, "Create an account") || !strings.Contains(a.body, `id="first_time"`) || !strings.Contains(a.body, "invitation email") || !strings.Contains(a.body, "existing account") || !strings.Contains(a.body, "<title>Login Form") || !strings.Contains(a.body, "<h1>Sign in</h1>") {
			t.Errorf("%s: the sign-in speaks of an account: %s", what, a.body)
		}
		q := url.Values{"request": {request}}
		for k, v := range more {
			q[k] = v
		}
		for step, a := range map[string]answer{
			"opened": b.open(t, "/signup?"+q.Encode()), "opened after a code": b.open(t, "/signup?sent=1&"+q.Encode()),
			"sent":          b.form(t, "/signup?"+q.Encode(), url.Values{"request": {request}, "username": {"eve@example.com"}, "password": {wantsAccount}, "client_id": {"rig-signup-open"}}),
			"the code sent": b.form(t, "/signup", url.Values{"request": {request}, "challenge": {strings.Repeat("a", 43)}, "username": {"eve@example.com"}, "code": {"12345678"}}),
		} {
			if a.code != 404 || !strings.Contains(a.body, "This did not work") || !strings.Contains(a.body, `<p class="app">`) || a.h.Get("X-Frame-Options") != "DENY" {
				t.Errorf("%s, %s: %d %s", what, step, a.code, a.body)
			}
		}
		if n := r.users(t, "eve@example.com"); n != 0 {
			t.Errorf("%s: %d accounts", what, n)
		}
	}
	for _, mode := range []string{"closed", "invitation_only", ""} {
		r.setMode(t, mode)
		shut("the mode "+mode, p, r, "/app", nil)
	}
	r.sql(t, `UPDATE oauth_clients SET signup_mode = 'open', deleted_at = now() WHERE client_id = 'door'`)
	shut("a client that was deleted", p, r, "/app", nil)
	shut("no client named, an open one asked for", unnamed, u, "/app", url.Values{"client_id": {"door"}, "client": {"door"}})
	shut("a request that is none", unnamed, u, "no-such-request", nil)
	shut("another site", unnamed, u, "//evil.example/app", nil)

	// the client of an authorization request, whatever the pages have
	for mode, open := range map[string]bool{"open": true, "invitation_only": false} {
		u.sql(t, `UPDATE oauth_clients SET allowed_scopes = 'openid', signup_mode = $1 WHERE client_id = 'door'`, mode)
		b := unnamed.tab()
		a := b.open(t, "/authorize?"+url.Values{"response_type": {"code"}, "client_id": {"door"}, "redirect_uri": {"https://app.example.com/cb"}, "scope": {"openid"}, "state": {"s"}, "code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}}.Encode())
		if a.code != 303 || !strings.HasPrefix(a.to, "/login?request=") {
			t.Fatalf("the authorization request: %d %q %s", a.code, a.to, a.body)
		}
		request, _ := url.QueryUnescape(strings.TrimPrefix(a.to, "/login?request="))
		if a = b.open(t, a.to); (signupLink.FindString(a.body) != "") != open {
			t.Errorf("the sign-in for a client that is %s: %s", mode, a.body)
		}
		if a = b.open(t, "/signup?request="+url.QueryEscape(request)); (a.code == 200) != open {
			t.Errorf("the page for a client that is %s: %d", mode, a.code)
		}
		if !open {
			continue
		}
		if a = b.apply(t, request, "minh@example.com", wantsAccount); a.code != 303 {
			t.Fatalf("the first form: %d %s", a.code, a.body)
		}
		code := u.mails.next(t)
		a = b.open(t, a.to)
		a = b.form(t, "/signup", url.Values{"request": {request}, "challenge": {one(t, pageCode, a.body)}, "username": {"minh@example.com"}, "code": {code.Code}})
		if a.code != 303 || !strings.HasPrefix(a.to, "/consent?request=") || b.cookies[sessionCookie] == "" {
			t.Errorf("the code goes on with the request: %d %q %s", a.code, a.to, a.body)
		}
	}
}

// The client is read at each step: one that an admin closes between the page and its form, or between the form and the code, lets nobody through, the code is not
// spent and no address is proved; open again, the same code opens.
// Law: Accounts.verify_reads_door
func TestAClientThatIsClosedBetweenThePageAndTheCode(t *testing.T) {
	t.Parallel()
	p, r := newEntryRig(t, "open", true)
	b := p.tab()
	b.open(t, "/signup")
	r.setMode(t, "invitation_only")
	if a := b.apply(t, "/app", "mai@example.com", wantsAccount); a.code != 404 || r.users(t, "mai@example.com") != 0 {
		t.Errorf("closed before the form: %d", a.code)
	}
	r.setMode(t, "open")
	a := b.apply(t, "/app", "mai@example.com", wantsAccount)
	code := r.mails.next(t)
	a = b.open(t, a.to)
	form := url.Values{"request": {"/app"}, "challenge": {one(t, pageCode, a.body)}, "username": {"mai@example.com"}, "code": {code.Code}}
	r.setMode(t, "closed")
	if a = b.form(t, "/signup", form); a.code != 404 || b.cookies[sessionCookie] != "" || r.count(t, `SELECT count(*) FROM users WHERE email = 'mai@example.com' AND email_verified_at IS NOT NULL`) != 0 {
		t.Errorf("closed before the code: %d %s", a.code, a.body)
	}
	r.setMode(t, "open")
	if a = b.form(t, "/signup", form); a.code != 303 || a.to != "/app" || b.cookies[sessionCookie] == "" {
		t.Errorf("open again: %d %q %s", a.code, a.to, a.body)
	}
}

// The pages do not tell a taken address from a new one: the same answers and the same bytes, but for the address and the two tokens of the browser, for an
// address that nobody has, one with an account, one that nobody proved and one that is disabled, at the form, at the page of the code and after a wrong code. The
// owner of the taken address is told by a mail, which has no code.
func TestThePageOfAnAccountTellsNothingOfATakenAddress(t *testing.T) {
	t.Parallel()
	p, r := newEntryRig(t, "open", true)
	r.user(t, "taken@example.com")
	r.user(t, "wrong@example.com")
	r.sql(t, `UPDATE users SET disabled_at = now() WHERE email = 'wrong@example.com'`)
	if c, _ := r.signupVia(t, "unpro@example.com", rigClientID); c != 202 {
		t.Fatal(c)
	}
	for range 3 {
		r.mails.next(t)
	}
	shown := map[string][]string{}
	for _, email := range []string{"fresh@example.com", "taken@example.com", "unpro@example.com", "wrong@example.com"} {
		b := p.tab()
		b.open(t, "/signup")
		seen := func(a answer) string {
			head := a.h.Clone()
			for _, h := range []string{"Date", "Set-Cookie", "X-Request-Id"} {
				head.Del(h)
			}
			cookies := ""
			for _, c := range a.h.Values("Set-Cookie") {
				cookies += regexp.MustCompile(`=[^;]*;`).ReplaceAllString(c, ";")
			}
			if cookies == "" && a.h.Get("Set-Cookie") != "" {
				t.Error("a cookie that was not read")
			}
			return strings.ReplaceAll(pageTokens.ReplaceAllString(a.body, "$1"), email, "") + a.to + cookies + mapText(head) + string(rune('0'+a.code/100))
		}
		a := b.apply(t, "/app", email, wantsAccount)
		shown[email] = append(shown[email], seen(a))
		a = b.open(t, a.to)
		shown[email] = append(shown[email], seen(a))
		a = b.form(t, "/signup", url.Values{"request": {"/app"}, "challenge": {one(t, pageCode, a.body)}, "username": {email}, "code": {"00000000"}})
		shown[email] = append(shown[email], seen(a))
	}
	for email, got := range shown {
		for i, want := range shown["fresh@example.com"] {
			if got[i] != want {
				t.Errorf("step %d tells %s from a new address:\n%s\n%s", i+1, email, got[i], want)
			}
		}
	}
	mailed := map[string]string{}
	for range 4 {
		m := r.mails.next(t)
		mailed[m.To] = m.Purpose
		if (m.Code != "") != (m.Purpose == identity.PurposeVerify) {
			t.Errorf("the mail %+v", m.Purpose)
		}
	}
	if mailed["fresh@example.com"] != identity.PurposeVerify || mailed["taken@example.com"] != identity.PurposeAccountExists {
		t.Errorf("the mails: %v", mailed)
	}
}

// mapText is a map of headers as one text, in an order.
func mapText(h map[string][]string) string {
	var lines []string
	for k, v := range h {
		lines = append(lines, k+":"+strings.Join(v, ","))
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// The forms of the page are the browser's own: one with no token or another's, and one that another site sends, make nothing. Where to go afterwards is judged
// at the end too, and too many tries are told to wait, with the address kept.
func TestTheFormsOfASignUpAreThePagesOwn(t *testing.T) {
	t.Parallel()
	p, r := newEntryRig(t, "open", true)
	b := p.tab()
	b.open(t, "/signup")
	form := url.Values{"request": {"/app"}, "username": {"eve@example.com"}, "password": {wantsAccount}}
	if a := b.form(t, "/signup", url.Values{"request": {"/app"}, "username": {"eve@example.com"}, "password": {wantsAccount}, "csrf": {"x"}}); a.code != 400 {
		t.Errorf("a form with no token of its own: %d", a.code)
	}
	for _, site := range []string{"cross-site", "same-site"} {
		if a := b.form(t, "/signup", form, "Sec-Fetch-Site", site, "Origin", "https://evil.example"); a.code != 403 {
			t.Errorf("a form of another site (%s): %d", site, a.code)
		}
	}
	if n := r.users(t, "eve@example.com"); n != 0 {
		t.Fatalf("%d accounts were made", n)
	}
	r.mails.none(t, "a mail for a form that was refused")
	for _, to := range []string{"//evil.example/app", "/app/../x", "https://evil.example"} {
		a := b.apply(t, to, "mai"+string(rune('a'+len(to)%26))+"@example.com", wantsAccount)
		if to == "https://evil.example" { // no address of the application, and no authorization request
			if a.code != 404 {
				t.Errorf("%s: %d %q", to, a.code, a.to)
			}
			continue
		}
		m := r.mails.next(t)
		page := b.open(t, a.to)
		if a = b.form(t, "/signup", url.Values{"request": {to}, "challenge": {one(t, pageCode, page.body)}, "username": {m.To}, "code": {m.Code}}); a.code != 303 || a.to != "/app" {
			t.Errorf("a sign-up that returns to %s: %d %q", to, a.code, a.to)
		}
	}
	var a answer
	for range 30 {
		if a = b.send(t, "POST", "/signup", "application/x-www-form-urlencoded", url.Values{"csrf": {b.cookies[csrfCookie]}, "request": {"/app"}, "username": {"eve@example.com"}, "password": {wantsAccount}}.Encode(), "Sec-Fetch-Site", "same-origin"); a.code == 429 {
			break
		}
	}
	if a.code != 429 || a.h.Get("Retry-After") == "" || !strings.Contains(a.body, "Too many tries.") || !strings.Contains(a.body, `value="eve@example.com"`) {
		t.Errorf("many tries: %d %s", a.code, a.body)
	}
}

// Where the rows of session want more than a code of a mail, the account is ready and nobody is in: the person goes on to the sign-in, whose address is filled in.
func TestASignUpWhereACodeOfAMailIsNoSignIn(t *testing.T) {
	t.Parallel()
	p, r := newEntryRig(t, "open", true)
	setTable(t, p.srv.URL, "session", rowsTable("", `{"key":"no-mail","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},{"field":"$request.amr","has":"email"}]},"then":{"effect":"deny"}}`, allowAllRow))
	b := p.tab()
	b.open(t, "/signup")
	a := b.apply(t, "/app/x", "mai@example.com", wantsAccount)
	code := r.mails.next(t)
	a = b.open(t, a.to)
	a = b.form(t, "/signup", url.Values{"request": {"/app/x"}, "challenge": {one(t, pageCode, a.body)}, "username": {"mai@example.com"}, "code": {code.Code}})
	if a.code != 303 || a.to != "/login?return=%2Fapp%2Fx&notice=signup" || b.cookies[sessionCookie] != "" {
		t.Fatalf("the code: %d %q %s", a.code, a.to, a.body)
	}
	if a = b.open(t, a.to); !strings.Contains(a.body, "Your account is ready.") || !strings.Contains(a.body, `value="mai@example.com"`) {
		t.Errorf("the sign-in after it: %s", a.body)
	}
	if a = b.form(t, "/login", url.Values{"request": {"/app/x"}, "username": {"mai@example.com"}, "password": {wantsAccount}}); a.code != 303 || a.to != "/app/x" {
		t.Errorf("the password: %d %s", a.code, a.body)
	}
}

// After an invitation and after a new password the sign-in has the address, in this browser, for the page they lead to and no other.
func TestTheSignInHasTheAddressOfWhoJustChoseAPassword(t *testing.T) {
	t.Parallel()
	_, r := newFormsRig(t)
	p := &pagesRig{tokRig: r.tokRig}
	_, token := r.invite(t, "bob@example.com")
	b := p.tab()
	b.open(t, "/invitation?token="+url.QueryEscape(token)+"&client_id=web")
	a := b.form(t, "/invitation", url.Values{"token": {token}, "client_id": {"web"}, "password": {wantsAccount}})
	if a.code != 303 || strings.Contains(a.to, "bob") {
		t.Fatalf("the accept: %d %q %s", a.code, a.to, a.body)
	}
	filled := `value="bob@example.com" required`
	if in := b.open(t, a.to); !strings.Contains(in.body, filled) || !strings.Contains(in.body, `aria-describedby="notice" autofocus`) || strings.Contains(in.body, `id="first_time"`) {
		t.Errorf("the sign-in after an invitation: %s", in.body)
	}
	for what, page := range map[string]answer{"another sign-in": b.open(t, "/login?return=%2Fapp"), "another browser": p.tab().open(t, a.to)} {
		if strings.Contains(page.body, "bob@example.com") {
			t.Errorf("%s has the address: %s", what, page.body)
		}
	}
	b.cookies["__Host-z0_address"] = "PGI+"
	if in := b.open(t, a.to); in.code != 200 || !strings.Contains(in.body, `value="" required`) {
		t.Errorf("a cookie that holds no address: %s", in.body)
	}
}

// The mail of an invitation says who invites, their name when a mail may say it and their address when not, because the module's rows let the invitation, and
// nothing else, see who made it. A table of user without that row names nobody.
func TestTheMailOfAnInvitationNamesWhoInvites(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a column
	r, mails := freshApp(t, true, []string{tableOf("note", "", allowWhoMade)})
	r.sql(t, `INSERT INTO users (id, version, created_at, updated_at, email, email_verified_at, person) VALUES ($1, 1, now(), now(), 'lan@example.com', now(), true)`, ownerID)
	out := r.call(t, "POST", "/invitations", "owner", `{"email":"new@example.com"}`, 201, "")
	m := mails.next(t)
	text := func(change ...func(*mail.Message)) string {
		t.Helper()
		msg := m
		for _, f := range change {
			f(&msg)
		}
		got, err := r.m.MailText("web")(r.app.Context(context.Background()), msg)
		if err != nil {
			t.Fatal(err)
		}
		return got.Body
	}
	if got := text(); !strings.HasPrefix(got, "lan@example.com invites you to localhost. Open this link and choose a password.") || !strings.Contains(got, "If you do not know lan@example.com, ignore this message.") || !strings.Contains(got, ", universal time (UTC), and it is for you alone") {
		t.Errorf("the mail:\n%s", got)
	}
	r.sql(t, `ALTER TABLE users ADD COLUMN name text`) // as the User of an application may have
	for name, want := range map[string]string{"Trần Thị Lan": "Trần Thị Lan", "evil.example": "lan@example.com", "Lan\r\nBcc: x@evil.example": "lan@example.com", "": "lan@example.com"} {
		r.sql(t, `UPDATE users SET name = $1`, name)
		if got := text(); !strings.HasPrefix(got, want+" invites you to localhost.") {
			t.Errorf("somebody called %q:\n%s", name, got)
		}
	}
	r.sql(t, `UPDATE invitations SET created_by = 'auth0|lan'`)
	if got := text(); !strings.HasPrefix(got, "You are invited to localhost.") {
		t.Errorf("made by an actor who is no user of ours:\n%s", got)
	}
	r.sql(t, `UPDATE invitations SET created_by = $1`, ownerID)
	if got := text(func(m *mail.Message) { m.Code = "another" }); strings.Contains(got, "lan@") || !strings.HasPrefix(got, "You are invited to localhost.") {
		t.Errorf("a token of no invitation:\n%s", got)
	}
	// the row lets in the invitation alone: no person, no agent, no other id
	see := func(p z0.Principal) error {
		return z0.Allowed(r.app.Context(context.Background()), z0.Request{Resource: "user", Op: z0.OpGet, Old: map[string]any{"id": ownerID}}, p)
	}
	if err := see(z0.Principal{Actor: s(out, "id")}); err != nil {
		t.Errorf("the invitation: %v", err)
	}
	for what, p := range map[string]z0.Principal{"another id": {Actor: annID}, "a visitor": {}, "a person of that id": {Actor: s(out, "id"), Kind: z0.KindPerson}} {
		if see(p) == nil {
			t.Errorf("%s sees who invites", what)
		}
	}
	if err := z0.Allowed(r.app.Context(context.Background()), z0.Request{Resource: "user", Op: z0.OpList}, z0.Principal{Actor: s(out, "id")}); err == nil {
		t.Error("the invitation lists the accounts")
	}

	narrow, others := freshApp(t, true, []string{tableOf("note", "", allowWhoMade), identity.ShippedWith("user", `
		{"key":"nobody-is-named","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":true}]},"then":{"effect":"deny"}}`)})
	narrow.sql(t, `INSERT INTO users (id, version, created_at, updated_at, email, email_verified_at, person) VALUES ($1, 1, now(), now(), 'lan@example.com', now(), true)`, ownerID)
	narrow.call(t, "POST", "/invitations", "owner", `{"email":"new@example.com"}`, 201, "")
	got, err := narrow.m.MailText("web")(narrow.app.Context(context.Background()), others.next(t))
	if err != nil || strings.Contains(got.Body, "lan@") {
		t.Errorf("under a row that names nobody: %v\n%s", err, got.Body)
	}
}

// The owner reads the clients, makes one and says who may join through the one of the deploy, in person, and is asked to sign in again when that was a while ago;
// other people see only the public fields of eligible assistants. An owner makes none that goes past the question of a consent, stands for a person or acts by itself, gives none a secret,
// and sends the codes of one that the deploy trusts nowhere else.
func TestAnOwnerSaysWhoMayJoin(t *testing.T) {
	t.Parallel()
	r, mails := freshApp(t, true, []string{tableOf("note", "", allowWhoMade)})
	r.sql(t, `UPDATE oauth_clients SET signup_mode='closed' WHERE client_id='web'`)
	r.sql(t, `INSERT INTO users (id, version, created_at, updated_at, email, email_verified_at, person) VALUES ($1, 1, now(), now(), 'bob@example.com', now(), true)`, annID)
	const body = `{"name":"Phone","redirect_uris":["https://phone.example.com/cb"],"allowed_scopes":"openid"`
	made := r.call(t, "POST", "/oauth_clients", "owner", body+`}`, 201, "")
	if made["signup_mode"] != "invitation_only" || made["source"] != "api" || made["trusted"] != false {
		t.Errorf("a client with nothing said: %v", made)
	}
	for who, want := range map[string]int{"owner-agent": 403, "owner-proxy": 403, "owner-key": 403, "owner-old": 401} {
		r.call(t, "GET", "/oauth_clients", who, "", 200, "")
		r.call(t, "POST", "/oauth_clients", who, body+`}`, want, "")
	}
	for what, more := range map[string]string{"trust": `,"trusted":true`, "no PKCE": `,"pkce_required":false`, "a person's ceiling": `,"kind_ceiling":"person"`,
		"a resource": `,"token_endpoint_auth_method":"client_secret_basic","resource":"https://x.example.com"`,
		"an actor":   `,"token_endpoint_auth_method":"client_secret_basic","actor_id":"` + bobID + `"`} {
		body := body
		if what == "an actor" {
			body = strings.NewReplacer(`["https://phone.example.com/cb"]`, `[]`, `"openid"`, `"notes:read"`).Replace(body)
			r.sql(t, `INSERT INTO users (id, version, created_at, updated_at, email, person) VALUES ($1, 1, now(), now(), 'robot@example.com', false)`, bobID)
		}
		for _, who := range []string{"owner", "owner-old"} { // no newer sign-in would let it through, so none is asked for
			if c, out, _ := r.do(t, "POST", "/oauth_clients", who, body+more+`}`); c != 403 {
				t.Errorf("a client with %s, by %s: %d %v", what, who, c, out)
			}
		}
	}
	proves := r.call(t, "POST", "/oauth_clients", "owner", body+`,"token_endpoint_auth_method":"client_secret_basic"}`, 201, "")
	r.call(t, "POST", "/oauth_client_secrets", "owner", `{"oauth_client_id":"`+s(proves, "id")+`"}`, 403, "")
	var web string
	if err := r.pool.QueryRow(t.Context(), `SELECT '/oauth_clients/' || id FROM oauth_clients WHERE client_id = 'web'`).Scan(&web); err != nil {
		t.Fatal(err)
	}
	patch := func(who, set string) int {
		c, _, _ := r.do(t, "PATCH", web, who, set, "If-Match", r.etagOf(t, web, "owner"))
		return c
	}
	signup := `{"client_id":"web","email":"ann@example.com","password":"correct horse battery"}`
	r.call(t, "POST", "/auth/signup", "", signup, 404, "")
	for who, want := range map[string]int{"owner-agent": 403, "owner-key": 403, "owner-old": 401, "owner": 200} {
		if got := patch(who, `{"signup_mode":"open"}`); got != want {
			t.Errorf("open, by %s: %d, want %d", who, got, want)
		}
	}
	for _, set := range []string{`{"trusted":true}`, `{"kind_ceiling":"agent"}`, `{"pkce_required":false}`} {
		if got := patch("owner", set); got != 403 {
			t.Errorf("the owner sets %s: %d", set, got)
		}
	}
	r.sql(t, `UPDATE oauth_clients SET trusted = true, source = 'api' WHERE client_id = 'web'`)
	for set, want := range map[string]int{`{"redirect_uris":["https://evil.example/cb"]}`: 403, `{"post_logout_redirect_uris":["https://evil.example/"]}`: 403, `{"allowed_scopes":"openid notes:list"}`: 403,
		`{"name":"Web","allowed_scopes":"openid notes:list"}`: 403, `{"name":"The web"}`: 200, `{"signup_mode":"open"}`: 200} {
		if got := patch("owner", set); got != want {
			t.Errorf("a trusted client, %s: %d, want %d", set, got, want)
		}
	}
	r.sql(t, `UPDATE oauth_clients SET trusted = false WHERE client_id = 'web'`)
	if got := patch("owner", `{"redirect_uris":["https://web.example.com/other"],"name":"Web"}`); got != 200 {
		t.Errorf("the addresses of one that is not trusted: %d", got)
	}
	if got := patch("owner-old", `{"redirect_uris":["https://web.example.com/cb"]}`); got != 401 {
		t.Errorf("the same after an old sign-in: %d", got)
	}
	// the screen offers the way in to who has only to sign in again, and to nobody else
	for who, offered := range map[string]bool{"owner": true, "owner-old": true, "owner-agent": false, "owner-key": false} {
		_, out, _ := r.do(t, "GET", "/oauth_clients", who, "", "Accept", "application/vnd.z0+json")
		controls, _ := out["_controls"].(map[string]any)
		if _, there := controls["create"]; there != offered {
			t.Errorf("the list offers a new client to %s: %v", who, there)
		}
	}
	out := r.call(t, "POST", "/auth/signup", "", signup, 202, "")
	if c, out := r.prove(t, s(out, "challenge"), "ann@example.com", "verify", mails.next(t).Code, ""); c != 200 {
		t.Fatalf("ann's code: %d %v", c, out)
	} else {
		ann := s(out, "access_token")
		listed := r.call(t, "GET", "/oauth_clients", ann, "", 200, "")["items"].([]any)
		if len(listed) != 1 || listed[0].(map[string]any)["client_id"] != made["client_id"] {
			t.Errorf("expected just the public phone client: %v", listed)
		}
		r.call(t, "GET", web, ann, "", 404, "")
		r.call(t, "POST", "/oauth_clients", ann, body+`}`, 403, "")
		if c, _, _ := r.do(t, "PATCH", web, ann, `{"signup_mode":"closed"}`, "If-Match", `"2"`); c != 403 && c != 404 {
			t.Errorf("a customer closes the door: %d", c)
		}
	}
}

// The second step asks for what this person has, says what an owner does for who has lost it all, and to an owner that another one does; a wrong code stays in
// its field. Of a sign-in that is gone it speaks as if there were everything.
func TestTheSecondStepAsksForWhatThePersonHas(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	step := func(email string) (*tab, answer) {
		t.Helper()
		b := p.tab()
		b.open(t, "/login?return=%2Fapp")
		a := b.form(t, "/login", url.Values{"request": {"/app"}, "username": {email}, "password": {pw}})
		if a.code != 200 || !strings.Contains(a.body, `id="step"`) {
			t.Fatalf("%s: %d %s", email, a.code, a.body)
		}
		return b, a
	}
	with := func(a answer, has, hasNot []string) {
		t.Helper()
		_, a.body, _ = strings.Cut(a.body, "</style>") // (what the page says: neither its look nor its script)
		a.body, _, _ = strings.Cut(a.body, "<script>")
		for _, w := range has {
			if !strings.Contains(a.body, w) {
				t.Errorf("the step lacks %q: %s", w, a.body)
			}
		}
		for _, w := range hasNot {
			if strings.Contains(a.body, w) {
				t.Errorf("the step has %q: %s", w, a.body)
			}
		}
	}
	ann, tk := r.user(t, "ann@example.com")
	r.confirmed(t, s(tk, "access_token"))
	b, a := step("ann@example.com")
	with(a, []string{"a code of your authenticator app.", "or one of your recovery codes", "Ask an owner of", "press “Reset factors”"}, []string{"passkey", "Is there no other owner?"})
	a = b.form(t, "/mfa", url.Values{"request": {"/app"}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {"AB<cd"}})
	if a.code != 401 || !strings.Contains(a.body, `value="AB&lt;cd"`) || !strings.Contains(a.body, "The code is wrong") {
		t.Errorf("a wrong code: %d %s", a.code, a.body)
	}
	bob, tk := r.user(t, "bob@example.com")
	r.passkeyWithCodes(t, bob, s(tk, "access_token"))
	_, a = step("bob@example.com")
	with(a, []string{"your passkey.", "No passkey at hand? One of the recovery codes you have kept."}, []string{"authenticator"})
	r.sql(t, `UPDATE recovery SET used_at = now() WHERE user_id = $1`, bob)
	_, a = step("bob@example.com")
	with(a, []string{"You have no recovery code left."}, []string{"recovery codes you have kept"})
	dead := b.form(t, "/mfa", url.Values{"request": {"/app"}, "challenge": {"z0mf_" + strings.Repeat("A", 43)}, "code": {"000000"}})
	with(dead, []string{"authenticator app, or your passkey"}, nil)
	r.sql(t, `INSERT INTO z0_owner (id, owners, owners_key, "at", ids) VALUES (gen_random_uuid(), 'ann', 'ann', now() + interval '1 day', json_build_array($1::text)::text)`, ann)
	_, a = step("ann@example.com")
	with(a, []string{"You are an owner of", "Is there no other owner?"}, []string{"Ask an owner of"})
}

// A recovery code has no 0, 1 or 8, and no L: whoever types one of those digits means the letter it looks like, small or capital, with or without the dashes. Any
// other slip is a wrong code, and a code that a release of before has drawn, with an L in it, is taken as it stands.
// Law: Mfa.codes_of_the_set
func TestARecoveryCodeIsReadAsItLooks(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, make(inbox, 60).send)
	const email = "ann@example.com"
	ann, tk := r.user(t, email)
	a, _, _ := r.passkeyWithCodes(t, ann, s(tk, "access_token"))
	looks := strings.NewReplacer("O", "0", "I", "1", "B", "8")
	for range 60 { // (a set of ten that has none of the three letters is one in many thousands)
		codes := recoveryCodes(r.call(t, "POST", poPath(ann, "regenerate_recovery_codes"), r.byPasskeyAlone(t, a), `{}`, 200, ""))
		if slices.ContainsFunc(codes, func(c string) bool { return strings.ContainsAny(c, "018L") || len(c) != 30 }) {
			t.Fatalf("the codes %q", codes)
		}
		i := slices.IndexFunc(codes, func(c string) bool {
			return strings.Contains(c, "O") && strings.Contains(c, "I") && strings.Contains(c, "B")
		})
		if i < 0 {
			continue
		}
		code := codes[i]
		other := strings.Replace(code, "I", "L", 1)
		if c, _ := r.byCode(t, email, pw, other); c != 401 {
			t.Errorf("an L for an I: %d", c)
		}
		if c, out := r.byCode(t, email, pw, strings.ToLower(looks.Replace(code))); c != 200 {
			t.Errorf("%s as it looks: %d %v", code, c, out)
		}
		if c, _ := r.byCode(t, email, pw, code); c != 401 {
			t.Errorf("the same code as it is, after that: %d", c)
		}
		const old = "LLLLLOOOOOIIIIIBBBBBAAAAA2"
		r.sql(t, `UPDATE recovery SET digest = $2 WHERE id = (SELECT id FROM recovery WHERE user_id = $1 AND used_at IS NULL LIMIT 1)`, ann, z0.DigestOf(old))
		if c, _ := r.byCode(t, email, pw, old); c != 200 {
			t.Errorf("a code of before with an L: %d", c)
		}
		return
	}
	t.Fatal("no code has an O, an I and a B")
}

// The first set of codes is told as the first, and the next as one that takes its place, in the mail and on the page.
func TestTheFirstCodesAreNotToldAsOthersInTheirPlace(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	bob, _ := r.user(t, "bob@example.com")
	told := func(purpose string) string {
		t.Helper()
		if n := r.count(t, `SELECT count(*) FROM mails WHERE purpose = '`+purpose+`' AND "to" = 'bob@example.com'`); n != 1 {
			t.Errorf("%d mails of %s", n, purpose)
		}
		got, err := r.m.MailText("web")(t.Context(), mail.Message{Purpose: purpose})
		if err != nil {
			t.Fatal(err)
		}
		return got.Body
	}
	const before = "had before"
	r.authenticator(t, bob) // somebody whose factor brought no codes, as the passkeys of an earlier release
	b := p.signedInWithFactor(t, "bob@example.com")
	if a := b.open(t, newCodes); strings.Contains(a.body, "stop working") {
		t.Errorf("the page before the first codes: %s", a.body)
	}
	if a := b.form(t, newCodes, url.Values{}); a.code != 200 || len(shownCode.FindAllString(a.body, -1)) != 10 || strings.Contains(a.body, before) {
		t.Errorf("the first codes: %d %s", a.code, a.body)
	}
	if got := told(identity.PurposeRecoveryCodesMade); strings.Contains(got, before) {
		t.Errorf("the mail of the first codes:\n%s", got)
	}
	if a := b.open(t, newCodes); !strings.Contains(a.body, "stop working") {
		t.Errorf("the page before the next codes: %s", a.body)
	}
	if a := b.form(t, newCodes, url.Values{}); a.code != 200 || !strings.Contains(a.body, before) {
		t.Errorf("the next codes: %d %s", a.code, a.body)
	}
	if got := told(identity.PurposeRecoveryCodesRenewed); !strings.Contains(got, before) {
		t.Errorf("the mail of the next codes:\n%s", got)
	}
}

// signedInWithFactor is a tab of the person whose sign-in is made one of two factors.
func (r *pagesRig) signedInWithFactor(t *testing.T, email string) *tab {
	t.Helper()
	r.sql(t, `UPDATE mfa SET confirmed_at = NULL`)
	b := r.signedIn(t, email)
	r.sql(t, `UPDATE mfa SET confirmed_at = now()`)
	r.sql(t, `UPDATE token SET amr = 'pwd otp mfa' WHERE kind = 'browser'`)
	return b
}

// The page of a new password speaks of the API keys, the connected apps and the second factor of a person who has them, and of nothing else. The account has a
// line for a lost device, which leads to the passkeys and the sign-ins, and says each moment with the clock it goes by.
func TestTheAccountSpeaksOfWhatThePersonHas(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	ann, tk := r.user(t, "ann@example.com")
	b := p.signedIn(t, "ann@example.com")
	after := regexp.MustCompile(`<p id="after"[^>]*>([^<]*)</p>`)
	if got := one(t, after, b.open(t, "/account/password").body); got != "This signs you out everywhere else." {
		t.Errorf("a person with nothing: %q", got)
	}
	r.call(t, "POST", "/api_keys", s(tk, "access_token"), `{"name":"k","kind":"agent","scopes":"notes:read","audience":"`+resource+`"}`, 201, "")
	r.authenticator(t, ann)
	if got := one(t, after, b.open(t, "/account/password").body); !strings.Contains(got, "Your API keys end with it") || !strings.Contains(got, "Your second factor stays") || strings.Contains(got, "connected apps") {
		t.Errorf("a person with a key and a factor: %q", got)
	}
	a := b.open(t, "/account")
	for _, want := range []string{`<summary>I lost a device</summary>`, `href="#sessions"`, `id="sessions"`, `, universal time (UTC)</time>`} {
		if !strings.Contains(a.body, want) {
			t.Errorf("the account lacks %s: %s", want, a.body)
		}
	}
	if strings.Contains(a.body, `href="#passkeys"`) {
		t.Errorf("a passkey to remove, for a person who has none: %s", a.body)
	}
	key := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
	r.sql(t, `UPDATE token SET amr = 'pwd otp mfa' WHERE kind = 'browser'`)
	b.makes(t, "phone", key)
	if a = b.open(t, "/account"); !strings.Contains(a.body, `href="#passkeys"`) || !regexp.MustCompile(`Made on <time datetime="\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ">\d+ \w+ \d{4}</time>`).MatchString(a.body) {
		t.Errorf("the account of a person with a passkey: %s", a.body)
	}
	if a = b.open(t, newPasskey); !regexp.MustCompile(`<p id="waiting" class="under" role="status" data-said="Waiting for your device`).MatchString(a.body) {
		t.Errorf("the page of a new passkey has no word for the wait: %s", a.body)
	}
}
