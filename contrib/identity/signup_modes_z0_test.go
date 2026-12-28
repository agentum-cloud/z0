// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// The sign-up mode of a client (Accounts.lean doors_of_mode, account_through_admitted_door, global_switch_bypasses, picked_mode_breaks,
// open_default_breaks): each client carries closed, invitation_only or open; one that an admin or the deploy makes without is invitation_only; a sign-up through a client is admitted
// by open alone, an accepted invitation by invitation and open; a registered client and a metadata-document client have none and admit nothing.

// newProviderInviteRig is the app of a provider (an Issuer) that lists the mail plugin and the invitations, whose rows of oauth_client let anyone
// write (the tests patch a client's mode as its admin does). The rig has the open client of every rig of a provider, which its helpers send.
func newProviderInviteRig(t *testing.T) *invRig {
	t.Helper()
	return newProviderInviteRigWith(t, nil)
}

// newProviderInviteRigWith is newProviderInviteRig with a change of the Config (nil: none).
func newProviderInviteRigWith(t *testing.T, edit func(*identity.Config)) *invRig {
	t.Helper()
	mails := make(inbox, 20)
	r := &invRig{mails: mails}
	r.tokRig = newAppRig(t, func(c *identity.Config) {
		c.Issuer = "http://localhost"
		if edit != nil {
			edit(c)
		}
	}, mails.send, nil)
	narrow(t, r.srv.URL, inviteMailTable, tableOf("oauth_client", "", allowAllRow, visitorRow))
	_, tk := r.user(t, "admin@example.com")
	r.admin = s(tk, "access_token")
	setTable(t, r.srv.URL, "invitation", rowsTable("", inviteFlowRows, inviteAdminRow))
	r.mails.next(t) // the verify code of the admin's own sign-up: the inbox is empty for the test
	return r
}

// acceptVia is the accept of an invitation through the client given ("" sends none), with an identity proof when proof is not empty.
func (r *invRig) acceptVia(t *testing.T, token, clientID, proof string) (int, map[string]any) {
	t.Helper()
	body := map[string]string{"token": token, "client_id": clientID}
	if proof != "" {
		body["proof"] = proof
	}
	c, out, _ := r.do(t, "POST", "/auth/invitations/accept", "", jsonOf(body))
	return c, out
}

// signupVia is a sign-up with a password through the client given.
func (r *invRig) signupVia(t *testing.T, email, clientID string) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/auth/signup", "", jsonOf(map[string]string{"email": email, "password": modePassword, "client_id": clientID}))
	return c, out
}

// patchClient is a PATCH of the client with this client_id as the admin of the rig, with the version it has.
func (r *invRig) patchClient(t *testing.T, clientID, body string) (int, map[string]any) {
	t.Helper()
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1`, clientID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	_, _, h := r.do(t, "GET", "/oauth_clients/"+id, r.admin, "")
	c, out, _ := r.do(t, "PATCH", "/oauth_clients/"+id, r.admin, body, "If-Match", h.Get("ETag"))
	return c, out
}

// storedMode is the signup column of the client, "" for NULL.
func (r *invRig) storedMode(t *testing.T, clientID string) string {
	t.Helper()
	var mode string
	if err := r.pool.QueryRow(context.Background(), `SELECT coalesce(signup_mode, '') FROM oauth_clients WHERE client_id = $1`, clientID).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return mode
}

// Law: Accounts.doors_of_mode. A sign-up goes through an open client only (else the 404 of a closed sign-up, nothing written) and an accept through an
// invitation or an open one (else the one 401, the invitation still pending); a client with no mode admits neither; and a PATCH of the mode takes
// effect on the next request, with no restart.
func TestSignupModeDoors(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	cases := []struct {
		client, mode   string
		signup, accept int
	}{
		{"m-closed", "closed", 404, 401},
		{"m-invitation", "invitation_only", 404, 204},
		{"m-open", "open", 202, 204},
		{"m-none", "", 404, 401},
	}
	for _, c := range cases {
		addModeClient(t, r.pool, c.client, c.mode)
	}
	for _, c := range cases {
		email := c.client + "@example.com"
		if code, out := r.signupVia(t, email, c.client); code != c.signup {
			t.Errorf("sign-up through %s: %d %v, want %d", c.client, code, out, c.signup)
		}
		if c.signup == 202 {
			if m := r.mails.next(t); m.To != email || m.Purpose != "verify" {
				t.Errorf("the sign-up through %s mailed %+v", c.client, m)
			}
		}
		if n := r.users(t, email); (n == 1) != (c.signup == 202) || n > 1 {
			t.Errorf("sign-up through %s (%d) made %d users", c.client, c.signup, n)
		}
		id, token := r.invite(t, "inv-"+email)
		if code, out := r.acceptVia(t, token, c.client, ""); code != c.accept {
			t.Errorf("accept through %s: %d %v, want %d", c.client, code, out, c.accept)
		}
		if c.accept == 401 {
			if st, h := r.state(t, id); st != "pending" || !h || r.users(t, "inv-"+email) != 0 {
				t.Errorf("the refused accept through %s wrote: %s %v", c.client, st, h)
			}
			if code, out := r.acceptVia(t, token, "m-open", ""); code != 204 { // the token was not spent: the open client takes it
				t.Errorf("the token after the refusal through %s: %d %v, want 204", c.client, code, out)
			}
		}
	}
	for name, none := range map[string]string{"empty": "", "unknown": "no-such-client"} { // a body that names no client, or one nobody has
		if code, _ := r.signupVia(t, "x-"+name+"@example.com", none); code != 404 {
			t.Errorf("sign-up through %q: %d, want 404", none, code)
		}
		_, token := r.invite(t, "inv-x-"+name+"@example.com")
		if code, _ := r.acceptVia(t, token, none, ""); code != 401 {
			t.Errorf("accept through %q: %d, want 401", none, code)
		}
	}
	// the mode is read in the request: a patch to closed takes effect at once
	if code, out := r.patchClient(t, "m-open", `{"signup_mode":"closed"}`); code != 200 || r.storedMode(t, "m-open") != "closed" {
		t.Fatalf("the patch to closed: %d %v", code, out)
	}
	if code, out := r.signupVia(t, "after@example.com", "m-open"); code != 404 {
		t.Errorf("sign-up after the patch to closed: %d %v, want 404", code, out)
	}
	_, token := r.invite(t, "inv-after@example.com")
	if code, _ := r.acceptVia(t, token, "m-open", ""); code != 401 {
		t.Errorf("accept after the patch to closed: %d, want 401", code)
	}
	if code, out := r.patchClient(t, "m-closed", `{"signup_mode":"open"}`); code != 200 {
		t.Fatalf("the patch to open: %d %v", code, out)
	}
	if code, out := r.signupVia(t, "later@example.com", "m-closed"); code != 202 {
		t.Errorf("sign-up after the patch to open: %d %v, want 202", code, out)
	}
}

// A create through the API that leaves the mode out, or null, makes a client by invitation: an accept goes through it and a sign-up does not. A create with a mode
// stores it, and an admin's patch changes it; a value that is no mode is a 400. The default is of a create alone: a patch that clears the mode leaves none, and
// so does a replace that leaves it out, whatever the client had, so that no door opens by it; one that names a mode has it. A row that admits closed alone
// refuses the create that says nothing.
//
// Law: Accounts.default_is_by_invitation
// Law: Accounts.no_word_no_door
func TestAClientMadeWithNoModeIsByInvitation(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	body := func(name, extra string) string {
		return `{"name":"` + name + `","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read"` + extra + `}`
	}
	if c, out, _ := r.do(t, "POST", "/oauth_clients", r.admin, body("no such mode", `,"signup_mode":"sometimes"`)); c != 400 || !strings.Contains(fmt.Sprint(out), "signup_mode") {
		t.Errorf("a create with a mode that is none: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM oauth_clients WHERE name = 'no such mode'`); n != 0 {
		t.Errorf("a refused create wrote %d rows", n)
	}
	for name, extra := range map[string]string{"left out": "", "null": `,"signup_mode":null`} {
		c, out, _ := r.do(t, "POST", "/oauth_clients", r.admin, body(name, extra))
		cid := s(out, "client_id")
		if c != 201 || out["signup_mode"] != "invitation_only" || r.storedMode(t, cid) != "invitation_only" {
			t.Fatalf("a create with the mode %s: %d %v", name, c, out)
		}
		if code, out := r.signupVia(t, "x@example.com", cid); code != 404 {
			t.Errorf("a sign-up through it: %d %v", code, out)
		}
		_, token := r.invite(t, "inv-"+strings.ReplaceAll(name, " ", "")+"@example.com")
		if code, out := r.acceptVia(t, token, cid, ""); code != 204 {
			t.Errorf("an accept through it: %d %v", code, out)
		}
	}
	c, out, _ := r.do(t, "POST", "/oauth_clients", r.admin, body("with a mode", `,"signup_mode":"closed"`))
	if c != 201 {
		t.Fatalf("a create with a mode: %d %v", c, out)
	}
	cid := s(out, "client_id")
	if got := r.storedMode(t, cid); got != "closed" {
		t.Errorf("the stored mode is %q, want closed", got)
	}
	if code, out := r.patchClient(t, cid, `{"signup_mode":"open"}`); code != 200 || r.storedMode(t, cid) != "open" {
		t.Errorf("the admin's patch to open: %d %v, now %q", code, out, r.storedMode(t, cid))
	}
	if code, out := r.patchClient(t, cid, `{"signup_mode":"sometimes"}`); code != 400 || r.storedMode(t, cid) != "open" {
		t.Errorf("a patch to a value that is no mode: %d %v, now %q", code, out, r.storedMode(t, cid))
	}
	if code, out := r.patchClient(t, cid, `{"signup_mode":null}`); code != 200 || r.storedMode(t, cid) != "" {
		t.Errorf("a patch that clears the mode: %d %v, now %q", code, out, r.storedMode(t, cid))
	}
	var id string
	if err := r.pool.QueryRow(t.Context(), `SELECT id::text FROM oauth_clients WHERE client_id = $1`, cid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, had := range []string{"", "closed", "invitation_only", "open"} {
		for says, want := range map[string]string{"": "", `,"signup_mode":null`: "", `,"signup_mode":"closed"`: "closed", `,"signup_mode":"invitation_only"`: "invitation_only", `,"signup_mode":"open"`: "open"} {
			r.sql(t, `UPDATE oauth_clients SET signup_mode = nullif($1, '') WHERE id = $2`, had, id)
			code, out, _ := r.do(t, "PUT", "/oauth_clients/"+id, r.admin, body("replaced", `,"client_id":"`+cid+`"`+says), "If-Match", r.etagOf(t, "/oauth_clients/"+id, r.admin))
			if got := r.storedMode(t, cid); code != 200 || got != want {
				t.Errorf("a replace of a client that was %q, with %q: %d, now %q, want %q: %v", had, says, code, got, want, out)
			}
		}
	}
	setTable(t, r.srv.URL, "oauth_client", rowsTable("", `{"key":"closed-alone","when":{"any":[{"field":"$request.action","ne":"create"},{"field":"signup_mode","eq":"closed"}]},"then":{"effect":"allow"}}`,
		identity.RigRow("oauth_client", "module-creates-clients")))
	for says, want := range map[string]int{"": 403, `,"signup_mode":"open"`: 403, `,"signup_mode":"closed"`: 201} {
		if c, out, _ := r.do(t, "POST", "/oauth_clients", r.admin, body("under a row", says)); c != want {
			t.Errorf("a create with %q where a row admits closed alone: %d %v, want %d", says, c, out, want)
		}
	}
}

// Law: Accounts.doors_of_mode. A registered client (RFC 7591) has no mode, whatever its body says: it is stored NULL and both doors refuse it, as they
// refuse a metadata-document client (no row); an admin's patch to open admits it.
func TestRegisteredClientHasNoMode(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	r.m.SetRegistration(true, 100, 100)
	c, out, _ := r.do(t, "POST", "/register", "", `{"redirect_uris":["https://app.example.com/cb"],"client_name":"Dynamic","signup_mode":"open"}`)
	if c != 201 {
		t.Fatalf("a registration: %d %v", c, out)
	}
	cid := s(out, "client_id")
	if got := r.storedMode(t, cid); got != "" {
		t.Fatalf("a registered client was stored with the mode %q, want none", got)
	}
	cimd := "https://app.example.com/client.json"
	for _, client := range []string{cid, cimd} {
		if code, out := r.signupVia(t, "dyn@example.com", client); code != 404 {
			t.Errorf("sign-up through %s: %d %v, want 404", client, code, out)
		}
		id, token := r.invite(t, "dyn-inv@example.com")
		if code, out := r.acceptVia(t, token, client, ""); code != 401 {
			t.Errorf("accept through %s: %d %v, want 401", client, code, out)
		}
		if st, _ := r.state(t, id); st != "pending" || r.users(t, "dyn@example.com")+r.users(t, "dyn-inv@example.com") != 0 {
			t.Errorf("a refusal through %s wrote: %s", client, st)
		}
	}
	if code, out := r.patchClient(t, cid, `{"signup_mode":"open"}`); code != 200 {
		t.Fatalf("the admin's patch of the registered client: %d %v", code, out)
	}
	if code, out := r.signupVia(t, "dyn@example.com", cid); code != 202 {
		t.Errorf("sign-up after the patch to open: %d %v, want 202", code, out)
	}
	r.mails.next(t)
	_, token := r.invite(t, "dyn-inv@example.com")
	if code, out := r.acceptVia(t, token, cid, ""); code != 204 {
		t.Errorf("accept after the patch to open: %d %v, want 204", code, out)
	}
}

// Law: Accounts.global_switch_bypasses. With the provider the global switch is gone: New refuses SignupOpen together with Issuer, and the setting
// identity.signup.open is not among the settings of the app (without the provider it is).
func TestSignupOpenRefusedWithIssuer(t *testing.T) {
	t.Parallel()
	pool := identity.NewDB(t, nil)
	_, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true, Issuer: "http://localhost"})
	if err == nil || !strings.Contains(err.Error(), "SignupOpen") {
		t.Errorf("New with SignupOpen and Issuer: %v, want a refusal that names SignupOpen", err)
	}
	listed := func(r *tokRig) bool {
		_, ok := z0.LookupSetting(r.app.Context(context.Background()), "identity.signup.open")
		return ok
	}
	if provider := newCfgRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil); listed(provider) {
		t.Error("identity.signup.open is a setting of an app with the provider")
	}
	if plain := newTokRig(t); !listed(plain) {
		t.Error("identity.signup.open is no setting of an app without the provider")
	}
}

// modePassword is the password the sign-ups of these tests choose.
const modePassword = "correct horse battery"

// The mail of an invitation goes out only when its client, the one given to MailText, admits whoever accepts: a client that is not there or is closed is an
// error, which is tried again, and once the client is repaired the link is of the issuer.
func TestAnInvitationIsMailedOnlyThroughAClientThatAdmits(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	for _, mode := range []string{"closed", "invitation_only", "open", ""} {
		addModeClient(t, r.pool, "m-mail-"+mode, mode)
	}
	msg := mail.Message{Purpose: identity.PurposeInvite, Code: "token", ExpiresIn: time.Hour}
	for client, admits := range map[string]bool{"m-mail-closed": false, "m-mail-": false, "nobody": false, "m-mail-invitation_only": true, "m-mail-open": true} {
		got, err := r.m.MailText(client)(t.Context(), msg)
		if admits != (err == nil) || admits && !strings.Contains(got.Body, "http://localhost/invitation?client_id="+client+"&token=token\n") {
			t.Errorf("%s: %v, %+v", client, err, got)
		}
		if err != nil && (errors.Is(err, mail.ErrPermanent) || !strings.Contains(err.Error(), client)) {
			t.Errorf("%s: the error %v is for good, or does not name the client", client, err)
		}
	}
	if c, ans := r.patchClient(t, "m-mail-closed", `{"signup_mode":"open"}`); c != 200 {
		t.Fatalf("the repair of the client: %d %v", c, ans)
	}
	if _, err := r.m.MailText("m-mail-closed")(t.Context(), msg); err != nil {
		t.Errorf("after the repair: %v", err)
	}
}

// While nobody can join, whoever invites is told so and nothing is made: no invitation and no mail. The link of before says that it is not used up, on the page and
// after its form, and works again once people may join; one that is over says so, whatever the mode is.
func TestNobodyIsInvitedWhileNobodyCanJoin(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	setTable(t, r.srv.URL, "oauth_client", rowsTable("", allowAllRow, visitorRow))
	r.m.MailText("web") // as the program of an application gives it to mail.SMTP
	id, token := r.invite(t, "ann@example.com")
	revoked, dead := r.invite(t, "cy@example.com")
	if c := r.act(t, revoked, "revoke"); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	b := p.tab()
	link := func(token string) string { return "/invitation?client_id=web&token=" + url.QueryEscape(token) }
	b.open(t, link(token)) // the cookie of the form
	form := url.Values{"token": {token}, "client_id": {"web"}, "password": {"a password of my own"}}
	eveID, eve := r.user(t, "eve@example.com") // who may not invite
	setTable(t, r.srv.URL, "invitation", rowsTable("", inviteFlowRows, inviteAdminRow, `{"key":"not-eve","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$actor.id","eq":"`+eveID+`"}]},"then":{"effect":"deny"}}`))
	refused := func() string {
		t.Helper()
		c, out, _ := r.do(t, "POST", "/invitations", s(eve, "access_token"), `{"email":"bob@example.com"}`)
		if c != 403 || s(out, "row") != "not-eve" {
			t.Errorf("an invitation by somebody who may not: %d %v", c, out)
		}
		delete(out, "instance")
		return fmt.Sprint(out)
	}
	open := refused()
	for _, mode := range []string{`"closed"`, `null`} {
		if c, ans := r.patchClient(t, "web", `{"signup_mode":`+mode+`}`); c != 200 {
			t.Fatalf("the mode %s: %d %v", mode, c, ans)
		}
		c, out, _ := r.do(t, "POST", "/invitations", r.admin, `{"email":"bob@example.com"}`)
		if says := fmt.Sprint(out); c != 422 || s(out, "code") != "hook_refused" || !strings.Contains(fmt.Sprint(out["errors"]), "nobody_may_join") || !strings.Contains(says, "“Who may join” is closed") {
			t.Errorf("an invitation while the mode is %s: %d %v", mode, c, out)
		}
		if got := refused(); got != open {
			t.Errorf("who may not invite learns the mode %s: %s, and %s when people may join", mode, got, open)
		}
		for what, a := range map[string]answer{"the link": b.open(t, link(token)), "its form": b.form(t, "/invitation", form)} {
			if a.code != 403 || !strings.Contains(a.body, "It is not used up") || strings.Contains(a.body, "has been used") {
				t.Errorf("%s while the mode is %s: %d %s", what, mode, a.code, a.body)
			}
		}
		if a := b.open(t, link(dead)); a.code != 401 || !strings.Contains(a.body, "has been used, or it has ended") {
			t.Errorf("a link that is over, while the mode is %s: %d %s", mode, a.code, a.body)
		}
	}
	// (a mail is a row before it goes out, so nothing waits for one that does not come; the inbox may still get the code of eve's sign-up)
	if n, m := r.count(t, `SELECT count(*) FROM invitations WHERE email = 'bob@example.com'`), r.count(t, `SELECT count(*) FROM mails WHERE "to" = 'bob@example.com'`); n != 0 || m != 0 {
		t.Errorf("%d invitations and %d mails of a refused one", n, m)
	}
	if st, _ := r.state(t, id); st != "pending" {
		t.Errorf("the invitation of before is %s", st)
	}
	if c, ans := r.patchClient(t, "web", `{"signup_mode":"invitation_only"}`); c != 200 {
		t.Fatalf("the mode: %d %v", c, ans)
	}
	r.invite(t, "bob@example.com")
	if a := b.open(t, link(token)); a.code != 200 {
		t.Errorf("the link once people may join: %d %s", a.code, a.body)
	}
	if a := b.form(t, "/invitation", form); a.code != 303 {
		t.Errorf("its form: %d %s", a.code, a.body)
	}
}

// The seed of a first install invites also while nobody can join, for a refusal there would stop the start. Another handler, of the application, is refused.
func TestTheSeedInvitesWhateverTheModeIs(t *testing.T) {
	t.Parallel()
	id, err := identity.New(t.Context(), nil, identity.Config{Prefix: "/auth", Resource: resource, Issuer: resource})
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, id.Close)
	id.MailText(webClientID)
	inviter, invites := z0.WithPlugin(z0.Plugin{Name: "inviter"})
	pool := identity.NewDB(t, nil, notesDDL)
	_, mailPlugin := mail.New(make(inbox, 5).send)
	seed := "[" + strings.Replace(webClient, `"open"`, `"closed"`, 1) + `,{"name":"the-deploy-invites","resource":"invitation","extend":true,"table":{"rows":[{"key":"the-deploy-invites","then":{"effect":"allow"},"when":{"all":[
		{"field":"$request.handler","in":["identity","inviter"]},{"field":"$request.action","eq":"create"}]}}]}},{"name":"invite-bob","resource":"invitation","record":{"email":"bob@example.com"}}]`
	app, err := identity.NewApp([]z0.Interface{Note{}}, id.Plugin(), mailPlugin, invites, z0.WithAuth(resource, withOwner(id.Verify), id.Issuer()), z0.WithSeed([]byte(seed)), z0.WithPool(pool))
	if err != nil {
		t.Fatalf("the first start: %v", err)
	}
	identity.AtEnd(t, app.Close)
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM invitations WHERE email = 'bob@example.com'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d invitations of the seed, %v", n, err)
	}
	err = z0.Do(app.Context(t.Context()), z0.AsHandler(inviter), func(tx z0.Tx) error {
		_, err := tx.Create("invitation", map[string]any{"email": "cy@example.com"})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "Nobody can join at the moment") {
		t.Errorf("an invitation by a handler of the application: %v", err)
	}
}
