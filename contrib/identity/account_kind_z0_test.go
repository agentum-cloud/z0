// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// The Go list of z0-laws Accounts.lean, sections Kind and Reset: a user's kind (users.person) is a fact set at its create, no path
// issues a person's login to a user who is no person (identity.can_login), a machine client acts only as one, and the last live owner is never
// disabled or deleted. Each test is named after its item.

// G-K1 (Accounts.kind_is_fact, writable_kind_breaks): the kind is Immutable. Under rows that allow every write of a user, a person's PATCH of
// it, an app Hook that sets it on another write and a flow step's z0.Do that patches it are each refused, and the user stays a person.
func TestGK1TheKindIsWrittenOnceByEveryRoute(t *testing.T) {
	t.Parallel()
	r := newRig(t, User{}, `ALTER TABLE users ADD COLUMN display_name text`)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	ann, err := r.m.CreateUser(r.app.Context(context.Background()), "ann@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	tok := "p-" + ann.ID
	etag := func() string { _, _, h := r.do(t, "GET", "/users/"+ann.ID, tok, ""); return h.Get("ETag") }
	for name, body := range map[string]string{"a PATCH of the kind": `{"person":false}`, "a Hook that sets it": `{"display_name":"make me a machine"}`} {
		if code, out, _ := r.do(t, "PATCH", "/users/"+ann.ID, tok, body, "If-Match", etag()); code != 400 || !strings.Contains(out, `"immutable"`) {
			t.Errorf("%s: %d %s, want 400 immutable", name, code, out)
		}
	}
	step := z0.Principal{Actor: "00000000-0000-4000-8000-0000000000f1", Via: ann.ID, Kind: z0.KindService, Claims: map[string]any{"token_kind": "run", "run_id": "r1"}}
	if err := z0.Do(r.app.Context(context.Background()), z0.As(step), func(tx z0.Tx) error {
		_, e := tx.Patch("user", ann.ID, map[string]any{"person": false})
		return e
	}); err == nil {
		t.Error("a flow step's write of the kind passed")
	}
	if n := r.countWhere(t, `SELECT count(*) FROM users WHERE person`); n != 1 {
		t.Errorf("%d persons, want ann", n)
	}
}

// noMachines is a row that refuses the create of a user who is no person.
const noMachines = `{"key":"no-machines","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"person","eq":false}]},"then":{"effect":"deny"}}`

// G-K2: the create of a user who is no person is judged by the table of user with the kind in the record: a row refuses it (ErrForbidden, the
// 403) and, without the row, it is made; CreateUser and a sign-up make persons.
func TestGK2ANonPersonCreateIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := r.app.Context(context.Background())
	shipped := []string{moduleWritesUser, moduleReadsUsers, ownUserRow, moduleEndsOthers}
	setTable(t, r.srv.URL, "user", rowsTable("", append([]string{noMachines}, shipped...)...))
	if _, err := r.m.CreateNonPerson(ctx, "bot@example.com"); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a non-person under a row that refuses it: %v, want ErrForbidden", err)
	}
	if a, err := r.m.CreateUser(ctx, "eve@example.com", true); err != nil || !a.Person {
		t.Errorf("a person under the same row: %+v %v", a, err)
	}
	setTable(t, r.srv.URL, "user", rowsTable("", shipped...))
	bot, err := r.m.CreateNonPerson(ctx, "bot@example.com")
	if err != nil || bot.Person {
		t.Fatalf("a non-person under rows that admit it: %+v %v", bot, err)
	}
	ann, _ := r.user(t, "ann@example.com")
	if n := r.count(t, `SELECT count(*) FROM users WHERE person = (id::text <> '`+bot.ID+`') AND id::text IN ('`+bot.ID+`', '`+ann+`')`); n != 2 {
		t.Errorf("the kinds stored: %d of bot and ann right, want 2", n)
	}
}

// G-K3 (Accounts.login_subject_person, creds_all_persons, ungated_path_breaks): from a store where a user who is no person holds a password, a
// login family, a consent, an open code of an application, an open reset challenge, a link and the nonce of another (the kind was a person's
// when they were made), every path that issues or extends a person's login refuses it, no login row is written for it, and the person's
// tokens it held no longer authenticate (identity.session_live).
func TestGK3EveryPersonPathRefusesANonPerson(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	ctx := context.Background()
	c, login := o.r.login(t, "ann@example.com", annPassword)
	if c != 200 {
		t.Fatalf("ann's login: %d %v", c, login)
	}
	_, consentAccess, consentRefresh := o.grant(t, o.ann)
	code := o.openCode(t)
	c, out, _ := o.r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": "ann@example.com", "purpose": "reset"}))
	if c != 202 {
		t.Fatalf("the reset before: %d %v", c, out)
	}
	resetCh, resetCode := s(out, "challenge"), o.mailed(t, "reset").Code
	d, lv := linkWorld(o.r)
	o.r.linked(t, d, o.ann, o.annTok, "ann-at-idp")
	proof := d.token(idpIssuer, "ann-elsewhere", o.r.startLink(t, o.ann, o.annTok))
	for name, tok := range map[string]string{"the login's": s(login, "access_token"), "the consent's": consentAccess} {
		if !o.works(t, tok) {
			t.Fatalf("the control, %s access token before the kind", name)
		}
	}
	o.r.sql(t, `UPDATE users SET person = false WHERE id = $1`, o.ann) // the store where the non-person holds them all
	flipped, codes := o.r.count(t, `SELECT count(*) FROM token`), o.r.count(t, `SELECT count(*) FROM otp`)

	if c, out := o.r.login(t, "ann@example.com", annPassword); c == http.StatusOK {
		t.Errorf("/auth/login: %d %v", c, out)
	}
	if c, out := o.r.refresh(t, s(login, "refresh_token")); c == http.StatusOK {
		t.Errorf("the refresh of a login: %d %v", c, out)
	}
	if c, out := o.refresh(t, consentRefresh); c == http.StatusOK {
		t.Errorf("the refresh of a consent: %d %v", c, out)
	}
	if c, out := o.redeem(t, code); c == http.StatusOK {
		t.Errorf("the exchange of a code: %d %v", c, out)
	}
	if c, out := o.r.prove(t, resetCh, "ann@example.com", "reset", resetCode, "a brand new password 1"); c != http.StatusUnauthorized {
		t.Errorf("the right reset code: %d %v, want 401", c, out)
	}
	for action, body := range map[string]string{"change_password": `{"new":"a brand new password"}`, "request_email_change": `{"email":"new@example.com"}`,
		"enrol_authenticator": `{}`, "confirm_authenticator": `{"code":"123456"}`, "regenerate_recovery_codes": `{}`, "begin_passkey": `{}`, "begin_link": `{}`,
		"link": `{"proof":"` + proof + `"}`} {
		if c, out, _ := o.r.do(t, "POST", "/users/"+o.ann+"/"+action, o.annTok, body); c < 400 {
			t.Errorf("%s with the login it held: %d %v", action, c, out)
		}
	}
	for name, tok := range map[string]string{"the login's": o.annTok, "the new login's": s(login, "access_token"), "the consent's": consentAccess} {
		if o.works(t, tok) {
			t.Errorf("%s access token still authenticates", name)
		}
	}
	if n := o.r.liveLinks(t, o.ann); n != 1 {
		t.Errorf("%d live links, want the one of before", n)
	}
	if actsAs(t, lv, d.token(idpIssuer, "ann-at-idp", ""), o.ann) {
		t.Error("the sign-in through the link acts as the non-person")
	}
	if _, _, err := o.r.m.BrowserFor(o.r.app.Context(ctx), o.ann); err == nil {
		t.Error("a browser session was issued")
	}
	if err := identity.SetPassword(ctx, o.r.pool, o.ann); err == nil {
		t.Error("a password was set")
	}
	if n := o.r.count(t, `SELECT count(*) FROM token`); n > flipped {
		t.Errorf("%d token rows written after the kind, was %d", n, flipped)
	}
	if n := o.r.count(t, `SELECT count(*) FROM otp`); n > codes {
		t.Errorf("%d code rows written after the kind, was %d", n, codes)
	}
}

// G-K3, the second steps and the passkeys: from a store where users who are no person hold a pending second step, a confirmed factor and its
// recovery codes, an enrolment's challenge and its secret, a passkey and an open registration (each made while they were persons), the second
// step, the enrolment and its confirm, the passkey sign-in, begin_passkey and add_passkey, confirm_authenticator and regenerate_recovery_codes are refused,
// and no login row, factor or passkey is written.
func TestGK3TheSecondStepsAndAPasskeyRefuseANonPerson(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	pending := r.password(t)
	_, _, a, _ := passkeyUser(t, r.tokRig, "bob@example.com")
	carol, tk := r.user(t, "carol@example.com") // no factor: her registration needs no second step
	carolTok := s(tk, "access_token")
	c, opts := r.beginPasskey(t, carol, carolTok)
	if c != 200 {
		t.Fatalf("begin_passkey before: %d %v", c, opts)
	}
	f := forcedRig(t)
	enrol := f.forced(t, f.pw)
	secret := f.secretOf(t, enrol)
	r.sql(t, `UPDATE users SET person = false`) // ann, bob and carol
	f.sql(t, `UPDATE users SET person = false WHERE id = $1`, f.id)
	pairs, passkeys, ffPairs := r.pairs(t), r.count(t, `SELECT count(*) FROM passkeys`), f.count(t, issuedSQL)

	if c, out, _ := r.do(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+pending+`","code":"`+r.code(t, r.secret, 0)+`"}`); c == 200 || s(out, "access_token") != "" {
		t.Errorf("the second step: %d %v", c, out)
	}
	if c, out := r.passkeyLogin(t, a, ""); c == 200 || s(out, "access_token") != "" {
		t.Errorf("the passkey sign-in: %d %v", c, out)
	}
	if c, out := r.finishPasskey(t, carol, carolTok, s(opts, "challenge"), webauthntest.New(webauthntest.ES256, handleOf(t, carol))); c < 400 {
		t.Errorf("add_passkey of the open registration: %d %v", c, out)
	}
	if c, out := r.beginPasskey(t, carol, carolTok); c < 400 {
		t.Errorf("begin_passkey: %d %v", c, out)
	}
	for action, body := range map[string]string{"confirm_authenticator": `{"code":"` + r.code(t, r.secret, 0) + `"}`, "regenerate_recovery_codes": `{}`} {
		if c, out, _ := r.do(t, "POST", "/users/"+r.id+"/"+action, r.login, body); c < 400 {
			t.Errorf("%s with the login it held: %d %v", action, c, out)
		}
	}
	if c, out, _ := f.do(t, "POST", "/auth/login/mfa/enrol/confirm", "", `{"challenge":"`+enrol+`","code":"`+f.code(t, secret, 0)+`"}`); c == 200 || s(out, "access_token") != "" {
		t.Errorf("the enrolment's confirm: %d %v", c, out)
	}
	if c, out, _ := f.do(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+enrol+`"}`); c < 400 {
		t.Errorf("the enrolment: %d %v", c, out)
	}
	if n := r.pairs(t); n != pairs {
		t.Errorf("%d login rows, were %d", n, pairs)
	}
	if n := r.count(t, `SELECT count(*) FROM passkeys`); n != passkeys {
		t.Errorf("%d passkeys, were %d", n, passkeys)
	}
	if n := f.count(t, issuedSQL); n != ffPairs {
		t.Errorf("%d login rows of the enrolment, were %d", n, ffPairs)
	}
	if n := f.count(t, `SELECT count(*) FROM mfa WHERE confirmed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d factors confirmed by the enrolment", n)
	}
}

// G-K3, the invitation's accept: an invitation to the address of a user who is no person is refused, and issues nothing.
func TestGK3AnInvitationToANonPersonIsRefused(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	bot, err := identity.AddNonPerson(context.Background(), r.pool, "bot@example.com")
	if err != nil {
		t.Fatal(err)
	}
	_, tok := r.invite(t, "bot@example.com")
	if c, out, _ := r.accept(tok); c < 400 || s(out, "access_token") != "" {
		t.Errorf("the accept: %d %v, want a refusal", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE actor_id = '`+bot+`'`); n != 0 {
		t.Errorf("%d tokens issued to the non-person", n)
	}
}

// G-K4 (Accounts.machine_answers_as_unknown): a reset to the address of a user who is no person answers as one to an address no account has:
// the same status and body, a challenge bound to no user, no mail; a guess of its code gets the same answer.
func TestGK4AResetToANonPersonIsTheUnknownAddressPath(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	if _, err := identity.AddNonPerson(context.Background(), r.pool, "bot@example.com"); err != nil {
		t.Fatal(err)
	}
	answer := func(email string) (int, string, string) {
		c, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": "reset"}))
		ch := s(out, "challenge")
		delete(out, "challenge")
		b, _ := json.Marshal(out)
		return c, string(b), ch
	}
	bc, bbody, bch := answer("bot@example.com")
	nc, nbody, nch := answer("nobody@example.com")
	if bc != 202 || bc != nc || bbody != nbody || len(bch) != len(nch) {
		t.Errorf("the answers differ: %d %s and %d %s", bc, bbody, nc, nbody)
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE email IN ('bot@example.com', 'nobody@example.com') AND purpose = 'reset' AND user_id IS NULL`); n != 2 {
		t.Errorf("%d challenges bound to no user, want 2", n)
	}
	bc, bout := r.prove(t, bch, "bot@example.com", "reset", "000000", "a brand new password 1")
	nc, nout := r.prove(t, nch, "nobody@example.com", "reset", "000000", "a brand new password 1")
	if bc != nc || s(bout, "code") != s(nout, "code") {
		t.Errorf("a guess: %d %v for the non-person, %d %v for nobody", bc, bout, nc, nout)
	}
	mails.none(t, "a reset of a non-person and of an unknown address")
}

// G-K5 (Accounts.ungated_client_breaks): a machine client's actor is read in the transaction of the client's create: a person is refused, a
// user who is no person is admitted.
func TestGK5AMachineClientActsOnlyAsANonPerson(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	ctx := context.Background()
	bot, err := identity.AddNonPerson(ctx, l.r.pool, "bot@example.com")
	if err != nil {
		t.Fatal(err)
	}
	spec := func(actor string) identity.ClientSpec {
		return identity.ClientSpec{Name: "Robot", Method: "client_secret_post", Scopes: []string{"notes:read"}, Actor: actor}
	}
	if _, _, err := identity.AddClient(ctx, l.r.pool, spec(l.ann)); err == nil || !strings.Contains(err.Error(), "no person") {
		t.Errorf("a machine client of a person: %v, want refused", err)
	}
	if _, _, err := identity.AddClient(ctx, l.r.pool, spec(bot)); err != nil {
		t.Errorf("a machine client of a non-person: %v", err)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_clients WHERE actor_id::text = '`+l.ann+`'`); n != 0 {
		t.Errorf("%d clients act as a person", n)
	}
}

// G-K6 (Accounts.one_user_never_both): a machine client's create and a password set for one user, at once, in both orders: never both. A
// person gets the password and no client; a non-person the client and no password.
func TestGK6AClientAndAPasswordOfOneUserNeverBoth(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	ctx := context.Background()
	for round := range 4 {
		person := round%2 == 0
		email := "u" + string(rune('a'+round)) + "@example.com"
		var id string
		if person {
			a, err := identity.AddUser(ctx, l.r.pool, email, "the user's password 1")
			if err != nil {
				t.Fatal(err)
			}
			id = a.ID
		} else {
			var err error
			if id, err = identity.AddNonPerson(ctx, l.r.pool, email); err != nil {
				t.Fatal(err)
			}
		}
		var cErr, pErr error
		client := func() {
			_, _, cErr = identity.AddClient(ctx, l.r.pool, identity.ClientSpec{Name: "Robot", Method: "client_secret_post", Scopes: []string{"notes:read"}, Actor: id})
		}
		password := func() { pErr = identity.SetPassword(ctx, l.r.pool, id) }
		first, second := client, password
		if round >= 2 {
			first, second = password, client
		}
		var wg sync.WaitGroup
		wg.Go(first)
		wg.Go(second)
		wg.Wait()
		if cErr == nil && pErr == nil {
			t.Errorf("round %d: a client and a password for one user", round)
		}
		if person && pErr != nil || !person && cErr != nil {
			t.Errorf("round %d (person %v): the client %v, the password %v", round, person, cErr, pErr)
		}
	}
}

// personsManageUsers lets any person read, disable, enable and delete any user: the rows allow every write the last-owner check refuses.
const personsManageUsers = `{"key":"persons-manage-users","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["get","disable","enable","delete"]}]},"then":{"effect":"allow"}}`

// keptKey is an owner key that names no user (an actor of another verifier): kept as given, it never counts as a live owner.
const keptKey = "00000000-0000-4000-8000-00000000beef"

// ownersWorld is a deploy of the owner set owners, ann (an owner) verified and the rig's table of user with personsManageUsers put in force by
// her, and carol, a person who is no owner, signed up: her token.
func ownersWorld(t *testing.T, owners string) (d *deployRig, carolTok string) {
	t.Helper()
	d = newDeploy(t, owners)
	annTok := d.codeLogin(t, d.tokRig, annMail)
	if c, _ := manage(t, d.tokRig, annTok, "user", identity.RigTable("user", identity.After(personsManageUsers))); c != 200 {
		t.Fatalf("the table of user: %d", c)
	}
	return d, verifiedLogin(t, d, d.tokRig, "carol@example.com")
}

// verifiedLogin signs email up on r and proves it: the access token.
func verifiedLogin(t *testing.T, d *deployRig, r *tokRig, email string) string {
	t.Helper()
	ch, code := r.signup(t, d.mails, email, "a password of "+email)
	c, out := r.prove(t, ch, email, "verify", code, "")
	if c != 200 {
		t.Fatalf("the proof of %s: %d %v", email, c, out)
	}
	return s(out, "access_token")
}

// userAct is the action (disable, enable) or the delete of the user id on r as token, with the ETag read first.
func userAct(t *testing.T, r *tokRig, token, id, action string) (int, map[string]any) {
	t.Helper()
	_, _, h := r.do(t, "GET", "/users/"+id, token, "")
	if action == "delete" {
		c, out, _ := r.do(t, "DELETE", "/users/"+id, token, "", "If-Match", h.Get("ETag"))
		return c, out
	}
	c, out, _ := r.do(t, "POST", "/users/"+id+"/"+action, token, `{}`, "If-Match", h.Get("ETag"))
	return c, out
}

// lastOwnerAnswer says the answer is 409 last_owner.
func lastOwnerAnswer(c int, out map[string]any) bool {
	return c == http.StatusConflict && s(out, "code") == "last_owner"
}

// G-O1 (Accounts.by_address_strands): the set is the ids the declaration resolved. Ann changes her address and a newcomer takes the old one:
// ann's disable is still refused as the last owner's, and the newcomer's is not.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestGO1TheOwnerSetIsReadByIDNeverByAddress(t *testing.T) {
	d, carolTok := ownersWorld(t, annMail)
	ann := liveID(t, d.pool, annMail)
	if got := ownerText(t, d.pool, `SELECT ids FROM z0_owner`); got != `["`+ann+`"]` {
		t.Errorf("the ids of the set: %s, want ann's", got)
	}
	d.sql(t, `UPDATE users SET email = 'ann.new@example.com' WHERE id = $1`, ann)
	verifiedLogin(t, d, d.tokRig, annMail)
	newcomer := liveID(t, d.pool, annMail)
	if c, out := userAct(t, d.tokRig, carolTok, ann, "disable"); !lastOwnerAnswer(c, out) {
		t.Errorf("ann's disable after her change of address: %d %v, want 409 last_owner", c, out)
	}
	if c, out := userAct(t, d.tokRig, carolTok, newcomer, "disable"); c != 200 {
		t.Errorf("the newcomer's disable: %d %v", c, out)
	}
}

// G-O2 (Accounts.last_owner_refused, kept_owner_never_counts): under rows that allow them, the only owner's disable and delete are 409
// last_owner and change nothing; with two owners, one disabled, the other's disable is refused, and an enable never is; a kept key beside ann
// does not count.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestGO2TheLastLiveOwnerIsNeverDisabledOrDeleted(t *testing.T) {
	d, carolTok := ownersWorld(t, annMail)
	ann := liveID(t, d.pool, annMail)
	for _, action := range []string{"disable", "delete"} {
		if c, out := userAct(t, d.tokRig, carolTok, ann, action); !lastOwnerAnswer(c, out) {
			t.Errorf("the only owner's %s: %d %v, want 409 last_owner", action, c, out)
		}
	}
	if n := d.count(t, `SELECT count(*) FROM users WHERE id = '`+ann+`' AND disabled_at IS NULL AND deleted_at IS NULL`); n != 1 {
		t.Error("a refused write changed ann")
	}
	b := d.restart(t, annMail+","+bobMail)
	bob := liveID(t, d.pool, bobMail)
	if c, out := userAct(t, b, carolTok, bob, "disable"); c != 200 {
		t.Fatalf("bob's disable, ann live: %d %v", c, out)
	}
	if c, out := userAct(t, b, carolTok, ann, "disable"); !lastOwnerAnswer(c, out) {
		t.Errorf("ann's disable, bob disabled: %d %v, want 409 last_owner", c, out)
	}
	if c, out := userAct(t, b, carolTok, bob, "enable"); c != 200 {
		t.Errorf("bob's enable: %d %v", c, out)
	}
	k := d.restart(t, annMail+","+keptKey)
	if c, out := userAct(t, k, carolTok, ann, "disable"); !lastOwnerAnswer(c, out) {
		t.Errorf("ann's disable beside a kept key: %d %v, want 409 last_owner", c, out)
	}
}

// G-O2, the application's own User, whose Hook does not call identity.User{}.Hook(), under rows that
// allow every write of a user. The last owner's delete through REST and in a z0.Do is refused (409 last_owner, z0.ErrLastOwner), and her
// disable leaves her enabled; nothing changes: the rule is the database's. Another user's delete is not refused.
func TestGO2AnAppHookThatSkipsTheModulesKeepsTheLastOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t, User{}, `ALTER TABLE users ADD COLUMN display_name text`)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	ctx := r.app.Context(context.Background())
	ann, err := r.m.CreateUser(ctx, "ann@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := r.m.CreateUser(ctx, "bob@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := platformtest.FixtureDB(t, r.pool).Exec(ctx, `INSERT INTO z0_owner (id, owners, owners_key, at, ids) VALUES (gen_random_uuid(), 'ann', 'go2-app-hook', clock_timestamp(), $1)`, `["`+ann.ID+`"]`); err != nil {
		t.Fatal(err) // the set in force is ann
	}
	tok := "p-" + bob.ID
	etag := func(id string) string { _, _, h := r.do(t, "GET", "/users/"+id, tok, ""); return h.Get("ETag") }
	if code, out, _ := r.do(t, "POST", "/users/"+ann.ID+"/disable", tok, `{}`, "If-Match", etag(ann.ID)); code != 409 || !strings.Contains(out, `"last_owner"`) {
		t.Errorf("the last owner's disable: %d %s, want 409 last_owner", code, out)
	}
	if code, out, _ := r.do(t, "DELETE", "/users/"+ann.ID, tok, "", "If-Match", etag(ann.ID)); code != 409 || !strings.Contains(out, `"last_owner"`) {
		t.Errorf("the last owner's delete: %d %s, want 409 last_owner", code, out)
	}
	if err := z0.Do(ctx, z0.As(z0.Principal{Actor: bob.ID, Kind: z0.KindPerson}), func(tx z0.Tx) error { _, e := tx.Delete("user", ann.ID); return e }); !errors.Is(err, z0.ErrLastOwner) {
		t.Errorf("the last owner's delete in a z0.Do: %v, want ErrLastOwner", err)
	}
	if n := r.countWhere(t, `SELECT count(*) FROM users WHERE id = '`+ann.ID+`' AND disabled_at IS NULL AND deleted_at IS NULL`); n != 1 {
		t.Error("a refused write changed ann")
	}
	if code, out, _ := r.do(t, "DELETE", "/users/"+bob.ID, tok, "", "If-Match", etag(bob.ID)); code != 204 {
		t.Errorf("the control, the delete of a user who is no owner: %d %s", code, out)
	}
}

// The trigger users_last_owner also watches the kind. A raw UPDATE of users.person from true to false (no Hook, no engine: the database's
// rule alone) is refused for the last live owner (Z0O01) and changes nothing, while the same update of a user who is no owner passes.
func TestD2TheLastOwnerIsNeverMadeANonPerson(t *testing.T) {
	t.Parallel()
	r := newRig(t, User{}, `ALTER TABLE users ADD COLUMN display_name text`)
	ctx := r.app.Context(context.Background())
	ann, err := r.m.CreateUser(ctx, "ann@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := r.m.CreateUser(ctx, "bob@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := platformtest.FixtureDB(t, r.pool).Exec(ctx, `INSERT INTO z0_owner (id, owners, owners_key, at, ids) VALUES (gen_random_uuid(), 'ann', 'd2-kind', clock_timestamp(), $1)`, `["`+ann.ID+`"]`); err != nil {
		t.Fatal(err)
	}
	_, err = r.pool.Exec(ctx, `UPDATE users SET person = false WHERE id = $1`, ann.ID)
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "Z0O01" {
		t.Errorf("the last owner made a non-person: %v, want SQLSTATE Z0O01", err)
	}
	if n := r.countWhere(t, `SELECT count(*) FROM users WHERE id = '`+ann.ID+`' AND person`); n != 1 {
		t.Error("the refused update changed ann")
	}
	if _, err := r.pool.Exec(ctx, `UPDATE users SET person = false WHERE id = $1`, bob.ID); err != nil {
		t.Errorf("the control, the change of kind of a user who is no owner: %v", err)
	}
}

// G-O3 (Accounts.snapshot_disables_strand, handover_disable_race): the reads of the rule (the trigger users_last_owner) are in the write's
// SERIALIZABLE transaction. Two disables of the two owners at once are a write skew (each reads the other live, each writes its own row):
// exactly one commits. A declaration of an heir racing the heir's disable, overlapped on every round: the declaration is held inside its
// transaction (its insert of the new set waits for a lock on z0_owner the test holds, after its first read took its snapshot) while the
// disable runs and commits whole. The anomaly SERIALIZABLE breaks is a phantom: the declaration's z0_owner row is not there for the disable's
// read of the set (no row lock sees a row not yet written), and the declaration's resolve reads the heir's row as it was before the disable
// wrote it; at any lower level both commit and the heir, disabled, is the only owner. Exactly one commits: the disable, then the declaration
// fails (40001, and its next try finds the heir disabled).
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestGO3RacesOfTheLastOwnersCommitOne(t *testing.T) {
	ctx := context.Background()
	d, carolTok := ownersWorld(t, annMail+","+bobMail)
	ann, bob := liveID(t, d.pool, annMail), liveID(t, d.pool, bobMail)
	for round := range 3 {
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i, id := range []string{ann, bob} {
			wg.Go(func() { codes[i], _ = userAct(t, d.tokRig, carolTok, id, "disable") })
		}
		wg.Wait()
		if codes[0]+codes[1] != 200+409 || codes[0] != 200 && codes[1] != 200 {
			t.Fatalf("round %d: the two disables answered %v, want one 200 and one 409", round, codes)
		}
		d.sql(t, `UPDATE users SET disabled_at = NULL WHERE id IN ($1::uuid, $2::uuid)`, ann, bob)
	}
	for round := range 3 {
		email := "heir" + string(rune('a'+round)) + "@example.com"
		verifiedLogin(t, d, d.tokRig, email)
		heir := liveID(t, d.pool, email)
		t.Setenv("Z0_OWNER", email) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
		monitor := platformtest.FixtureDB(t, d.pool)
		hold, err := monitor.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = hold.Rollback(ctx) })
		if _, err := hold.Exec(ctx, `LOCK TABLE z0_owner IN EXCLUSIVE MODE`); err != nil { // a read passes, an insert waits
			t.Fatal(err)
		}
		var started error
		var wg sync.WaitGroup
		wg.Go(func() { _, started = d.launch(t) })
		identity.WaitForLocks(t, monitor, 1) // the declaration waits inside its transaction
		if d.control != nil {
			// The protected start has already locked this person. The disable must wait for it.
			var status int
			wg.Go(func() { status, _ = userAct(t, d.tokRig, carolTok, heir, "disable") })
			identity.WaitForLocks(t, monitor, 2)
			_ = hold.Rollback(ctx)
			wg.Wait()
			if started != nil || status != 409 {
				t.Fatalf("declaration %v, disable %d", started, status)
			}
			continue
		}
		disabled, out := userAct(t, d.tokRig, carolTok, heir, "disable")
		identity.WaitForLocks(t, monitor, 1) // the clash: the disable committed while the declaration's transaction was open
		_ = hold.Rollback(ctx)
		wg.Wait()
		if disabled != 200 || started == nil {
			t.Fatalf("round %d: the disable %d %v and the declaration %v: want the disable alone", round, disabled, out, started)
		}
		if n := d.count(t, `SELECT count(*) FROM z0_owner WHERE ids LIKE '%`+heir+`%'`); n != 0 {
			t.Fatalf("round %d: a set names the disabled heir", round)
		}
	}
}

// G-O4 (Accounts.handover_works): after a new set is declared, the old owner may be disabled and deleted.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestGO4AHandOverLetsTheOldOwnerGo(t *testing.T) {
	d, carolTok := ownersWorld(t, annMail)
	ann := liveID(t, d.pool, annMail)
	b := d.restart(t, bobMail)
	if c, out := userAct(t, b, carolTok, ann, "disable"); c != 200 {
		t.Errorf("the old owner's disable: %d %v", c, out)
	}
	if c, out := userAct(t, b, carolTok, ann, "delete"); c != http.StatusNoContent {
		t.Errorf("the old owner's delete: %d %v", c, out)
	}
}

// G-O5 (Accounts.nonperson_owner_strands): Z0_OWNER naming a user who is no person, alone or with a person, is refused at the start, and no
// z0_owner row (nor anything else) is written.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestGO5ANonPersonOwnerRefusesTheStart(t *testing.T) {
	d := newDeploy(t, "")
	if _, err := identity.AddNonPerson(context.Background(), d.pool, "bot@example.com"); err != nil {
		t.Fatal(err)
	}
	before := written(t, d.pool)
	for _, owners := range []string{"bot@example.com", annMail + ",bot@example.com"} {
		if _, err := d.start(t, owners); err == nil || !strings.Contains(err.Error(), "not a person") {
			t.Errorf("the start with %s: %v, want the non-person refused", owners, err)
		}
		if now := written(t, d.pool); now != before {
			t.Errorf("a refused start wrote: %s, was %s", now, before)
		}
	}
}

// E2 (Accounts.kept_only_owners): a declaration that leaves no live person owner (its keys all kept as given) starts, with a warning; one that
// names a person warns of nothing.
//
//testhygiene:serial t.Setenv of Z0_OWNER and slog.Default: the process's
func TestAnOwnerSetWithNoLivePersonWarns(t *testing.T) {
	var mu sync.Mutex
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }), nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	logged := func() string { mu.Lock(); defer mu.Unlock(); return buf.String() }
	const warning = "name no live person"
	d := newDeploy(t, annMail)
	if strings.Contains(logged(), warning) {
		t.Errorf("a set with a person warned: %s", logged())
	}
	d.restart(t, keptKey)
	if !strings.Contains(logged(), warning) {
		t.Errorf("a set of kept keys did not warn: %s", logged())
	}
}

// Every start says that an owner of the set in force has not proved their address, and the way in, until the code of a mail proves it; no line
// holds the address.
//
//testhygiene:serial t.Setenv of Z0_OWNER and slog.Default: the process's
func TestAnOwnerWhoHasNotProvedTheirAddressIsSaidAtEachStart(t *testing.T) {
	var mu sync.Mutex
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }), nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	said := func() string { // the lines of the warning since the last call
		mu.Lock()
		defer mu.Unlock()
		out := ""
		for l := range strings.Lines(buf.String()) {
			if strings.Contains(l, "has not proved their email address yet") {
				out += l
			}
		}
		buf.Reset()
		return out
	}
	d := newDeploy(t, annMail)
	for _, start := range []string{"the first start", "the next one"} {
		if got := said(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "level=WARN") || !strings.Contains(got, "/auth/otp") || !strings.Contains(got, "owners=1") || strings.Contains(got, annMail) {
			t.Errorf("%s: %q", start, got)
		}
		d.restart(t, annMail)
	}
	r := d.restart(t, annMail)
	d.codeLogin(t, r, annMail)
	said()
	d.restart(t, annMail)
	if got := said(); got != "" {
		t.Errorf("after ann proved her address: %s", got)
	}
	d.restart(t, keptKey)
	if got := said(); got != "" {
		t.Errorf("an owner of another verifier: %s", got)
	}
}

// writerFunc is an io.Writer of a function.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
