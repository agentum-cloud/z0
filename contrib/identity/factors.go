// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The pages with which a person looks after their passkeys and recovery codes, from the account. As those of forms.go, each does what a route of the API does,
// by the same function or the same check in the same kind of transaction, and says the answer in words: POST /users/{id}/begin_passkey, add_passkey and
// regenerate_recovery_codes, and PATCH and DELETE /passkeys/{id}. A page that is opened writes nothing and begins no ceremony, whoever's link opened it: a
// form with its CSRF token does. What the check of a credential write refuses for the login that asks (too old, ended, of one factor where one is on) leads
// through the sign-in and back to the same page, and nothing is done until the person presses again.
const (
	accountPasskey = "/account/passkey" // #nosec G101 -- a URL path, no credential
	accountOptions = accountPasskey + "/options"
	passkeyRename  = accountPasskey + "/rename"
	passkeyRemove  = accountPasskey + "/remove"
	accountCodes   = "/account/codes"
)

var (
	noSuchPasskey = &factorNo{http.StatusNotFound, "not_found", "there is no such passkey on your account, or not any more"}
	rowsRefused   = &factorNo{http.StatusForbidden, "forbidden", "the rules of this application do not let you do this"}
)

// passkeysHere says a passkey made or used at the pages of the module is taken: their origin is one of [WithPasskeys], which it is by default. An application
// that keeps its passkeys to an origin of its own offers none here.
func (m *Identity) passkeysHere() bool {
	return slices.Contains(m.opt.origins, webOrigin(m.cfg.Issuer))
}

// credentialReady says the login of bs is one that may write a credential now, as [credCheck] will ask in the transaction of the write: of the last
// reauthWindow, and with a second factor when one is on. It decides nothing: it spares the person a press that would lead to the sign-in.
func (m *Identity) credentialReady(ctx context.Context, bs bsession) (ready bool, err error) {
	err = m.pool.QueryRow(ctx, `SELECT (`+freshBrowser+`) AND ($5 OR NOT identity.factor_on($4))`,
		bs.digest, m.idle(ctx), reauthWindow.Seconds(), bs.actor, slices.Contains(bs.amr, amrMFA)).Scan(&ready) // #nosec G202 -- constants only
	return ready, err
}

// credentialPage reads who opens a page that leads to a credential write, and answers itself for a browser with no session and for a login that would be
// refused.
func (m *Identity) credentialPage(w http.ResponseWriter, r *http.Request) (bs bsession, ok bool) {
	if bs, _, ok = m.accountUser(w, r); !ok {
		return bs, false
	}
	ready, err := m.credentialReady(r.Context(), bs)
	switch {
	case err != nil:
		m.busyPage(w, err)
	case !ready:
		m.signInAgain(w, r)
	}
	return bs, err == nil && ready
}

// signInAgain leads through the login and back to the page r is for. An application with no pages of its own has no login that leads back.
func (m *Identity) signInAgain(w http.ResponseWriter, r *http.Request) {
	if !m.paged.Load() {
		m.errorPage(w, http.StatusForbidden, "this needs a sign-in of the last ten minutes, and one with your second factor if you have one: sign in again from the application, and then come back")
		return
	}
	redirectSeeOther(w, loginReturningTo(backTo(r))+"&notice=again")
}

// refusal says what the refusal s of a write of these pages means. It answers itself what is no matter of the form (a login to make again, a passkey that is
// not there), and answered is true then.
func (m *Identity) refusal(w http.ResponseWriter, r *http.Request, s *said) (fault string, answered bool) {
	switch code := s.word("code"); {
	case s.status == http.StatusUnauthorized, code == mfaLoginRequired.code:
		m.signInAgain(w, r)
		return "", true
	case s.status == http.StatusNotFound:
		m.errorPage(w, http.StatusNotFound, noSuchPasskey.detail)
		return "", true
	case s.status == http.StatusForbidden:
		return "The rules of this application do not let you do this.", false
	case code == passkeyTaken.code:
		return "This passkey is on your account already, or it was once: one that was removed is not taken again. Delete it from your device or your password manager, then make a new one.", false
	case s.status == http.StatusBadRequest:
		return "The passkey was not made. Try again.", false
	}
	return s.notNow(w), false
}

// ---- the passkeys of the account ----

// passkeyView is one passkey of a person, as the account lists it.
type passkeyView struct {
	ID, Name string
	Made     time.Time
	Used     *time.Time
}

// passkeysOf lists, in tx, the passkeys of who the rows let them list and get, as [Identity.grantsOf] does the grants. shut says the rows keep some from them.
func (m *Identity) passkeysOf(ctx context.Context, tx pgx.Tx, who z0.Principal) (list []passkeyView, shut bool, err error) {
	rows, err := tx.Query(ctx, `SELECT id::text, name, coalesce(registered_at, created_at), last_used_at FROM passkeys WHERE user_id = $1 AND deleted_at IS NULL
		ORDER BY coalesce(registered_at, created_at), id`, who.Actor)
	if err != nil {
		return nil, false, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[passkeyView])
	if err != nil || len(all) == 0 {
		return nil, false, err
	}
	const what = "a person's passkeys"
	if m.permitsIn(ctx, tx, z0.Request{Resource: "passkey", Op: z0.OpList}, who, what) {
		for _, k := range all {
			if m.permitsIn(ctx, tx, z0.Request{Resource: "passkey", Op: z0.OpGet, Old: map[string]any{"id": k.ID}}, who, what) {
				list = append(list, k)
			}
		}
	}
	return list, len(list) < len(all), nil
}

// acceptedPasskeys is what the browser may tell the password manager (WebAuthn Level 3 §5.1.10, signalAllAcceptedCredentials), so that it no longer offers
// a passkey that was removed: the ids of the credentials of the passkeys that are there. The page gives them only to a login that may write a credential,
// as begin_passkey does, whose options exclude the same ones.
func (m *Identity) acceptedPasskeys(ctx context.Context, tx pgx.Tx, actor string) (string, error) {
	rows, err := tx.Query(ctx, `SELECT c.credential_id FROM passkey_credential c JOIN passkeys p ON p.id = c.passkey_id WHERE p.user_id = $1 AND p.deleted_at IS NULL ORDER BY 1`, actor)
	if err != nil {
		return "", err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(map[string]any{"rpId": m.opt.rpID, "userId": webauthn.Text(userHandle(actor)), "allAcceptedCredentialIds": append([]string{}, ids...)})
	return string(b), err
}

// factorStateSQL is the second factor of the user $1, as the account says it: whether one is on, whether the authenticator is, and how many recovery codes are left.
const factorStateSQL = `SELECT identity.factor_on(id), identity.totp_on(id), coalesce(recovery_codes_left, 0) FROM users WHERE id = $1`

// factorState reads [factorStateSQL].
func (m *Identity) factorState(ctx context.Context, actor string) (on, authenticator bool, codes int, err error) {
	err = m.pool.QueryRow(ctx, factorStateSQL, actor).Scan(&on, &authenticator, &codes)
	return on, authenticator, codes, err
}

// newPasskey is what the page of a new passkey shows. First says the person has no second factor yet: the passkey changes how the password signs in.
type newPasskey struct {
	CSRF, Name, Fault, Options string
	First                      bool
}

// showNewPasskey shows the page of a new passkey, with the name it proposes: one that tells the passkeys of a person apart until they give a better one.
func (m *Identity) showNewPasskey(w http.ResponseWriter, r *http.Request, bs bsession, status int, name, fault string) {
	var made int
	on, _, _, err := m.factorState(r.Context(), bs.actor)
	if err == nil {
		err = m.pool.QueryRow(r.Context(), `SELECT count(*) FROM passkeys WHERE user_id = $1 AND deleted_at IS NULL`, bs.actor).Scan(&made)
	}
	if err != nil {
		m.busyPage(w, err)
		return
	}
	proposed := "Passkey"
	if made > 0 {
		proposed = fmt.Sprintf("Passkey %d", made+1)
	}
	v := newPasskey{CSRF: csrf(w, r), Name: cmp.Or(name, proposed), Fault: fault, Options: accountOptions, First: !on}
	w.Header().Set("Content-Security-Policy", accountCSP)
	m.render(w, status, "passkey", v)
}

// passkeyPage is GET /account/passkey, where a password manager sends its user too (the Passkey Endpoints document).
func (m *Identity) passkeyPage(w http.ResponseWriter, r *http.Request) {
	if !m.passkeysHere() {
		m.errorPage(w, http.StatusNotFound, "no passkey is made on this page")
		return
	}
	if bs, ok := m.credentialPage(w, r); ok {
		m.showNewPasskey(w, r, bs, http.StatusOK, "", "")
	}
}

// passkeyBegin is POST /account/passkey/options, which the script of the page asks when its button is pressed: POST /users/{id}/begin_passkey of the person
// of the browser session, with the login of that session, which its challenge is bound to.
func (m *Identity) passkeyBegin(w http.ResponseWriter, r *http.Request) {
	if bs, _, _, ok := m.accountPost(w, r); ok {
		m.optionsFor(w, r, m.who(bs), bs.id)
	}
}

// passkeyAdd is POST /account/passkey: POST /users/{id}/add_passkey of the person of the browser session, with what the script made of the options. The
// script sends none when the options were refused, or their login has ended: they are asked for once more here, for what the refusal says to a person. A form
// with no credential that is not refused leaves a challenge nobody gets, as a begin_passkey nobody finishes does: it needs the same fresh login, and goes
// at the prune. The codes drawn with a passkey are in this answer alone, which no cache keeps: the page of the codes, from which the person goes on to the
// account.
func (m *Identity) passkeyAdd(w http.ResponseWriter, r *http.Request) {
	bs, _, _, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	who, name := m.who(bs), r.PostFormValue("name")
	var in registrationIn
	act := func(w http.ResponseWriter) { m.optionsFor(w, r, who, bs.id) }
	if json.Unmarshal([]byte(r.PostFormValue("credential")), &in) == nil {
		in.Name = name
		act = func(w http.ResponseWriter) { m.registerPasskey(w, r, who, bs.id, in) }
	}
	s := hear(act)
	switch s.status {
	case http.StatusCreated:
		if codes := s.codes(); len(codes) > 0 {
			m.page(w, r, Page{Name: "recovery_codes", Status: http.StatusOK, Request: accountPath + "?notice=passkey", Codes: codes})
			return
		}
		redirectSeeOther(w, accountPath+"?notice=passkey")
	case http.StatusOK: // options, and nothing made of them
		m.showNewPasskey(w, r, bs, http.StatusBadRequest, name, "The passkey was not made. Try again.")
	default:
		if s.word("code") == passkeyBad.code && m.madeBefore(r.Context(), bs.actor, in.RawID) {
			m.render(w, http.StatusConflict, "enrolled", accountPath)
			return
		}
		if fault, answered := m.refusal(w, r, s); !answered {
			m.showNewPasskey(w, r, bs, s.status, name, fault)
		}
	}
}

// madeBefore says the credential of the id is a passkey of the person already: the form of its registration was sent again (the page of the codes loaded
// anew, an answer that was lost), and its challenge is spent. The codes were in the first answer. A failed read is a no.
func (m *Identity) madeBefore(ctx context.Context, actor, rawID string) (made bool) {
	id, err := webauthn.Base64(rawID)
	if err != nil {
		return false
	}
	err = m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM passkey_credential c JOIN passkeys p ON p.id = c.passkey_id
		WHERE c.credential_digest = $1 AND p.user_id = $2 AND p.deleted_at IS NULL)`, credentialDigest(id), actor).Scan(&made)
	return err == nil && made
}

// listed is the passkey id of the person among those the account lists, for a page about it. It answers itself when it is none of them.
func (m *Identity) listed(w http.ResponseWriter, r *http.Request, bs bsession, id string) (k passkeyView, alone, ok bool) {
	var list []passkeyView
	if err := m.serializable(r.Context(), true, func(tx pgx.Tx) (e error) {
		list, _, e = m.passkeysOf(r.Context(), tx, m.who(bs))
		return e
	}); err != nil {
		m.busyPage(w, err)
		return k, false, false
	}
	i := slices.IndexFunc(list, func(k passkeyView) bool { return strings.EqualFold(k.ID, id) })
	if i < 0 {
		m.errorPage(w, http.StatusNotFound, noSuchPasskey.detail)
		return k, false, false
	}
	return list[i], len(list) == 1, true
}

// mayWrite reads the live passkey id in dtx, the transaction of p's own write of it, and asks the rows as they judge PATCH and DELETE /passkeys/{id}: p with
// the login of the browser session, and no handler. ctx is the request's and not the Do's, whose question would be judged as p with no login. A passkey of
// somebody else is the 404 of one that is not there. The rows may refuse for the login: a removal then asks for another as the check's own does; a rename does not,
// since its write is p's own and carries no login ([z0.As]), so that no sign-in would let it through.
// Law: ModuleWrite.allowed_on_stored
func (m *Identity) mayWrite(r *http.Request, dtx z0.Tx, p z0.Principal, id string, req z0.Request) (*factorNo, error) {
	rec, live, err := dtx.Get("passkey", id)
	switch {
	case err != nil:
		return nil, err
	case !live || !strings.EqualFold(asString(rec["user_id"]), p.Actor):
		return noSuchPasskey, nil
	}
	req.Resource, req.Old = "passkey", map[string]any{"id": id}
	err = m.askIn(r.Context(), platform.SQL(dtx), req, p)
	switch {
	case err == nil:
		return nil, nil
	case !errors.Is(err, z0.ErrForbidden):
		return nil, err
	case req.Op == z0.OpDelete && hear(func(w http.ResponseWriter) { z0.WriteInsufficientScope(w, r, err) }).status == http.StatusUnauthorized:
		return callerStale, nil
	}
	return rowsRefused, nil
}

func renameForm(id, name string) formView {
	return formView{Title: "Rename this passkey", Action: passkeyRename, Button: "Rename it", Link: accountPath, LinkText: "Back to your account", Hidden: map[string]string{"id": id}, Once: true,
		Fields: []formField{{Name: "name", Label: "Name", Type: "text", Autocomplete: "off", Value: name, Max: 100, Hint: "A name by which you know the device or the password manager it is in."}}}
}

// renamePage is GET /account/passkey/rename?id=.
func (m *Identity) renamePage(w http.ResponseWriter, r *http.Request) {
	bs, _, ok := m.accountUser(w, r)
	if !ok {
		return
	}
	if k, _, ok := m.listed(w, r, bs, r.URL.Query().Get("id")); ok {
		m.form(w, r, http.StatusOK, renameForm(k.ID, k.Name))
	}
}

// renameSubmit is POST /account/passkey/rename: PATCH /passkeys/{id} of the person of the browser session. A name is no credential, so it asks for no newer
// login, as the route does not.
func (m *Identity) renameSubmit(w http.ResponseWriter, r *http.Request) {
	bs, _, id, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	name, p := strings.TrimSpace(r.PostFormValue("name")), m.who(bs)
	v := renameForm(id, name)
	if n := len([]rune(name)); n == 0 || n > 100 {
		v.Fields[0].Fault = "A name has 1 to 100 characters."
		m.form(w, r, http.StatusBadRequest, v)
		return
	}
	s := hear(func(w http.ResponseWriter) {
		if !uuidShaped(id) {
			problem(w, noSuchPasskey.status, noSuchPasskey.code, noSuchPasskey.detail, 0)
			return
		}
		if done, _ := m.callerTx(w, r, caller{id: p.Actor, tokenID: bs.id}, false, "the passkey could not be renamed", z0.As(p), func(dtx z0.Tx, _ tokenRow) (*factorNo, error) {
			set := map[string]any{"name": name}
			if no, err := m.mayWrite(r, dtx, p, id, z0.Request{Op: z0.OpPatch, New: set}); no != nil || err != nil {
				return no, err
			}
			_, err := dtx.Patch("passkey", id, set)
			return nil, err
		}); done {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	if s.status == http.StatusNoContent {
		redirectSeeOther(w, accountPath)
		return
	}
	if fault, answered := m.refusal(w, r, s); !answered {
		v.Fault = fault
		m.form(w, r, s.status, v)
	}
}

// showRemove shows the question before the passkey id of the person is removed: what it means, for a person whose one second factor it is too.
func (m *Identity) showRemove(w http.ResponseWriter, r *http.Request, bs bsession, id string, status int, fault string) {
	k, alone, ok := m.listed(w, r, bs, id)
	if !ok {
		return
	}
	_, authenticator, _, err := m.factorState(r.Context(), bs.actor)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	v := formView{Title: "Remove this passkey?", Intro: "“" + k.Name + "” will not sign you in any more. This cannot be undone: to use that device again, you make a new passkey on it.",
		Fault: fault, Action: passkeyRemove, Button: "Remove it", Link: accountPath, LinkText: "Keep it", Hidden: map[string]string{"id": k.ID}, Once: true}
	if alone && !authenticator {
		v.After = "It is your only second factor. Without it, whoever learns your password can sign in with that alone. Your recovery codes end with it."
	}
	m.form(w, r, status, v)
}

// removePage is GET /account/passkey/remove?id=.
func (m *Identity) removePage(w http.ResponseWriter, r *http.Request) {
	if bs, ok := m.credentialPage(w, r); ok {
		m.showRemove(w, r, bs, r.URL.Query().Get("id"), http.StatusOK, "")
	}
}

// removeSubmit is POST /account/passkey/remove: DELETE /passkeys/{id} of the person of the browser session.
func (m *Identity) removeSubmit(w http.ResponseWriter, r *http.Request) {
	bs, _, id, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	s := hear(func(w http.ResponseWriter) { m.removePasskey(w, r, m.who(bs), bs.id, id) })
	switch {
	case s.status == http.StatusNoContent:
		redirectSeeOther(w, accountPath+"?notice=removed")
	case s.word("code") == "database_refused": // passkey_keeps_signin
		m.showRemove(w, r, bs, id, http.StatusConflict, "This passkey is your only way to sign in, so it stays. Choose a password first (“Forgot your password?” on the sign-in page), or add another passkey.")
	default:
		if fault, answered := m.refusal(w, r, s); !answered {
			m.showRemove(w, r, bs, id, s.status, fault)
		}
	}
}

// removePasskey is DELETE /passkeys/{id} for the person p, whose login is the row tokenID of a browser session. That route is core's, and its login is the one a
// verifier gave the request; no code of a module acts as a login ([z0.As]), so the page asks what the route asks in one transaction of its own: the rows,
// as p with that login and no handler ([Identity.mayWrite]), and the credential-write check ([credentialOK]: the login live, of the last reauthWindow, of two
// factors when one is on, from its own row). Only then does the module's handler delete the passkey for p. The trigger passkeys_keep_signin
// refuses the last way in, whoever deletes. The notice is a row of the same transaction: the module's own delete is told by nobody else ([matchOffboard]).
// Law: Passkey.cred_write_check
func (m *Identity) removePasskey(w http.ResponseWriter, r *http.Request, p z0.Principal, tokenID, id string) {
	if !uuidShaped(id) {
		problem(w, noSuchPasskey.status, noSuchPasskey.code, noSuchPasskey.detail, 0)
		return
	}
	c := caller{id: p.Actor, tokenID: tokenID}
	// (needFresh is credentialOK's here, after the rows, as at the route)
	if done, _ := m.callerTx(w, r, c, false, "the passkey could not be removed", z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		if err := lockUser(r.Context(), platform.SQL(dtx), c.id); err != nil {
			return nil, err
		}
		if no, err := m.mayWrite(r, dtx, p, id, z0.Request{Op: z0.OpDelete}); no != nil || err != nil {
			return no, err
		}
		if no, err := credentialOK(dtx, c, p, t); no != nil || err != nil {
			return no, err
		}
		// Law: Passkey.last_signin_kept
		if _, err := dtx.Delete("passkey", id); err != nil {
			return nil, err
		}
		var email string
		if err := platform.SQL(dtx).QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, c.id).Scan(&email); err != nil {
			return nil, err
		}
		return nil, m.notice(dtx, Message{To: email, Purpose: PurposeFactorRemoved, Locale: locale(r)})
	}); !done {
		return
	}
	m.event(r, "passkey_removed", "ok", "user", p.Actor, "passkey", id)
	w.WriteHeader(http.StatusNoContent)
}

// ---- the recovery codes of the account ----

// codes are the recovery codes of an answer, none for one that has none.
func (s *said) codes() []string {
	var out struct {
		Codes []string `json:"recovery_codes"`
	}
	_ = json.Unmarshal(s.body.Bytes(), &out)
	return out.Codes
}

// showCodes shows the page that makes new recovery codes. Somebody with no second factor has none, and is led to the account.
func (m *Identity) showCodes(w http.ResponseWriter, r *http.Request, bs bsession, status int, fault string) {
	switch on, _, left, err := m.factorState(r.Context(), bs.actor); {
	case err != nil:
		m.busyPage(w, err)
	case !on:
		redirectSeeOther(w, accountPath)
	default:
		after := "You get 10 new ones, shown once."
		if left > 0 {
			after += " The codes you have now stop working at that moment."
		}
		m.form(w, r, status, formView{Title: "Make new recovery codes", Fault: fault, Action: accountCodes, Button: "Make new recovery codes", Link: accountPath, LinkText: "Back to your account", Once: true,
			Intro: fmt.Sprintf("If you lose your phone or your passkey, your password and a recovery code sign you in, each code once. You have %d left.", left),
			After: after})
	}
}

// codesPage is GET /account/codes.
func (m *Identity) codesPage(w http.ResponseWriter, r *http.Request) {
	if bs, ok := m.credentialPage(w, r); ok {
		m.showCodes(w, r, bs, http.StatusOK, "")
	}
}

// codesSubmit is POST /account/codes: POST /users/{id}/regenerate_recovery_codes of the person of the browser session, with the login of that session. The
// codes are in this answer alone, which no cache keeps: a form that is sent again makes others, and these are void then.
func (m *Identity) codesSubmit(w http.ResponseWriter, r *http.Request) {
	bs, _, _, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	_, _, left, err := m.factorState(r.Context(), bs.actor) // before they are gone
	if err != nil {
		m.busyPage(w, err)
		return
	}
	s := hear(func(w http.ResponseWriter) { m.newCodes(w, r, m.who(bs), bs.id, "") })
	switch {
	case s.status == http.StatusOK:
		m.page(w, r, Page{Name: "recovery_codes", Status: http.StatusOK, Request: accountPath, Codes: s.codes(), Renewed: left > 0})
	case s.word("code") == factorNotEnabled.code:
		redirectSeeOther(w, accountPath)
	default:
		if fault, answered := m.refusal(w, r, s); !answered {
			m.showCodes(w, r, bs, s.status, fault)
		}
	}
}
