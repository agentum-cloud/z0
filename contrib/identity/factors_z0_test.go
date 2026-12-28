// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// The passkeys and the recovery codes on the pages of the account: each write is the API's, with its login, its factor, its rows and its mail.

const (
	newPasskey  = "/account/passkey"
	renameIt    = "/account/passkey/rename"
	removeIt    = "/account/passkey/remove"
	newCodes    = "/account/codes"
	againNotice = "&notice=again"
)

var shownCode = regexp.MustCompile(`<li><code>([^<]+)</code></li>`)

// options presses the button of the page of a new passkey, as its script does.
func (b *tab) options(t *testing.T) (answer, string) {
	t.Helper()
	a := b.form(t, newPasskey+"/options", url.Values{})
	var o struct{ Challenge string }
	_ = json.Unmarshal([]byte(a.body), &o)
	return a, o.Challenge
}

// made posts what the script makes of the authenticator's answer.
func (b *tab) made(t *testing.T, name string, answered map[string]any) answer {
	t.Helper()
	return b.form(t, newPasskey, url.Values{"name": {name}, "credential": {jsonAny(answered)}})
}

// makes adds a passkey of key through the page, which ends in the page of the codes for a person who had none left, and goes on to the account.
func (b *tab) makes(t *testing.T, name string, key *webauthntest.Authenticator) {
	t.Helper()
	a, challenge := b.options(t)
	if a.code != 200 || challenge == "" || a.h.Get("Cache-Control") != "no-store" {
		t.Fatalf("the options: %d %s", a.code, a.body)
	}
	a = b.made(t, name, key.RegistrationJSON(challenge, pkOrigin, pkRP))
	if a.code == 200 && strings.Contains(a.body, `id="recovery_codes"`) {
		a = b.open(t, "/consent?request="+url.QueryEscape(html.UnescapeString(one(t, hiddenRequest, a.body))))
	}
	if a.code != 303 || a.to != "/account?notice=passkey" {
		t.Fatalf("a passkey made at the page: %d %q %s", a.code, a.to, a.body)
	}
}

// byPasskey is a tab of whoever holds key, signed in with it alone: a login of two factors.
func (r *pagesRig) byPasskey(t *testing.T, key *webauthntest.Authenticator) *tab {
	t.Helper()
	b := r.tab()
	b.open(t, "/login?return=%2Faccount")
	if a := b.form(t, "/login/passkey", url.Values{"request": {"/account"}, "credential": {jsonAny(r.assertion(t, key, ""))}}); a.code != 303 || a.to != "/account" {
		t.Fatalf("the sign-in with a passkey: %d %q %s", a.code, a.to, a.body)
	}
	return b
}

// passkeys are the live passkeys of the user, "id name" each.
func (r *tokRig) passkeys(t *testing.T, user string) (ids []string, names string) {
	t.Helper()
	rows, err := r.pool.Query(t.Context(), `SELECT id::text, name FROM passkeys WHERE user_id = $1 AND deleted_at IS NULL ORDER BY registered_at, id`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		ids, names = append(ids, id), names+name+";"
	}
	return ids, names
}

// authenticator turns an authenticator on for the user, whose codes nobody can make.
func (r *tokRig) authenticator(t *testing.T, user string) {
	t.Helper()
	r.sql(t, `INSERT INTO mfa (id, user_id, secret, created_at, confirmed_at) VALUES (gen_random_uuid(), $1, '`+identity.AnySeal+`', now(), now())`, user)
}

// notified waits for the mail of this purpose, over the others.
func (i inbox) notified(t *testing.T, purpose string) {
	t.Helper()
	for m := i.next(t); m.Purpose != purpose; {
		m = i.next(t)
	}
}

// A person makes a passkey on the page of their account, signs in with it alone, gives it another name, makes a second one and removes the first. Opening a
// page writes nothing and begins no ceremony. The page says what a passkey changes: before the first one, that the password alone signs in no more; with a
// single one, what its loss means; before the removal, what is left. The person is told by a mail of each factor added and removed.
func TestAPasskeyIsMadeRenamedAndRemovedOnTheAccountPage(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	ann, _ := r.user(t, "ann@example.com")
	b := p.signedIn(t, "ann@example.com")
	a := b.open(t, "/account")
	for _, want := range []string{`id="passkeys"`, `id="passkeys_what"`, `id="add_passkey" href="/account/passkey" hidden`} {
		if !strings.Contains(a.body, want) {
			t.Errorf("the account of a person with nothing lacks %s: %s", want, a.body)
		}
	}
	if strings.Contains(a.body, `id="lone"`) || strings.Contains(a.body, `id="codes_link"`) || !strings.Contains(a.body, "Off. With one") {
		t.Errorf("the account of a person with nothing: %s", a.body)
	}
	if !strings.Contains(html.UnescapeString(a.body), `"allAcceptedCredentialIds":[]`) {
		t.Errorf("the password manager is not told that no passkey is left: %s", a.body)
	}
	for range 3 {
		if a = b.open(t, newPasskey); a.code != 200 || !strings.Contains(a.body, `id="new_passkey"`) || !strings.Contains(a.body, `value="Passkey"`) || !strings.Contains(a.body, "your password alone does not sign you in") {
			t.Fatalf("the page of a new passkey: %d %s", a.code, a.body)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM passkey_challenge WHERE purpose = 'registration'`); n != 0 {
		t.Errorf("opening the page began %d ceremonies", n)
	}
	key := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
	b.makes(t, "The phone & <b>co</b>", key)
	r.mails.notified(t, identity.PurposeFactorAdded)
	ids, names := r.passkeys(t, ann)
	if len(ids) != 1 || names != "The phone & <b>co</b>;" {
		t.Fatalf("the passkeys: %v %q", ids, names)
	}
	a = b.open(t, "/account?notice=passkey")
	for _, want := range []string{"Your passkey is ready.", "<b>The phone &amp; &lt;b&gt;co&lt;/b&gt;</b>", "not used yet", `id="lone"`, "On. After your password you are asked for your passkey.", `href="` + removeIt + `?id=` + ids[0] + `"`} {
		if !strings.Contains(a.body, want) {
			t.Errorf("the account with a passkey lacks %q: %s", want, a.body)
		}
	}
	if strings.Contains(a.body, "data-accepted") {
		t.Error("a login of one factor, with one on, is given the ids of the credentials")
	}

	c := p.byPasskey(t, key)
	if a = c.open(t, "/account"); !strings.Contains(a.body, "last used on") || !strings.Contains(html.UnescapeString(a.body), `"rpId":"localhost"`) || !strings.Contains(html.UnescapeString(a.body), s(key.AuthenticationJSON("x", pkOrigin, pkRP), "id")) {
		t.Errorf("the account after a sign-in with the passkey: %s", a.body)
	}
	if a = c.open(t, renameIt+"?id="+strings.ToUpper(ids[0])); a.code != 200 || !strings.Contains(a.body, `value="The phone &amp; &lt;b&gt;co&lt;/b&gt;"`) || !strings.Contains(a.body, `maxlength="100"`) {
		t.Errorf("the page of another name: %d %s", a.code, a.body)
	}
	for _, bad := range []string{"", "  ", strings.Repeat("é", 101)} {
		if a = c.form(t, renameIt, url.Values{"id": {ids[0]}, "name": {bad}}); a.code != 400 || faultAt(t, a, "name") == "" {
			t.Errorf("the name %q: %d %s", bad, a.code, a.body)
		}
	}
	if a = c.form(t, renameIt, url.Values{"id": {ids[0]}, "name": {" " + strings.Repeat("é", 100) + " "}}); a.code != 303 || a.to != "/account" {
		t.Errorf("another name: %d %q %s", a.code, a.to, a.body)
	}
	if _, names = r.passkeys(t, ann); names != strings.Repeat("é", 100)+";" {
		t.Errorf("after the renaming: %q", names)
	}
	if n := r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'passkey' AND op = 'patch' AND coalesce(handler, '') <> ''`); n != 0 {
		t.Errorf("%d renamings are a handler's and not the person's", n)
	}

	if a = c.open(t, removeIt+"?id="+ids[0]); a.code != 200 || !strings.Contains(a.body, "Remove this passkey?") || !strings.Contains(a.body, "It is your only second factor.") {
		t.Errorf("the question before the only factor goes: %d %s", a.code, a.body)
	}
	second := webauthntest.New(webauthntest.EdDSA, handleOf(t, ann))
	if a = c.open(t, newPasskey); !strings.Contains(a.body, `value="Passkey 2"`) || strings.Contains(a.body, `id="first"`) {
		t.Errorf("the page of a second passkey: %s", a.body)
	}
	c.makes(t, "", second)
	r.mails.notified(t, identity.PurposeFactorAdded)
	if a = c.open(t, "/account"); strings.Contains(a.body, `id="lone"`) {
		t.Error("a person with two passkeys is told they have one")
	}
	if a = c.open(t, removeIt+"?id="+ids[0]); strings.Contains(a.body, "only second factor") {
		t.Errorf("the question with another passkey left: %s", a.body)
	}
	if n, _ := r.passkeys(t, ann); len(n) != 2 {
		t.Fatalf("the question removed a passkey: %v", n)
	}
	if a = c.form(t, removeIt, url.Values{"id": {ids[0]}}); a.code != 303 || a.to != "/account?notice=removed" {
		t.Fatalf("the removal: %d %q %s", a.code, a.to, a.body)
	}
	r.mails.notified(t, identity.PurposeFactorRemoved)
	r.mails.none(t, "one notice for a removal")
	if left, names := r.passkeys(t, ann); len(left) != 1 || left[0] == ids[0] || names != "Passkey;" {
		t.Errorf("after the removal: %v %q", left, names)
	}
	if code, _ := r.passkeyLogin(t, key, ""); code != 401 {
		t.Errorf("the removed passkey signs in: %d", code)
	}
	if a = c.open(t, "/account?notice=removed"); !strings.Contains(a.body, "The passkey is removed.") || strings.Contains(html.UnescapeString(a.body), s(key.AuthenticationJSON("x", pkOrigin, pkRP), "id")) {
		t.Errorf("the account after the removal: %s", a.body)
	}
	if a = c.form(t, removeIt, url.Values{"id": {ids[0]}}); a.code != 404 {
		t.Errorf("the removal once more: %d", a.code)
	}
}

// What the check of a credential write refuses at the routes it refuses at the pages, and nothing is written: no session, a login too old, one of one factor
// where one is on (each leads through the sign-in and back to the page, with nothing done), somebody else's passkey, the last way to sign in, a challenge
// begun by another session, an answer made for another site, a form with no CSRF token of the browser's and one of another site.
// Law: Passkey.cred_write_check
// Law: Passkey.last_signin_kept
func TestThePasskeyPagesRefuseWhatTheRoutesRefuse(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	ann, _ := r.user(t, "ann@example.com")
	bob, btk := r.user(t, "bob@example.com")
	theirs := r.mustAddPasskey(t, bob, s(btk, "access_token"), webauthntest.New(webauthntest.ES256, handleOf(t, bob)))
	first := p.signedIn(t, "ann@example.com") // a login of one factor, from before the passkey
	key := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
	first.makes(t, "mine", key)
	ids, _ := r.passkeys(t, ann)
	mine := ids[0]
	b := p.byPasskey(t, key)
	r.authenticator(t, ann)
	state := func() string {
		t.Helper()
		return fmt.Sprint(r.passkeys(t, ann)) + fmt.Sprint(r.passkeys(t, bob)) + r.factorState(t)
	}
	before := state()
	same := func(what string) {
		t.Helper()
		if now := state(); now != before {
			t.Errorf("%s wrote something:\n%s\n%s", what, before, now)
		}
	}
	back := func(page string) string { return "/login?return=" + url.QueryEscape(page) + againNotice }
	writes := []struct {
		path string
		f    url.Values
		back string
	}{{newPasskey, url.Values{"name": {"x"}}, newPasskey}, {removeIt, url.Values{"id": {mine}}, removeIt + "?id=" + mine}, {newCodes, url.Values{}, newCodes}}
	refused := func(what string, b *tab) {
		t.Helper()
		for _, w := range writes {
			if a := b.open(t, w.back); a.code != 303 || a.to != back(w.back) {
				t.Errorf("%s opens %s: %d %q", what, w.back, a.code, a.to)
			}
			if a := b.form(t, w.path, w.f); a.code != 303 || a.to != back(w.back) {
				t.Errorf("%s posts %s: %d %q %s", what, w.path, a.code, a.to, a.body)
			}
			delete(w.f, "csrf")
		}
		if a, challenge := b.options(t); a.code != 401 && a.code != 403 || challenge != "" {
			t.Errorf("%s gets options: %d %s", what, a.code, a.body)
		}
		same(what)
	}
	refused("a login of one factor", first)
	if a := first.form(t, renameIt, url.Values{"id": {mine}, "name": {"mine"}}); a.code != 303 { // a name is no credential, here as at the route
		t.Errorf("a renaming by a login of one factor: %d %s", a.code, a.body)
	}
	if a := b.open(t, back(newPasskey)); !strings.Contains(a.body, "you come back to the same page") {
		t.Errorf("the login does not say why: %s", a.body)
	}
	_, begun := b.options(t)
	b.age(t, 11*time.Minute, false)
	refused("a login of eleven minutes ago", b)
	if a := b.made(t, "late", webauthntest.New(webauthntest.ES256, handleOf(t, ann)).RegistrationJSON(begun, pkOrigin, pkRP)); a.code != 303 || a.to != back(newPasskey) {
		t.Errorf("a ceremony whose login grew old: %d %q", a.code, a.to)
	}
	same("a ceremony whose login grew old")
	b = p.byPasskey(t, key)

	nobody := p.tab()
	nobody.open(t, "/login?return=%2Faccount")
	for page, to := range map[string]string{newPasskey: newPasskey, newCodes: newCodes, removeIt + "?id=" + mine: removeIt + "?id=" + mine, renameIt + "?id=" + mine: renameIt + "?id=" + mine, removeIt + "?id=//evil.example": "/account"} {
		if a := nobody.open(t, page); a.code != 401 || !strings.Contains(a.body, `href="/login?return=`+url.QueryEscape(to)+`"`) {
			t.Errorf("%s with no session: %d %s", page, a.code, a.body)
		}
	}
	for _, path := range []string{newPasskey, newPasskey + "/options", renameIt, removeIt, newCodes} {
		if a := nobody.form(t, path, url.Values{"id": {mine}, "name": {"x"}}); a.code != 401 {
			t.Errorf("%s posted with no session: %d", path, a.code)
		}
		if a := b.form(t, path, url.Values{"id": {mine}, "name": {"x"}, "csrf": {"x"}}); a.code != 400 {
			t.Errorf("%s with no token of the browser's: %d", path, a.code)
		}
		if a := b.form(t, path, url.Values{"id": {mine}, "name": {"x"}}, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"); a.code != 403 {
			t.Errorf("%s posted by another site: %d", path, a.code)
		}
	}
	same("a form of nobody or of another site")

	for _, id := range []string{theirs, "00000000-0000-4000-8000-000000000000", "x", ""} { // told alike
		for _, path := range []string{renameIt, removeIt} {
			if a := b.open(t, path+"?id="+id); a.code != 404 || strings.Contains(a.body, "Passkey") {
				t.Errorf("%s of %q: %d %s", path, id, a.code, a.body)
			}
			if a := b.form(t, path, url.Values{"id": {id}, "name": {"taken"}}); a.code != 404 {
				t.Errorf("%s of %q posted: %d %s", path, id, a.code, a.body)
			}
		}
	}
	same("a passkey that is not the person's")

	other := p.byPasskey(t, key)
	_, challenge := other.options(t)
	fresh := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
	if a := b.made(t, "stolen", fresh.RegistrationJSON(challenge, pkOrigin, pkRP)); a.code != 400 || !strings.Contains(a.body, "The passkey was not made.") || !strings.Contains(a.body, `value="stolen"`) {
		t.Errorf("a challenge begun by another session: %d %s", a.code, a.body)
	}
	_, challenge = b.options(t)
	if a := b.made(t, "phished", fresh.RegistrationJSON(challenge, "https://evil.example", pkRP)); a.code != 400 {
		t.Errorf("an answer made for another site: %d %s", a.code, a.body)
	}
	_, challenge = b.options(t)
	if a := b.made(t, "again", key.RegistrationJSON(challenge, pkOrigin, pkRP)); a.code != 409 || !strings.Contains(a.body, "on your account already") {
		t.Errorf("a passkey registered before: %d %s", a.code, a.body)
	}
	for what, credential := range map[string]string{"none": "", "no JSON": "{", "no answer": "{}"} {
		if a := b.form(t, newPasskey, url.Values{"name": {"x"}, "credential": {credential}}); a.code != 400 || !strings.Contains(a.body, "The passkey was not made.") {
			t.Errorf("a credential that is %s: %d %s", what, a.code, a.body)
		}
	}
	same("a ceremony that is not right")

	r.sql(t, `DELETE FROM password WHERE user_id = $1`, ann)
	if a := b.form(t, removeIt, url.Values{"id": {mine}}); a.code != 409 || !strings.Contains(a.body, "your only way to sign in") || !strings.Contains(a.body, "Remove this passkey?") {
		t.Errorf("the last way to sign in: %d %s", a.code, a.body)
	}
	same("the removal of the last way to sign in")
}

// The rows that judge the routes judge the pages: a table that denies an action, a rename or a removal denies it here, one that asks a newer login leads to the
// sign-in, and a row that lets in the login of a page is met with that login. Passkeys the rows do not show are not listed, and the page says so.
func TestTheRowsJudgeThePasskeyPages(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	ann, _ := r.user(t, "ann@example.com")
	key := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
	p.signedIn(t, "ann@example.com").makes(t, "mine", key)
	b := p.byPasskey(t, key)
	r.authenticator(t, ann)
	ids, _ := r.passkeys(t, ann)
	_, codes, _ := strings.Cut(r.factorState(t), "|")
	const rules = "The rules of this application do not let you do this."
	deny := func(res, when string) {
		t.Helper()
		if res == "passkey" { // (a table that denies the module its own writes of a passkey is not put in force)
			when = `{"field":"$request.handler","ne":"identity"},` + when
		}
		narrow(t, r.srv.URL, identity.RigEntry(res, identity.Before(`{"key":"denied","when":{"all":[`+when+`]},"then":{"effect":"deny"}}`)))
	}
	for _, c := range []struct{ res, action, path string }{{"user", "begin_passkey", newPasskey}, {"user", "add_passkey", newPasskey}, {"user", "regenerate_recovery_codes", newCodes}, {"passkey", "patch", renameIt}, {"passkey", "delete", removeIt}} {
		_, challenge := b.options(t)
		deny(c.res, `{"field":"$request.action","eq":"`+c.action+`"}`)
		f := url.Values{"id": ids, "name": {"another"}}
		if c.action == "add_passkey" {
			f.Set("credential", jsonAny(webauthntest.New(webauthntest.ES256, handleOf(t, ann)).RegistrationJSON(challenge, pkOrigin, pkRP)))
		}
		if a := b.form(t, c.path, f); a.code != 403 || !strings.Contains(a.body, rules) {
			t.Errorf("%s denied: %d %s", c.action, a.code, a.body)
		}
		if now, names := r.passkeys(t, ann); !slices.Equal(now, ids) || names != "mine;" || !strings.HasSuffix(r.factorState(t), codes) {
			t.Errorf("%s denied wrote something: %v %q", c.action, now, names)
		}
		narrow(t, r.srv.URL, identity.RigEntry(c.res))
	}
	// the rows see the login of the page: its age and its kind, and no handler
	b.age(t, 3*time.Minute, false)
	for action, path := range map[string]string{"patch": renameIt, "delete": removeIt} {
		deny("passkey", `{"field":"$request.action","eq":"`+action+`"},{"field":"$request.auth_age","gt":120}`)
		a := b.form(t, path, url.Values{"id": ids, "name": {"another"}})
		if again := a.code == 303 && a.to == "/login?return="+url.QueryEscape(path+"?id="+ids[0])+againNotice; again != (action == "delete") || !again && (a.code != 403 || !strings.Contains(a.body, rules)) {
			t.Errorf("a row that asks %s a newer login: %d %q %s", action, a.code, a.to, a.body)
		}
		deny("passkey", `{"field":"$request.action","eq":"`+action+`"},{"field":"$request.token","eq":"session"}`)
		if a := b.form(t, path, url.Values{"id": ids, "name": {"another"}}); a.code != 403 {
			t.Errorf("a row that denies %s to the login of a page: %d", action, a.code)
		}
	}
	// a name is written with no login: a row that reads one could decide it, so no sign-in lets it through and none is asked for
	deny("passkey", `{"field":"$request.auth_age","gt":3600}`)
	if a := b.form(t, renameIt, url.Values{"id": ids, "name": {"another"}}); a.code != 403 || !strings.Contains(a.body, rules) {
		t.Errorf("a name under a row that reads the login: %d %s", a.code, a.body)
	}
	deny("passkey", `{"field":"$request.action","eq":"get"}`)
	if a := b.open(t, "/account"); a.code != 200 || !strings.Contains(a.body, `id="passkeys_shut"`) || strings.Contains(a.body, "<b>mine</b>") || strings.Contains(a.body, "data-accepted") {
		t.Errorf("passkeys the rows hide: %d %s", a.code, a.body)
	}
	narrow(t, r.srv.URL, identity.RigEntry("passkey", identity.Before(`{"key":"no-list","when":{"field":"$request.action","eq":"list"},"then":{"effect":"deny"}}`)))
	if a := b.open(t, removeIt+"?id="+ids[0]); a.code != 404 {
		t.Errorf("the question about a passkey the rows do not list: %d", a.code)
	}
	narrow(t, r.srv.URL, identity.RigEntry("passkey"))
	if a := b.form(t, removeIt, url.Values{"id": ids}); a.code != 303 { // the control
		t.Errorf("under the rig's rows: %d %s", a.code, a.body)
	}
}

// Two browsers of a person with no password remove their two passkeys at once: both have read, and wait for the row of the person, which the test holds. One is
// removed and the other stays, as the last way to sign in.
// Law: Passkey.last_signin_kept
func TestTwoRemovalsAtOnceLeaveAWayToSignIn(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	ann, _ := r.user(t, "ann@example.com")
	first, second := webauthntest.New(webauthntest.ES256, handleOf(t, ann)), webauthntest.New(webauthntest.EdDSA, handleOf(t, ann))
	p.signedIn(t, "ann@example.com").makes(t, "one", first)
	tabs := []*tab{p.byPasskey(t, first)}
	tabs[0].makes(t, "two", second)
	tabs = append(tabs, p.byPasskey(t, second))
	r.sql(t, `DELETE FROM password WHERE user_id = $1`, ann)
	ids, _ := r.passkeys(t, ann)
	ctx := context.Background()
	hold, err := r.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hold.Rollback(ctx) }) // a failure leaves nobody waiting
	if _, err = hold.Exec(ctx, `SELECT FROM users WHERE id = $1 FOR UPDATE`, ann); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	codes := make([]int, len(tabs))
	for i, b := range tabs {
		wg.Go(func() { codes[i] = b.form(t, removeIt, url.Values{"id": {ids[i]}}).code })
	}
	identity.WaitForLocks(t, r.pool, len(tabs))
	if err = hold.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if left, _ := r.passkeys(t, ann); !slices.Equal(slices.Sorted(slices.Values(codes)), []int{303, 409}) || len(left) != 1 {
		t.Errorf("two removals at once: %v, and %d passkeys left, want a 303, a 409 and one", codes, len(left))
	}
}

// Whoever has a second factor sees how many recovery codes are left and makes new ones, shown once: the old ones are void, the new ones sign in, a second
// press makes others, and no later page has any. Whoever has none is led back to the account.
func TestNewRecoveryCodesOnTheAccountPage(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	r.user(t, "ann@example.com")
	b := p.signedIn(t, "ann@example.com")
	if a := b.open(t, newCodes); a.code != 303 || a.to != "/account" {
		t.Errorf("the page of the codes with no authenticator: %d %q", a.code, a.to)
	}
	if a := b.form(t, newCodes, url.Values{}); a.code != 303 || a.to != "/account" {
		t.Errorf("new codes with no authenticator: %d %q %s", a.code, a.to, a.body)
	}
	codesOf := func(a answer) (codes []string) {
		for _, m := range shownCode.FindAllStringSubmatch(a.body, -1) {
			codes = append(codes, m[1])
		}
		return codes
	}
	a := b.form(t, "/mfa/enrol", url.Values{"request": {"/account"}})
	a = b.form(t, "/mfa/enrol", url.Values{"request": {"/account"}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {r.code(t, pageSecret(t, a.body), 0)}})
	old := codesOf(a)
	if a.code != 200 || len(old) != 10 || !strings.Contains(a.body, "Your second factor is on.") || !strings.Contains(a.body, `id="copy_codes"`) {
		t.Fatalf("the enrolment: %d %s", a.code, a.body)
	}
	account := func(want string) {
		t.Helper()
		if a := b.open(t, "/account"); !strings.Contains(a.body, want) || !strings.Contains(a.body, `id="codes_link" href="/account/codes"`) || len(codesOf(a)) != 0 {
			t.Errorf("the account lacks %q: %s", want, a.body)
		}
	}
	account("10 left.")
	r.sql(t, `UPDATE recovery SET used_at = now()`)
	account("You have none.")
	if a = b.open(t, newCodes); a.code != 200 || !strings.Contains(a.body, "You have 0 left.") || len(codesOf(a)) != 0 {
		t.Errorf("the page: %d %s", a.code, a.body)
	}
	if n := r.count(t, `SELECT count(*) FROM recovery WHERE used_at IS NULL`); n != 0 {
		t.Error("opening the page made codes")
	}
	a = b.form(t, newCodes, url.Values{})
	fresh := codesOf(a)
	if a.code != 200 || len(fresh) != 10 || slices.Contains(fresh, old[0]) || strings.Contains(a.body, "the ones you had before") || // (they are all spent: none stops working)
		a.h.Get("Cache-Control") != "no-store" ||
		a.h.Get("Referrer-Policy") != "no-referrer" || one(t, hiddenRequest, a.body) != "/account" {
		t.Fatalf("new codes: %d %v %s", a.code, a.h, a.body)
	}
	account("10 left.")
	if a = b.open(t, "/consent?request=%2Faccount"); a.code != 303 || a.to != "/account" {
		t.Errorf("the way on: %d %q", a.code, a.to)
	}
	signs := func(code string) bool {
		t.Helper()
		c := p.tab()
		a := c.login(t, "ann@example.com", "/app")
		return c.form(t, "/mfa", url.Values{"request": {"/app"}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {code}}).code == 303
	}
	if signs(old[1]) || !signs(fresh[0]) || signs(fresh[0]) {
		t.Error("an old code signs in, or a new one does not, once")
	}
	if again := codesOf(b.form(t, newCodes, url.Values{})); len(again) != 10 || slices.Contains(again, fresh[1]) || signs(fresh[1]) || !signs(again[1]) {
		t.Errorf("the button pressed again: %v", again)
	}
	limited := false
	for range 40 {
		a = b.send(t, "POST", newCodes, "application/x-www-form-urlencoded", url.Values{"csrf": {b.cookies[csrfCookie]}}.Encode(), "Sec-Fetch-Site", "same-origin")
		if limited = a.code == 429; limited {
			break
		}
	}
	if !limited || a.h.Get("Retry-After") == "" || !strings.Contains(a.body, "Too many tries.") {
		t.Errorf("many presses: %d %s", a.code, a.body)
	}
}

// The answer of the first right code did not come, or its button was pressed twice: the form sent again says that the factor is on and where new codes are made,
// signed in or not, shows no code, and the way it shows ends with codes that sign in. A challenge that ended for another reason says to sign in again.
func TestALostAnswerOfTheEnrolmentLeadsToNewCodes(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	r.user(t, "ann@example.com")
	b := p.signedIn(t, "ann@example.com")
	begin := func(b *tab) url.Values {
		t.Helper()
		a := b.form(t, "/mfa/enrol", url.Values{"request": {"/account"}})
		return url.Values{"request": {"/account"}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {r.code(t, pageSecret(t, a.body), 0)}}
	}
	expired := begin(b)
	r.sql(t, `UPDATE token SET expires_at = now() WHERE kind = 'enrol'`)
	if a := b.form(t, "/mfa/enrol", expired); a.code != 401 || strings.Contains(a.body, `id="account_link"`) {
		t.Errorf("an enrolment that ended: %d %s", a.code, a.body)
	}
	form := begin(b)
	lost := &tab{r: p, cookies: map[string]string{sessionCookie: b.cookies[sessionCookie], csrfCookie: b.cookies[csrfCookie]}}
	if a := b.form(t, "/mfa/enrol", form); a.code != 200 {
		t.Fatalf("the first code: %d %s", a.code, a.body)
	}
	for who, want := range map[*tab]string{b: "/account", lost: "/login?return=%2Faccount"} {
		a := who.form(t, "/mfa/enrol", form)
		if a.code != 409 || !strings.Contains(a.body, "Your second factor is on") || !strings.Contains(a.body, "Make new recovery codes") || !strings.Contains(a.body, `id="account_link" href="`+want+`"`) || shownCode.MatchString(a.body) {
			t.Errorf("the form once more, on to %s: %d %s", want, a.code, a.body)
		}
	}
	if a := b.form(t, newCodes, url.Values{}); a.code != 200 || len(shownCode.FindAllString(a.body, -1)) != 10 {
		t.Errorf("the new codes: %d %s", a.code, a.body)
	}
	r.sql(t, `DELETE FROM mfa`) // an administrator has reset the factor since
	if a := b.form(t, "/mfa/enrol", form); a.code != 401 || strings.Contains(a.body, "Your second factor is on") {
		t.Errorf("the form once more after a reset: %d %s", a.code, a.body)
	}
}

// A passkey that is refused is no fault of the address or the password, which nobody typed: neither is marked, and the focus is on the first with what the page
// says. A wrong password marks both. A notice is heard with the field that has the focus.
func TestTheLoginSaysWhatWentWrongAtTheRightField(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	r.user(t, "ann@example.com")
	b := p.tab()
	field := func(a answer, id string) string {
		return regexp.MustCompile(`<input id="` + id + `"[^>]*>`).FindString(a.body)
	}
	a := b.open(t, "/login?return=%2Fapp&notice=reset")
	if u := field(a, "username"); !strings.Contains(u, `aria-describedby="notice" autofocus`) || !strings.Contains(a.body, `id="passkey_what"`) {
		t.Errorf("a login with a notice: %s", u)
	}
	for _, f := range []string{"username", "password"} {
		if spell := `spellcheck="false" autocapitalize="none" autocorrect="off"`; strings.Contains(field(a, f), spell) != (f == "password") {
			t.Errorf("the spelling of the field %s: %s", f, field(a, f))
		}
	}
	a = b.form(t, "/login/passkey", url.Values{"request": {"/app"}, "credential": {"{}"}})
	if u, w := field(a, "username"), field(a, "password"); a.code != 401 || strings.Contains(u+w, "aria-invalid") || !strings.Contains(u, `aria-describedby="error" autofocus`) || strings.Contains(w, "autofocus") {
		t.Errorf("a refused passkey: %d %s %s", a.code, u, w)
	}
	a = b.form(t, "/login", url.Values{"request": {"/app"}, "username": {"ann@example.com"}, "password": {"not the password"}})
	if u, w := field(a, "username"), field(a, "password"); a.code != 401 || !strings.Contains(u, "aria-invalid") || !strings.Contains(w, "aria-invalid") || !strings.Contains(w, "autofocus") {
		t.Errorf("a wrong password: %d %s %s", a.code, u, w)
	}
	if u := field(b.open(t, "/forgot"), "username"); !strings.Contains(u, `aria-describedby="intro"`) {
		t.Errorf("the field of a page that says something first: %s", u)
	}
}

// An application whose passkeys are of another origin than its pages: none is offered at the login, at the second step or on the account, and the document for
// password managers names no page that makes one. An application with no pages of its own: a login that is too old is told to make a new one, the new
// codes are shown, and the way on from them is the account.
func TestWherePasskeysAreNotOffered(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{opts: []identity.Option{identity.WithPasskeys("example.com", "https://app.example.com")}})
	ann, tk := r.user(t, "ann@example.com")
	r.confirmed(t, s(tk, "access_token"))
	b := r.tab()
	pages := map[string]answer{"the login": b.open(t, "/login?return=%2Fapp"), "the second step": b.login(t, "ann@example.com", "/app")}
	if !strings.Contains(pages["the second step"].body, `id="code"`) {
		t.Fatalf("no second step: %s", pages["the second step"].body)
	}
	cookie, _, err := r.m.BrowserFor(r.app.Context(t.Context()), ann)
	if err != nil {
		t.Fatal(err)
	}
	b.cookies[sessionCookie] = cookie
	pages["the account"] = b.open(t, "/account")
	for name, a := range pages {
		if a.code != 200 || strings.Contains(strings.ToLower(strings.Split(a.body, "<script>")[0]), "passkey_form") || strings.Contains(a.body, `id="add_passkey"`) || strings.Contains(a.body, "passkey of yours") {
			t.Errorf("%s offers a passkey: %d %s", name, a.code, a.body)
		}
	}
	if a := b.open(t, newPasskey); a.code != 404 {
		t.Errorf("the page of a new passkey: %d", a.code)
	}
	if c, out, _ := r.do(t, "GET", "/.well-known/passkey-endpoints", "", ""); c != 200 || out["enroll"] != nil || s(out, "manage") != "http://localhost/account" {
		t.Errorf("passkey-endpoints: %d %v", c, out)
	}

	q := &pagesRig{tokRig: buildRig(t, rigSpec{edit: func(c *identity.Config) { c.Issuer = resource }})}
	bob, btk := q.user(t, "bob@example.com")
	q.confirmed(t, s(btk, "access_token"))
	if cookie, _, err = q.m.BrowserFor(q.app.Context(t.Context()), bob); err != nil {
		t.Fatal(err)
	}
	q.sql(t, `UPDATE token SET amr = 'pwd otp mfa' WHERE digest = $1`, z0.DigestOf(cookie))
	b = q.tab()
	b.cookies[sessionCookie] = cookie
	b.open(t, "/account")
	if a := b.form(t, newCodes, url.Values{}); a.code != 200 || one(t, hiddenRequest, a.body) != "/account" {
		t.Errorf("new codes with no pages of the application: %d %s", a.code, a.body)
	}
	if a := b.open(t, "/consent?request=%2Faccount"); a.code != 303 || a.to != "/account" {
		t.Errorf("the way on with no pages of the application: %d %q", a.code, a.to)
	}
	b.age(t, 11*time.Minute, false)
	if a := b.open(t, newCodes); a.code != 403 || !strings.Contains(a.body, "sign in again from the application") {
		t.Errorf("an old login with no pages of the application: %d %s", a.code, a.body)
	}
}
