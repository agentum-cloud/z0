// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

// The password of an invitation (z0-laws Invite), on the route and on its page, and the pages of a forgotten and a changed password.

// acceptWith is the accept of an invitation with a password. It never fails the test, so goroutines may call it.
func (r *invRig) acceptWith(t *testing.T, token, password string) (int, string) {
	c, out, _ := r.do(t, "POST", "/auth/invitations/accept", "", jsonOf(map[string]string{"token": token, "password": password, "client_id": r.signupClient}))
	return c, fmt.Sprint(out)
}

// signsIn says whether the password opens the account of the address.
func (r *invRig) signsIn(t *testing.T, email, password string) bool {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	c, _ := r.login(t, email, password)
	return c == 200
}

// The policy of the password has two parts, and neither says anything of an account. The body's own part is the same 400 for every token, a dead one
// too. The part of the address is judged on the address of the invitation, which a live token names, before any user is read: 400 for an address with
// no user, with one who never proved it, with a verified and with a disabled one, and the 401 of every dead token. Nothing is written by a 400: with
// a good password the same tokens then go through, but the disabled one's. What is stored: the password of the user this accept makes or first proves.
// A verified account keeps its own, and one with none stays without one, with the same 204.
// Law: Invite.bad_password_refused_first
// Law: Invite.address_word_same_for_every_account
// Law: Invite.verified_account_kept
func TestThePasswordOfAnInvitationTellsNothingOfAnAccount(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	const common, good = "password123", "a password of my own"
	who := map[string]string{"no user": "newperson", "unproved": "unproved1", "verified": "verified1", "verified with no password": "nopassword1", "disabled": "disabled1", "dead": "deadtoken1"}
	at := func(name string) string { return who[name] + "@example.com" }
	for _, name := range []string{"verified", "verified with no password", "disabled"} {
		r.user(t, at(name))
	}
	if c, out := r.signupVia(t, at("unproved"), rigClientID); c != 202 {
		t.Fatalf("the sign-up nobody proved: %d %v", c, out)
	}
	r.sql(t, `UPDATE users SET disabled_at = now() WHERE email = $1`, at("disabled"))
	r.sql(t, `DELETE FROM password WHERE user_id = (SELECT id FROM users WHERE email = $1)`, at("verified with no password"))
	tokens := map[string]string{}
	for name := range who {
		_, tokens[name] = r.invite(t, at(name))
	}
	r.sql(t, `UPDATE invitations SET expires_at = now() - interval '1 second' WHERE email = $1`, at("dead"))
	written := func() string {
		var s string
		if err := r.pool.QueryRow(context.Background(), `SELECT (SELECT string_agg(id::text || version::text || coalesce(email_verified_at::text, ''), ',' ORDER BY id) FROM users)
			|| (SELECT string_agg(user_id::text || hash, ',' ORDER BY user_id) FROM password) || (SELECT string_agg(id::text || status || (token_digest IS NOT NULL), ',' ORDER BY id) FROM invitations)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := written()
	answers := map[string]map[string]string{}
	for name, token := range tokens {
		r.sql(t, `DELETE FROM attempt`)
		answers[name] = map[string]string{}
		for what, password := range map[string]string{"a common one": common, "one too short": "short", "the name in the address": strings.ToUpper(who[name])} {
			c, out := r.acceptWith(t, token, password)
			answers[name][what] = fmt.Sprintf("%d %s", c, out)
		}
	}
	if now := written(); now != before {
		t.Errorf("a refused password wrote something:\n%s\n%s", before, now)
	}
	for name, got := range answers {
		for what, answer := range got {
			want := answers["no user"][what]
			if name == "dead" && what == "the name in the address" {
				if !strings.HasPrefix(answer, "401 ") {
					t.Errorf("%s, a dead token: %s, want 401", what, answer)
				}
				continue
			}
			if answer != want || !strings.HasPrefix(answer, "400 ") {
				t.Errorf("%s, %s: %s, want the 400 of an address with no user: %s", what, name, answer, want)
			}
		}
	}
	for name, token := range tokens {
		r.sql(t, `DELETE FROM attempt`)
		want := 204
		if name == "dead" || name == "disabled" {
			want = 401
		}
		if c, out := r.acceptWith(t, token, good); c != want {
			t.Errorf("a good password, %s: %d %s, want %d", name, c, out, want)
		}
	}
	for name, opens := range map[string]string{"no user": good, "unproved": good, "verified": "correct horse battery"} {
		if !r.signsIn(t, at(name), opens) {
			t.Errorf("%s: the password %q does not sign in", name, opens)
		}
	}
	if r.signsIn(t, at("unproved"), modePassword) {
		t.Error("the password set before anybody proved the address still opens the account")
	}
	if r.signsIn(t, at("verified"), good) || r.signsIn(t, at("verified with no password"), good) {
		t.Error("an invitation set the password of an account that was verified")
	}
	if n := r.count(t, `SELECT count(*) FROM password p JOIN users u ON u.id = p.user_id WHERE u.email = '`+at("verified with no password")+`'`); n != 0 {
		t.Error("the account with no password has one now")
	}
	if c, _, _ := r.do(t, "POST", "/auth/invitations/accept", "", jsonOf(map[string]string{"token": tokens["dead"], "password": good, "proof": "x", "client_id": rigClientID})); c != 400 {
		t.Errorf("a password beside a proof: %d, want 400", c)
	}
}

// Two accepts of one token at once, each with a password: one 204 and one 401, and the stored password is the 204's. Two invitations to one address
// that nobody proved, accepted at once: both 204, and one of the two passwords is stored, the one of the first commit; the other's was dropped.
// Law: Invite.second_accept_writes_nothing
// The control, the user read below SERIALIZABLE: Invite.stale_accept_overwrites.
func TestTwoAcceptsAtOnceStoreOnePassword(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	race := func(tokens [2]string) (codes [2]int) {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, token := range tokens {
			wg.Go(func() {
				<-start
				codes[i], _ = r.acceptWith(t, token, fmt.Sprintf("the password of accept %d", i))
			})
		}
		close(start)
		wg.Wait()
		return codes
	}
	for round := range 4 {
		once := fmt.Sprintf("once%d@example.com", round)
		_, token := r.invite(t, once)
		codes := race([2]string{token, token})
		for i, c := range codes {
			if opens := r.signsIn(t, once, fmt.Sprintf("the password of accept %d", i)); opens != (c == 204) || c != 204 && c != 401 {
				t.Errorf("one token, accept %d: %d, and its password opens the account: %v", i, c, opens)
			}
		}
		if codes[0]+codes[1] != 204+401 {
			t.Errorf("two accepts of one token: %v", codes)
		}
		both := fmt.Sprintf("both%d@example.com", round)
		if c, out := r.signupVia(t, both, rigClientID); c != 202 {
			t.Fatalf("a sign-up: %d %v", c, out)
		}
		_, first := r.invite(t, both)
		_, second := r.invite(t, both)
		codes = race([2]string{first, second})
		opened := 0
		for i := range codes {
			if r.signsIn(t, both, fmt.Sprintf("the password of accept %d", i)) {
				opened++
			}
		}
		if codes != [2]int{204, 204} || opened != 1 {
			t.Errorf("two invitations to one address: %v, and %d of the two passwords open the account, want one", codes, opened)
		}
	}
}

// The password and the accept are one transaction: a write of the password that fails leaves no user, the invitation pending and its token good.
// The control, the two in transactions of their own: Invite.split_password_breaks.
// Law: Invite.account_changes_only_with_accept
func TestAPasswordThatCannotBeStoredAcceptsNothing(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a function
	r := newProviderInviteRig(t)
	id, token := r.invite(t, "new@example.com")
	r.sql(t, `CREATE FUNCTION zz_boom() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$;
		CREATE TRIGGER zz_password BEFORE INSERT ON password FOR EACH ROW EXECUTE FUNCTION zz_boom()`)
	if c, out := r.acceptWith(t, token, "a password of my own"); c != 503 {
		t.Errorf("a password that cannot be stored: %d %s, want 503", c, out)
	}
	if st, digest := r.state(t, id); st != "pending" || !digest || r.users(t, "new@example.com") != 0 {
		t.Errorf("after it the invitation is %s (its digest kept: %v), and the address has %d users", st, digest, r.users(t, "new@example.com"))
	}
	r.sql(t, `DROP TRIGGER zz_password ON password`)
	if c, out := r.acceptWith(t, token, "a password of my own"); c != 204 || !r.signsIn(t, "new@example.com", "a password of my own") {
		t.Errorf("the same token after it: %d %s", c, out)
	}
}

// newFormsRig is an app with pages, mail and invitations, and the client web of the pages, which admits an invitation and no sign-up.
func newFormsRig(t *testing.T) (*pagesRig, *invRig) {
	t.Helper()
	mails := make(inbox, 40)
	p := newPagesRig(t, rigSpec{send: mails.send})
	narrow(t, p.srv.URL, inviteMailTable)
	setTable(t, p.srv.URL, "invitation", rowsTable("", inviteFlowRows, inviteAdminRow))
	r := &invRig{tokRig: p.tokRig, mails: mails}
	addModeClient(t, p.pool, "web", "invitation_only")
	_, tk := r.user(t, "admin@example.com")
	r.admin = s(tk, "access_token")
	return p, r
}

var (
	pageCode   = regexp.MustCompile(`name="challenge" value="([^"]*)"`)
	pageTokens = regexp.MustCompile(`name="(csrf|challenge)" value="[^"]*"`)
)

// faultAt is what the page says beside the field, "" for nothing: the field is marked, and names the line that says it.
func faultAt(t *testing.T, a answer, field string) string {
	t.Helper()
	said := regexp.MustCompile(`<p id="` + field + `_error"[^>]*>([^<]*)</p>`).FindStringSubmatch(a.body)
	input := regexp.MustCompile(`<input id="` + field + `"[^>]*>`).FindString(a.body)
	if marked := strings.Contains(input, `aria-invalid="true"`) && strings.Contains(input, field+"_error"); marked != (said != nil) {
		t.Errorf("the field %s and what is said of it disagree: %s %v", field, input, said)
	}
	if said == nil {
		return ""
	}
	return said[1]
}

// The page of an invitation, for a new person and for one whose account is verified: the same page, the same notice and the same way on, and each then
// signs in with a password of their own. Opening the link does nothing, however often; a password that is refused is said at its field and leaves the
// link good; a link that is over, and one through a client that admits no invitation, is said to be, on opening it and on sending the form.
func TestTheInvitationPage(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	r.user(t, "verified1@example.com")
	pages := map[string]string{}
	for email, password := range map[string]string{"newperson@example.com": "a password of my own", "verified1@example.com": pw} {
		id, token := r.invite(t, email)
		b := p.tab()
		link := "/invitation?token=" + url.QueryEscape(token) + "&client_id=web"
		var a answer
		for range 3 { // the scanner of the mailbox, the person, the person again
			if a = b.open(t, link); a.code != 200 {
				t.Fatalf("the link: %d %s", a.code, a.body)
			}
		}
		pages[email] = strings.NewReplacer(email, "", token, "").Replace(pageTokens.ReplaceAllString(a.body, ""))
		if st, _ := r.state(t, id); st != "pending" || a.h.Get("Referrer-Policy") != "no-referrer" || a.h.Get("Cache-Control") != "no-store" {
			t.Errorf("after the link was opened: %s %v", st, a.h)
		}
		for _, want := range []string{`id="username" name="username" type="email" autocomplete="username" value="` + email + `" readonly`, `autocomplete="new-password"`} {
			if !strings.Contains(a.body, want) {
				t.Errorf("the page lacks %s: %s", want, a.body)
			}
		}
		send := func(client, password string) answer {
			return b.form(t, "/invitation", url.Values{"token": {token}, "client_id": {client}, "password": {password}})
		}
		for _, bad := range []string{"", "short", strings.TrimSuffix(email, "@example.com")} {
			if a = send("web", bad); a.code != 400 || !strings.HasPrefix(faultAt(t, a, "password"), "Choose another password") || strings.Contains(a.body, "bytes") {
				t.Errorf("the password %q: %d %s", bad, a.code, a.body)
			}
		}
		if a = send("nobody", "a password of my own"); a.code != 401 || !strings.Contains(a.body, "ask the person who invited you") {
			t.Errorf("through a client that is none: %d %s", a.code, a.body)
		}
		if a = b.form(t, "/invitation", url.Values{"token": {token}, "client_id": {"web"}, "password": {"a password of my own"}, "csrf": {"x"}}); a.code != 400 {
			t.Errorf("a form with no token of its own: %d", a.code)
		}
		if a = send("web", "a password of my own"); a.code != 303 || a.to != "/login?return=%2Fapp&notice=invitation" || b.cookies[sessionCookie] != "" {
			t.Fatalf("the accept: %d %q %s", a.code, a.to, a.body)
		}
		if a = b.open(t, a.to); a.code != 200 || !strings.Contains(a.body, "The invitation is accepted.") || !strings.Contains(a.body, "Forgot your password?") {
			t.Errorf("the login after it: %d %s", a.code, a.body)
		}
		if a = b.form(t, "/login", url.Values{"request": {"/app"}, "username": {email}, "password": {password}}); a.code != 303 || a.to != "/app" {
			t.Errorf("the sign-in of %s: %d %s", email, a.code, a.body)
		}
		for what, a := range map[string]answer{"the link once more": b.open(t, link), "the form once more": send("web", "another password")} {
			if a.code != 401 || !strings.Contains(a.body, "This did not work") || !strings.Contains(a.body, "sign in") {
				t.Errorf("%s: %d %s", what, a.code, a.body)
			}
		}
	}
	if pages["newperson@example.com"] != pages["verified1@example.com"] {
		t.Error("the page tells a new person from one with an account")
	}
	if a := p.tab().open(t, "/invitation"); a.code != 401 {
		t.Errorf("the page with no token: %d", a.code)
	}
}

// A forgotten password: the page after the address is one page, whatever the address holds. The code of the mail with a new password sets it, ends every
// session of the person and signs nobody in; the way on is the login, to the address the person came from. What is wrong is said at its field, and a
// code whose password was refused stays good.
func TestAForgottenPassword(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	annID, _ := r.user(t, "ann@example.com")
	r.user(t, "gone@example.com")
	r.sql(t, `UPDATE users SET disabled_at = now() WHERE email = 'gone@example.com'`)
	old := p.signedIn(t, "ann@example.com")
	b := p.tab()
	const from = "/app/x?y=1"
	if a := b.open(t, "/login?return="+url.QueryEscape(from)); !strings.Contains(a.body, `href="/forgot?request=%2fapp%2fx%3fy%3d1"`) {
		t.Fatalf("the login has no way to a forgotten password: %s", a.body)
	}
	if a := b.open(t, "/forgot?request="+url.QueryEscape(from)); a.code != 200 || one(t, hiddenRequest, a.body) != from || !strings.Contains(a.body, `autocomplete="username"`) {
		t.Fatalf("the page: %d %s", a.code, a.body)
	}
	ask := func(email string) answer {
		return b.form(t, "/forgot", url.Values{"request": {from}, "username": {email}})
	}
	const sent = "/forgot?request=%2Fapp%2Fx%3Fy%3D1&sent=1"
	shown := map[string]string{}
	var challenge string
	for _, email := range []string{"nobody@example.com", "gone@example.com", "ann@example.com"} {
		if a := ask(email); a.code != 303 || a.to != sent { // the address of the page names neither the person nor the code
			t.Fatalf("a code asked for %s: %d %q %s", email, a.code, a.to, a.body)
		}
		a := b.open(t, sent)
		challenge = one(t, pageCode, a.body)
		shown[fmt.Sprint(a.code, strings.ReplaceAll(pageTokens.ReplaceAllString(a.body, ""), email, ""))] = email
		if a.code != 200 || !strings.Contains(a.body, `autocomplete="one-time-code"`) || !strings.Contains(a.body, `autocomplete="new-password"`) || len(challenge) != 43 {
			t.Errorf("the page of the code: %s", a.body)
		}
		if strings.Index(a.body, `id="after"`) > strings.Index(a.body, `id="submit_button"`) {
			t.Error("what ends with the old password is said after the button that ends it")
		}
	}
	if len(shown) != 1 {
		t.Errorf("a known, an unknown and a disabled address are told apart: %d pages", len(shown))
	}
	mail := r.mails.next(t)
	for mail.Purpose != "reset" {
		mail = r.mails.next(t)
	}
	if mail.To != "ann@example.com" {
		t.Fatalf("the mail: %+v", mail)
	}
	r.mails.none(t, "a code went to an address with no account that may sign in")
	set := func(email, code, password string) answer {
		return b.form(t, "/forgot", url.Values{"request": {from}, "challenge": {challenge}, "username": {email}, "code": {code}, "password": {password}})
	}
	const next = "a password of my own"
	if a := set("ann@example.com", mail.Code, "short"); a.code != 400 || faultAt(t, a, "password") == "" || faultAt(t, a, "code") != "" || !strings.Contains(a.body, `value="`+mail.Code+`"`) {
		t.Errorf("a password that is refused: %d %s", a.code, a.body)
	}
	wrong := set("ann@example.com", "00000000", next)
	for what, a := range map[string]answer{"a wrong code": wrong, "a code that is none": set("ann@example.com", "my code", next), "another address": set("nobody@example.com", mail.Code, next)} {
		if a.code != 401 || faultAt(t, a, "code") != faultAt(t, wrong, "code") || faultAt(t, a, "code") == "" || strings.Contains(a.body, next) {
			t.Errorf("%s: %d %s", what, a.code, a.body)
		}
	}
	old.in(t, "before the reset")
	a := set("ann@example.com", " "+mail.Code[:4]+" "+mail.Code[4:], next) // as a person types it
	if a.code != 303 || a.to != "/login?return=%2Fapp%2Fx%3Fy%3D1&notice=reset" || b.cookies[sessionCookie] != "" {
		t.Fatalf("the reset: %d %q %s", a.code, a.to, a.body)
	}
	if again := b.open(t, sent); !strings.Contains(again.body, "Forgot your password?") || strings.Contains(again.body, `name="challenge"`) {
		t.Errorf("the page of a code that was used: %s", again.body)
	}
	old.out(t, "a session from before the reset")
	if n := r.count(t, `SELECT count(*) FROM token WHERE deleted_at IS NULL AND actor_id = '`+annID+`'`) + r.count(t, `SELECT count(*) FROM sessions WHERE deleted_at IS NULL AND user_id = '`+annID+`'`); n != 0 {
		t.Errorf("%d tokens and sessions of the person live after the reset, want none", n)
	}
	if a = b.open(t, a.to); !strings.Contains(a.body, "Your password is changed.") || !strings.Contains(a.body, "If you have a passkey or an authenticator app") || one(t, hiddenRequest, a.body) != from {
		t.Errorf("the login after it: %s", a.body)
	}
	identity.PastMarks(t, r.pool)
	if a = b.form(t, "/login", url.Values{"request": {from}, "username": {"ann@example.com"}, "password": {next}}); a.code != 303 || a.to != from {
		t.Errorf("the new password: %d %s", a.code, a.body)
	}
	if a = set("ann@example.com", mail.Code, "one more password"); a.code != 401 {
		t.Errorf("the code a second time: %d", a.code)
	}

	if a = ask("not an address"); a.code != 400 || faultAt(t, a, "username") == "" {
		t.Errorf("what is no address: %d %s", a.code, a.body)
	}
	if a = b.form(t, "/forgot", url.Values{"request": {"//evil.example"}, "username": {"ann@example.com"}, "csrf": {"x"}}); a.code != 400 {
		t.Errorf("a form with no token of its own: %d", a.code)
	}
	if a = b.open(t, "/forgot?request="+url.QueryEscape("//evil.example/app")); !strings.Contains(a.body, `href="/login?return=%2Fapp"`) {
		t.Errorf("the way back to another site: %s", a.body)
	}
	limited := false
	for range 40 {
		a = b.send(t, "POST", "/forgot", "application/x-www-form-urlencoded", url.Values{"csrf": {b.cookies[csrfCookie]}, "username": {"nobody@example.com"}}.Encode(), "Sec-Fetch-Site", "same-origin")
		if limited = a.code == 429; limited {
			break
		}
	}
	if !limited || a.h.Get("Retry-After") == "" || !strings.Contains(a.body, "Too many tries.") || !strings.Contains(a.body, `value="nobody@example.com"`) {
		t.Errorf("many asks: %d %s", a.code, a.body)
	}
}

// The page of the code is there again after Back, a new load and a tab the phone dropped, for as long as the code is good, in this browser alone. Its button
// sends another code to the address it shows, and the page then says that the older mail is of no use to it; a tab that shows the older code still takes
// it. What the browser keeps is out of the reach of a script and of another site, and a cookie of another make shows the first page. The page does not
// change when the person sets a password elsewhere, which would tell whoever typed the address that it has an account.
func TestThePageOfTheCodeIsKeptAndSendsAnother(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	r.user(t, "ann@example.com")
	b := p.tab()
	b.open(t, "/forgot")
	code := func() string {
		t.Helper()
		mail := r.mails.next(t)
		for mail.Purpose != "reset" {
			mail = r.mails.next(t)
		}
		return mail.Code
	}
	a := b.form(t, "/forgot", url.Values{"username": {" Ann@Example.com "}})
	if set := a.h.Get("Set-Cookie"); a.to != "/forgot?sent=1" || !strings.HasPrefix(set, "__Host-z0_reset=") || strings.Contains(set, "example") ||
		!strings.HasSuffix(set, "; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Lax") {
		t.Fatalf("the code: %d %q %q", a.code, a.to, set)
	}
	first := b.open(t, a.to)
	oldCode, oldChallenge := code(), one(t, pageCode, first.body)
	if again := b.open(t, a.to); one(t, pageCode, again.body) != oldChallenge || !strings.Contains(again.body, `value="ann@example.com" readonly`) {
		t.Errorf("the page loaded again: %s", again.body)
	}
	if other := p.tab().open(t, a.to); other.code != 200 || strings.Contains(other.body, `name="challenge"`) || !strings.Contains(other.body, "Forgot your password?") {
		t.Errorf("the address in another browser: %d %s", other.code, other.body)
	}
	if again := b.open(t, "/forgot"); strings.Contains(again.body, `name="challenge"`) {
		t.Errorf("the way to another address: %s", again.body)
	}
	kept := b.cookies["__Host-z0_reset"]
	for name, bad := range map[string]string{"no address": oldChallenge, "a challenge of another shape": "short" + kept[43:], "no address in it": oldChallenge + ".%%", "a zero byte": oldChallenge + ".AGE"} {
		b.cookies["__Host-z0_reset"] = bad
		if again := b.open(t, a.to); again.code != 200 || strings.Contains(again.body, `name="challenge"`) {
			t.Errorf("a cookie with %s: %d %s", name, again.code, again.body)
		}
	}
	b.cookies["__Host-z0_reset"] = kept

	form := regexp.MustCompile(`(?s)<form method="post" action="([^"]*)">(?:<input type="hidden"[^>]*>)*\s*<button id="again_button"`).FindStringSubmatch(first.body)
	if form == nil {
		t.Fatalf("no button that sends another code: %s", first.body)
	}
	fields := url.Values{}
	for _, m := range regexp.MustCompile(`name="([^"]*)" value="([^"]*)"`).FindAllStringSubmatch(form[0], -1) {
		fields.Set(m[1], m[2])
	}
	a = b.form(t, form[1], fields)
	if a.code != 303 || a.to != "/forgot?sent=again" {
		t.Fatalf("another code: %d %q %s", a.code, a.to, a.body)
	}
	second := b.open(t, a.to)
	newCode, newChallenge := code(), one(t, pageCode, second.body)
	if newChallenge == oldChallenge || !strings.Contains(second.body, "Use the one in the newest mail") || strings.Contains(first.body, "newest mail") || !strings.Contains(second.body, `value="ann@example.com" readonly`) {
		t.Errorf("the page of another code: %s", second.body)
	}
	set := func(challenge, code string) answer {
		return b.form(t, "/forgot?sent=1", url.Values{"challenge": {challenge}, "username": {"ann@example.com"}, "code": {code}, "password": {"a password of my own"}})
	}
	if a = set(newChallenge, oldCode); a.code != 401 || !strings.Contains(faultAt(t, a, "code"), "newest mail") {
		t.Errorf("the code of the older mail on the newer page: %d %s", a.code, a.body)
	}
	stranger := &tab{r: p, cookies: map[string]string{"__Host-z0_reset": b.cookies["__Host-z0_reset"]}}
	if a = set(oldChallenge, oldCode); a.code != 303 {
		t.Errorf("the older page with its own code: %d %s", a.code, a.body)
	}
	if again := stranger.open(t, "/forgot?sent=1"); one(t, pageCode, again.body) != newChallenge {
		t.Errorf("a page elsewhere tells that a password was set: %s", again.body)
	}
	if a = set(newChallenge, newCode); a.code != 401 {
		t.Errorf("the newer code after the password was set: %d", a.code)
	}
}

// What PostgreSQL cannot hold, a zero byte or a byte that is not UTF-8, is refused by the pages as a form or a link that is not valid: never the "try
// again later" of a fault of the server, which writes a line of error for anybody who asks.
func TestThePagesRefuseTextTheDatabaseCannotHold(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	_, token := r.invite(t, "new@example.com")
	b := p.tab()
	b.open(t, "/forgot")
	challenge := strings.Repeat("a", 43)
	for name, bad := range map[string]string{"a zero byte": "a\x00", "no UTF-8": "a\xff"} {
		for what, link := range map[string]url.Values{"the token": {"token": {bad}, "client_id": {"web"}}, "the client": {"token": {token}, "client_id": {bad}}} {
			if a := b.open(t, "/invitation?"+link.Encode()); a.code != 401 || !strings.Contains(a.body, "ask the person who invited you") {
				t.Errorf("%s in %s of the link: %d %s", name, what, a.code, a.body)
			}
		}
		for what, form := range map[string]url.Values{
			"/forgot":          {"challenge": {challenge}, "username": {bad + "@example.com"}, "code": {"12345678"}, "password": {"a password of my own"}},
			"/forgot?sent=1":   {"username": {bad + "@example.com"}},
			"/invitation":      {"token": {token}, "client_id": {bad}, "password": {"a password of my own"}},
			"/invitation?at=2": {"token": {bad}, "client_id": {"web"}, "password": {"a password of my own"}},
		} {
			if a := b.form(t, what, form); a.code != 400 || !strings.Contains(a.body, "the form is not valid") {
				t.Errorf("%s in a form to %s: %d %s", name, what, a.code, a.body)
			}
		}
	}
}

// The account is a return of the login: somebody with no session comes back to the page of it they asked, and somebody who asked it for a second factor
// after an older sign-in is told what the sign-in is for, in words of its own, and comes back to press the button again.
func TestTheLoginLeadsBackToTheAccount(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	r.user(t, "ann@example.com")
	b := p.tab()
	for target, back := range map[string]string{"/account": "%2Faccount", "/account?notice=password": "%2Faccount", "/account/password": "%2Faccount%2Fpassword"} {
		if a := b.open(t, target); a.code != 401 || !strings.Contains(a.body, `id="signin_link" href="/login?return=`+back+`"`) {
			t.Errorf("%s with no session: %d %s", target, a.code, a.body)
		}
	}
	b.open(t, "/login?return=%2Faccount")
	if a := b.form(t, "/account/revoke", url.Values{"id": {"x"}}); a.code != 401 || !strings.Contains(a.body, `href="/login?return=%2Faccount"`) {
		t.Errorf("a form of the account with no session: %d %s", a.code, a.body)
	}
	for to, want := range map[string]string{"/account": "/account", "/account/password": "/account/password", "/accounts": "/app", "/account/../orders": "/app", "//evil.example/account": "/app", "/account%2f..%2f..": "/app"} {
		if a := b.login(t, "ann@example.com", to); a.code != 303 || a.to != want {
			t.Errorf("a login that returns to %s: %d %q, want %q", to, a.code, a.to, want)
		}
	}
	setUp := url.Values{"request": {one(t, hiddenRequest, b.open(t, "/account").body)}}
	b.age(t, 11*time.Minute, false)
	a := b.form(t, "/mfa/enrol", setUp)
	if a.code != 303 || a.to != "/login?return=%2Faccount&notice=enrol" {
		t.Fatalf("the setting up after an old sign-in: %d %q", a.code, a.to)
	}
	if a = b.open(t, a.to); !strings.Contains(a.body, "Setting up a second factor needs a sign-in of the last ten minutes.") || strings.Contains(a.body, "What you asked for") {
		t.Errorf("the login it leads to: %s", a.body)
	}
	if a = b.login(t, "ann@example.com", "/account"); a.to != "/account" {
		t.Errorf("the way back: %d %q", a.code, a.to)
	}
	a = b.form(t, "/mfa/enrol", setUp)
	a = b.form(t, "/mfa/enrol", url.Values{"request": {"/account"}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {r.code(t, pageSecret(t, a.body), 0)}})
	if a.code != 200 || !strings.Contains(a.body, `id="recovery_codes"`) || one(t, hiddenRequest, a.body) != "/account" {
		t.Fatalf("the first code: %d %s", a.code, a.body)
	}
	if a = b.open(t, "/consent?request=%2Faccount"); a.code != 303 || a.to != "/account" {
		t.Errorf("after the recovery codes: %d %q", a.code, a.to)
	}
}

// The account changes its password with the one it has, keeps this browser signed in and no other, and says so; what is wrong is said at its field. A
// second factor is set up from there too, by the QR code or the letters of the same key, and is then on.
func TestTheAccountPageChangesThePasswordAndSetsUpAFactor(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	r.user(t, "ann@example.com")
	b, other := p.signedIn(t, "ann@example.com"), p.signedIn(t, "ann@example.com")
	p.signedIn(t, "ann@example.com")
	a := b.open(t, "/account")
	if !strings.Contains(a.body, `href="/account/password"`) || !strings.Contains(a.body, "ann@example.com") {
		t.Fatalf("the account: %d %s", a.code, a.body)
	}
	for text, want := range map[string]int{"Last recorded activity": 3, "Activity after sign-in is not recorded": 1, "Review sign-out": 4, "You will stay signed in here": 3} {
		if n := strings.Count(a.body, text); n != want {
			t.Errorf("%q: %d, want %d", text, n, want)
		}
	}
	for where, want := range map[string]int{"This browser": 1, "Another browser": 2, "An app or a program": 1} { // (the last is the sign-in by the API that proved the address)
		if n := strings.Count(a.body, "<b>"+where+"</b>"); n != want {
			t.Errorf("signed in at %q: %d, want %d", where, n, want)
		}
	}
	for target, a := range map[string]answer{"/account/password": p.tab().open(t, "/account/password"), "its form": p.tab().form(t, "/account/password", url.Values{"csrf": {"x"}})} {
		if a.code != 401 && a.code != 400 {
			t.Errorf("%s with no session: %d", target, a.code)
		}
	}
	if a := b.open(t, "/account/password"); a.code != 200 || !strings.Contains(a.body, `autocomplete="current-password"`) || !strings.Contains(a.body, `autocomplete="new-password"`) ||
		!strings.Contains(a.body, `id="forgot_link" href="/forgot?request=%2Faccount"`) || strings.Index(a.body, `id="after"`) > strings.Index(a.body, `id="submit_button"`) {
		t.Fatalf("the page: %d %s", a.code, a.body) // (the way on of somebody with no password, and what ends, said before the button)
	}
	const next = "a password of my own"
	for _, c := range []struct {
		current, next, field string
		code                 int
	}{{"not my password", next, "current", 403}, {"", next, "current", 403}, {pw, "short", "password", 400}, {pw, "localhost", "password", 400}} {
		if a := b.form(t, "/account/password", url.Values{"current": {c.current}, "password": {c.next}}); a.code != c.code || faultAt(t, a, c.field) == "" {
			t.Errorf("%q for %q: %d %s", c.next, c.current, a.code, a.body)
		}
	}
	b.age(t, 20*time.Minute, false) // the password it has now stands in for a new sign-in
	a = b.form(t, "/account/password", url.Values{"current": {pw}, "password": {next}})
	if a.code != 303 || a.to != "/account?notice=password" {
		t.Fatalf("the change: %d %s", a.code, a.body)
	}
	if a = b.open(t, a.to); !strings.Contains(a.body, "Your password is changed") {
		t.Errorf("the account after it: %s", a.body)
	}
	b.in(t, "the browser that changed it")
	other.out(t, "another browser")
	if a = p.tab().login(t, "ann@example.com", "/app"); a.code != 401 {
		t.Errorf("the old password: %d", a.code)
	}

	fresh := p.tab()
	fresh.open(t, "/login?return=%2Fapp")
	if a = fresh.form(t, "/login", url.Values{"request": {"/app"}, "username": {"ann@example.com"}, "password": {next}}); a.code != 303 {
		t.Fatalf("the new password: %d %s", a.code, a.body)
	}
	home := one(t, hiddenRequest, fresh.open(t, "/account").body)
	a = fresh.form(t, "/mfa/enrol", url.Values{"request": {home}})
	if a.code != 200 || !strings.Contains(a.body, `<svg id="totp_qr"`) || strings.Contains(a.h.Get("Content-Security-Policy"), "script-src") || strings.Contains(a.h.Get("Content-Security-Policy"), "unsafe") {
		t.Fatalf("the setting up: %d %v %s", a.code, a.h, a.body)
	}
	a = fresh.form(t, "/mfa/enrol", url.Values{"request": {home}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {r.code(t, pageSecret(t, a.body), 0)}})
	if a.code != 200 || !strings.Contains(a.body, `id="recovery_codes"`) {
		t.Fatalf("its first code: %d %s", a.code, a.body)
	}
	if a = fresh.open(t, "/account"); !strings.Contains(a.body, "On. After your password") || strings.Contains(a.body, `id="setup_button"`) {
		t.Errorf("the account with a factor on: %s", a.body)
	}
	if a = fresh.form(t, "/account/password", url.Values{"current": {next}, "password": {"the third password"}}); a.code != 303 {
		t.Errorf("a change by a sign-in with the factor: %d %s", a.code, a.body)
	}
}

// An application with no pages of its own has no login to send the person to: the page of the invitation says what was done, and an authorization request
// is carried through a forgotten password.
func TestTheFormsWithNoPagesOfTheApplication(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	b := (&pagesRig{tokRig: r.tokRig}).tab()
	_, token := r.invite(t, "new@example.com")
	b.open(t, "/invitation?token="+token+"&client_id="+rigClientID)
	if a := b.form(t, "/invitation", url.Values{"token": {token}, "client_id": {rigClientID}, "password": {"a password of my own"}}); a.code != 200 || !strings.Contains(a.body, "The invitation is accepted.") || strings.Contains(a.body, `href="/login`) {
		t.Errorf("the accept: %d %s", a.code, a.body)
	}
	if a := b.open(t, "/forgot?request=abc%2Fdef"); !strings.Contains(a.body, `href="/login?request=abc%2Fdef"`) {
		t.Errorf("the way back to a request: %s", a.body)
	}
	if a := b.form(t, "/forgot", url.Values{"request": {"abc/def"}, "username": {"new@example.com"}}); a.code != 303 || a.to != "/forgot?request=abc%2Fdef&sent=1" {
		t.Errorf("a code asked for on the way of a request: %d %q", a.code, a.to)
	}
	if a := b.open(t, "/account"); a.code != 401 || strings.Contains(a.body, `href="/login`) {
		t.Errorf("the account with no session: %d %s", a.code, a.body)
	}
}
