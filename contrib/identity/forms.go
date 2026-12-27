// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The pages with which a person looks after their own way in: a forgotten password (/forgot), an invitation (/invitation) and a change of password
// (/account/password). Each does what a route of the API does, by the same function: one throttle, one order, one work and one answer, so what the
// answers do not tell a program they do not tell here, and only the words are a person's ([hear]). They are the module's own whatever [WithPageHandler]
// gives, as the account page is. None signs anybody in: the login does, after them, with the second factor when one is on.
const (
	forgotPath      = "/forgot"
	invitationPath  = "/invitation"
	accountPassword = "/account/password" // #nosec G101 -- a URL path, no credential
)

// said is what a route of the module answers a program, kept for a page that says it to a person.
type said struct {
	status int
	head   http.Header
	body   bytes.Buffer
}

func (s *said) Header() http.Header         { return s.head }
func (s *said) WriteHeader(code int)        { s.status = code }
func (s *said) Write(b []byte) (int, error) { return s.body.Write(b) }

// hear is what act, the work of a route, answers.
func hear(act func(w http.ResponseWriter)) *said {
	s := &said{status: http.StatusOK, head: http.Header{}}
	act(s)
	return s
}

// word is a text member of the answer: "code" of a refusal.
func (s *said) word(name string) string {
	var m map[string]any
	_ = json.Unmarshal(s.body.Bytes(), &m)
	return asString(m[name])
}

// notNow is what a form says when the answer is about none of its fields: the throttle, or a fault of the server's. It hands on the Retry-After.
func (s *said) notNow(w http.ResponseWriter) string {
	if after := s.head.Get("Retry-After"); after != "" {
		w.Header().Set("Retry-After", after)
	}
	if s.status == http.StatusTooManyRequests {
		return "Too many tries. Wait a few minutes, then try again."
	}
	return "This did not work just now. Try again in a moment."
}

// formView is a page with one form. Fault is what went wrong with no field to say it at, After what the button does besides, said before it.
type formView struct {
	Title, Intro, Fault, After, Action, Button string
	Link, LinkText                             string // the way back, or on
	Hidden                                     map[string]string
	Fields                                     []formField
	Again                                      map[string]string // the hidden fields of a second form, a button alone (AgainText), to the same address
	AgainText                                  string
	CSRF                                       string // this and Script are set by [Identity.form]
	Script                                     bool   // a field has the button that shows a password
	Once                                       bool   // a second press sends nothing (accountScript), on a page with no password
}

// formField is a field of a [formView]: its name is its id. Show gives it the button that shows a password, Forgot is the way on, under the field, of
// somebody who has no password to type. Focus is set by [Identity.form], and Says: the ids of what the page says before the field that has the focus, which
// a person who hears the page would else go past.
type formField struct {
	Name, Label, Type, Autocomplete, Mode string
	Value, Hint, Fault, Forgot, Says      string
	Min, Max                              int
	ReadOnly, Show, Focus                 bool
}

// Described is the ids of the lines that say something of the field: Says, then its fault, else its hint, which a fault takes the place of.
func (f formField) Described() string {
	own := ""
	switch {
	case f.Fault != "":
		own = f.Name + "_error"
	case f.Hint != "":
		own = f.Name + "_hint"
	}
	return strings.TrimSpace(f.Says + " " + own)
}

// form shows v. The first field with a fault has the focus, else the first the person fills in.
func (m *Identity) form(w http.ResponseWriter, r *http.Request, status int, v formView) {
	focus := -1
	for i, f := range v.Fields {
		if !f.ReadOnly && (focus < 0 || f.Fault != "" && v.Fields[focus].Fault == "") {
			focus = i
		}
		v.Script = v.Script || f.Show
	}
	switch {
	case v.Script:
		w.Header().Set("Content-Security-Policy", pageCSP)
	case v.Once:
		w.Header().Set("Content-Security-Policy", accountCSP)
	}
	if focus >= 0 {
		v.Fields[focus].Focus = true
		if v.Fault != "" {
			v.Fields[focus].Says = "error "
		}
		if v.Intro != "" {
			v.Fields[focus].Says += "intro"
		}
	}
	v.CSRF = csrf(w, r)
	m.render(w, status, "form", v)
}

// storable says PostgreSQL can hold s: it takes no byte that is not UTF-8 and no zero byte, which no browser puts into a form or a link by itself.
func storable(s string) bool { return utf8.ValidString(s) && !strings.Contains(s, "\x00") }

// posted reads a form of these pages and its CSRF token. It answers the refusal itself.
func (m *Identity) posted(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	bad := func(vs []string) bool { return slices.ContainsFunc(vs, func(v string) bool { return !storable(v) }) }
	if err := r.ParseForm(); err != nil || !csrfOK(r) || slices.ContainsFunc(slices.Collect(maps.Values(r.PostForm)), bad) {
		m.errorPageOf(w, http.StatusBadRequest, "the form is not valid or has expired: go back and try again", r.PostFormValue("request"))
		return false
	}
	return true
}

func addressField(email string) formField { // read-only, and there for the password manager too, which keeps the new password under it
	return formField{Name: "username", Label: "Email", Type: "email", Autocomplete: "username", Value: email, ReadOnly: true}
}

func (m *Identity) newPasswordField(ctx context.Context, label string) formField {
	least := m.acct.passwordMin.Get(ctx)
	return formField{Name: "password", Label: label, Type: "password", Autocomplete: "new-password", Min: least, Show: true,
		Hint: fmt.Sprintf("At least %d characters, and not one that is easy to guess.", least)}
}

// passwordFault is the refusal of a new password ([Identity.passwordOK]) in words for the one who chose it.
func (m *Identity) passwordFault(ctx context.Context) string {
	return fmt.Sprintf("Choose another password: at least %d characters, not one that many people use, and not the name in your address or of this site.", m.acct.passwordMin.Get(ctx))
}

// notices are what the login says to the one these pages send there, by the parameter notice. Each is one text for everybody: it says what was done, or
// what the sign-in is for, never what was found.
var notices = map[string]string{
	"reset": "Your password is changed. Sign in with the new one. If you have a passkey or an authenticator app, you are asked for one of them, or for a recovery code, after the password.",
	"invitation": "The invitation is accepted. Sign in with the password you have chosen. If you had an account here before, its password is as it was: " +
		"sign in with that one, or choose a new one with “Forgot your password?”.",
	"enrol": "Setting up a second factor needs a sign-in of the last ten minutes. Sign in again: you come back to your account, and there you press “Set up” once more.",
	"again": "This needs a sign-in of the last ten minutes, and one with your second factor if you have one. Sign in again: you come back to the same page.",
}

// toLogin sends the browser to the login after what notice says: back to the page or the authorization request the person came from (request, as a form
// of the login has it), else to the first page of the application. An application with no pages of its own is told of here.
func (m *Identity) toLogin(w http.ResponseWriter, request, notice string) {
	to := loginPath + "?request=" + url.QueryEscape(request)
	switch {
	case m.isReturn(request), request == "" && m.paged.Load():
		to = loginReturningTo(m.land(request))
	case request == "":
		m.render(w, http.StatusOK, "done", notices[notice])
		return
	}
	redirectSeeOther(w, to+"&notice="+url.QueryEscape(notice))
}

// loginLink is the login of request again, "" where there is none to go to.
func (m *Identity) loginLink(request string) string {
	switch {
	case m.isReturn(request), request == "" && m.paged.Load():
		return loginReturningTo(m.land(request))
	case request == "":
		return ""
	}
	return loginPath + "?request=" + url.QueryEscape(request)
}

// ---- a forgotten password ----

// The page of the code has an address of its own, forgotPath with the parameter sent, so that Back, a new load and a phone that dropped the tab while the
// person read the mail show it again. The address names neither the person nor the code: this browser keeps the challenge, with the address that was
// typed, in a cookie for as long as the code is good. The page is made of the cookie alone and never of the row of the code: a row that is gone (its
// user has set a password, say) would tell whoever typed the address that it has an account.
const sentAgain = "again" // the value of sent after the button that sends another code

// resetCookie is the cookie of the page of the code; no challenge is none, and takes it away.
func resetCookie(challenge, email string, ttl time.Duration) *http.Cookie {
	c := &http.Cookie{Name: cookieReset, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1}
	if challenge != "" {
		c.Value, c.MaxAge = challenge+"."+base64.RawURLEncoding.EncodeToString([]byte(email)), int(ttl.Seconds())
	}
	return c
}

// waitingReset is what the cookie of the page of the code holds, "" for no cookie or one that [resetCookie] did not make.
func waitingReset(r *http.Request) (challenge, email string) {
	ck, err := r.Cookie(cookieReset)
	if err != nil {
		return "", ""
	}
	challenge, enc, _ := strings.Cut(ck.Value, ".")
	typed, _ := base64.RawURLEncoding.DecodeString(enc) // what does not decode is no address
	if email, err = EmailKey(string(typed)); err != nil || !shaped(challenge, "") {
		return "", ""
	}
	return challenge, email
}

// forgotAt is the address of /forgot on the way of request, where the login the person comes from goes on to.
func forgotAt(request, sent string) string {
	q := url.Values{}
	for k, v := range map[string]string{"request": request, "sent": sent} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return (&url.URL{Path: forgotPath, RawQuery: q.Encode()}).String()
}

// forgotPage is GET /forgot: the address of the one who forgot, or, once a code was asked for (sent), the code and the new password.
func (m *Identity) forgotPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if challenge, email := waitingReset(r); q.Has("sent") && challenge != "" {
		m.form(w, r, http.StatusOK, m.resetForm(r.Context(), q.Get("request"), email, challenge, q.Get("sent") == sentAgain))
		return
	}
	m.form(w, r, http.StatusOK, m.forgotForm(q.Get("request"), ""))
}

func (m *Identity) forgotForm(request, email string) formView {
	return formView{Title: "Forgot your password?", Intro: "Type the address you sign in with. We send a code to it, and with the code you choose a new password.",
		Action: forgotPath, Button: "Send the code", Link: m.loginLink(request), LinkText: "Back to the sign-in", Hidden: map[string]string{"request": request},
		Fields: []formField{{Name: "username", Label: "Email", Type: "email", Autocomplete: "username", Value: email}}}
}

// resetForm is the page of the code. A code opens the challenge it was mailed for and no other, so after another one was sent (again) the older mails are
// of no use here, and the page says so.
func (m *Identity) resetForm(ctx context.Context, request, email, challenge string, again bool) formView {
	sent, good := "a code is on its way to it.", "The code is good for "+durWords(m.acct.otpTTL.Get(ctx))+"."
	if again {
		sent = "another code is on its way to it. Use the one in the newest mail, not an older one."
	}
	return formView{Title: "Choose a new password", Intro: "If an account here has this address, " + sent + " " + good,
		Action: forgotAt(request, "1"), Button: "Set the new password", Link: forgotAt(request, ""), LinkText: "Use another address",
		After: "This signs you out everywhere, and the API keys and the connected apps of your account end with it. Passkeys, an authenticator app and recovery codes stay: " +
			"if you have any, you are asked for one of them after the new password.",
		Hidden: map[string]string{"request": request, "challenge": challenge},
		Again:  map[string]string{"request": request, "username": email, "sent": sentAgain}, AgainText: "Send another code",
		Fields: []formField{addressField(email), {Name: "code", Label: "Code from the mail", Type: "text", Autocomplete: "one-time-code", Mode: "numeric"},
			m.newPasswordField(ctx, "New password")}}
}

// forgotSubmit is POST /forgot, both steps. With no challenge it is POST {Prefix}/otp for a reset: the page of the code it leads to, its address and its
// words are the same for every address, known, unknown or disabled. With one it is POST {Prefix}/otp/verify without the login that route issues: a right
// code sets the password and ends what was open ([Identity.win]), and the person goes on to the login. A refusal is the answer of the form itself, at the
// address of the page of the code.
func (m *Identity) forgotSubmit(w http.ResponseWriter, r *http.Request) {
	if !m.posted(w, r) {
		return
	}
	ctx := r.Context()
	request, email, challenge := r.PostFormValue("request"), strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("challenge")
	if challenge == "" {
		s := hear(func(w http.ResponseWriter) { m.sendCode(w, r, email, PurposeReset) })
		v := m.forgotForm(request, email)
		switch s.status {
		case http.StatusAccepted:
			http.SetCookie(w, resetCookie(s.word("challenge"), email, m.acct.otpTTL.Get(ctx)))
			sent := "1"
			if r.PostFormValue("sent") == sentAgain {
				sent = sentAgain
			}
			redirectSeeOther(w, forgotAt(request, sent))
			return
		case http.StatusBadRequest:
			v.Fields[0].Fault = "This is not an address a mail can go to."
		default:
			v.Fault = s.notNow(w)
		}
		m.form(w, r, s.status, v)
		return
	}
	password := r.PostFormValue("password")
	code := strings.Join(strings.Fields(r.PostFormValue("code")), "")
	s := hear(func(w http.ResponseWriter) {
		m.verifyCode(w, r, verifyIn{Challenge: challenge, Email: email, Purpose: PurposeReset, Code: code, Password: &password}, false)
	})
	v := m.resetForm(ctx, request, email, challenge, false)
	switch s.status {
	case http.StatusNoContent:
		http.SetCookie(w, resetCookie("", "", 0))
		m.toLogin(w, request, "reset")
		return
	case http.StatusUnauthorized: // of a code, whatever is wrong with it, and of an account that may not sign in
		v.Fields[1].Fault = "The code is wrong, used or too old. Look at the newest mail, or send another code."
	case http.StatusBadRequest:
		v.Fields[1].Value, v.Fields[2].Fault = code, m.passwordFault(ctx) // (the policy is judged before the code, which stays good)
	default:
		v.Fault = s.notNow(w)
	}
	m.form(w, r, s.status, v)
}

// ---- an invitation ----

const deadInvitation = "this invitation has been used, or it has ended. If you have accepted it, sign in. If not, ask the person who invited you for a new one."

// invitedAddress is the address of the live invitation of a token, through a client that admits one, "" for none. It writes nothing.
func (m *Identity) invitedAddress(ctx context.Context, token, clientID string) (email string, err error) {
	if open, e := admitted(ctx, m.pool, clientID, signupModeInvitationOnly, signupModeOpen); e != nil || !open {
		return "", e
	}
	var id string
	if err = m.pool.QueryRow(ctx, inviteSQL, inviteDigest(token), z0.At(ctx)).Scan(&id, &email); errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return email, err
}

// invitationPage is GET /invitation?token=&client_id=, the link in the mail of an invitation. Opening it does nothing, however often and whoever opens it
// (the scanner of a mailbox does): the button accepts. Whoever has the link has the mail, so the page says which address was invited, and nothing of
// whether it has an account.
func (m *Identity) invitationPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	token, client := q.Get("token"), q.Get("client_id")
	if !storable(token) || !storable(client) {
		m.errorPage(w, http.StatusUnauthorized, deadInvitation)
		return
	}
	m.invitation(w, r, token, client, http.StatusOK, func(*formView) {})
}

// invitation shows the page of a live invitation, as say has changed it, and says of any other that it is over.
func (m *Identity) invitation(w http.ResponseWriter, r *http.Request, token, clientID string, status int, say func(v *formView)) {
	switch email, err := m.invitedAddress(r.Context(), token, clientID); {
	case err != nil:
		m.busyPage(w, err)
	case email == "":
		m.errorPage(w, http.StatusUnauthorized, deadInvitation)
	default:
		v := formView{Title: "Accept your invitation", Intro: "You are invited to " + m.appName() + ". Choose a password, and sign in with it.",
			Action: invitationPath, Button: "Accept the invitation", Hidden: map[string]string{"token": token, "client_id": clientID},
			Fields: []formField{addressField(email), m.newPasswordField(r.Context(), "Password")}}
		say(&v)
		m.form(w, r, status, v)
	}
}

// invitationSubmit is POST /invitation: POST {Prefix}/invitations/accept with a password, then the login, whose notice is the same for everybody.
func (m *Identity) invitationSubmit(w http.ResponseWriter, r *http.Request) {
	if !m.posted(w, r) {
		return
	}
	in := acceptIn{Token: r.PostFormValue("token"), ClientID: r.PostFormValue("client_id"), Password: r.PostFormValue("password")}
	s := hear(func(w http.ResponseWriter) {
		if in.Password == "" { // (the route takes none, for a person who signs in with a code of a mail)
			problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0)
			return
		}
		m.accept(w, r, in)
	})
	switch s.status {
	case http.StatusNoContent:
		m.toLogin(w, "", "invitation")
	case http.StatusUnauthorized:
		m.errorPage(w, http.StatusUnauthorized, deadInvitation)
	default:
		m.invitation(w, r, in.Token, in.ClientID, s.status, func(v *formView) {
			if s.status == http.StatusBadRequest {
				v.Fields[1].Fault = m.passwordFault(r.Context())
			} else {
				v.Fault = s.notNow(w)
			}
		})
	}
}

// ---- the password of the account ----

func (m *Identity) passwordForm(ctx context.Context, email string) formView {
	back := "" // from a forgotten password to the account again, where there is a login that leads there
	if m.paged.Load() {
		back = accountPath
	}
	return formView{Title: "Change your password", Action: accountPassword, Button: "Change the password", Link: accountPath, LinkText: "Back to your account",
		After: "This signs you out everywhere else, and the API keys and the connected apps of your account end with it. Passkeys, an authenticator app and recovery codes stay: " +
			"if you have any, you are asked for one of them at the next sign-in, after the new password. If somebody else may have been in your account, make new recovery codes too.",
		Fields: []formField{addressField(email), {Name: "current", Label: "Password you have now", Type: "password", Autocomplete: "current-password", Forgot: forgotAt(back, "")},
			m.newPasswordField(ctx, "New password")}}
}

// passwordPage is GET /account/password.
func (m *Identity) passwordPage(w http.ResponseWriter, r *http.Request) {
	if bs, _, ok := m.accountUser(w, r); ok {
		m.form(w, r, http.StatusOK, m.passwordForm(r.Context(), bs.email))
	}
}

// passwordSubmit is POST /account/password: POST /users/{id}/change_password of the person of the browser session, with the login of that session.
func (m *Identity) passwordSubmit(w http.ResponseWriter, r *http.Request) {
	bs, _, _, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	current := r.PostFormValue("current")
	s := hear(func(w http.ResponseWriter) {
		if current == "" { // (the route takes none within ten minutes of a login: the page always asks)
			problem(w, http.StatusForbidden, "invalid_credentials", "", 0)
			return
		}
		m.newPassword(w, r, m.who(bs), bs.id, current, r.PostFormValue("password"))
	})
	v := m.passwordForm(r.Context(), bs.email)
	switch code := s.word("code"); {
	case s.status == http.StatusNoContent:
		redirectSeeOther(w, accountPath+"?notice=password")
		return
	case s.status == http.StatusUnauthorized:
		m.signInFirst(w, r)
		return
	case s.status == http.StatusBadRequest:
		v.Fields[2].Fault = m.passwordFault(r.Context())
	case code == "invalid_credentials":
		v.Fields[1].Fault = "This is not the password you have now."
	case code == mfaLoginRequired.code:
		v.Fault = "You have a second factor. Sign out, sign in again with it, and then change your password."
	case s.status == http.StatusForbidden:
		v.Fault = "The rules of this application do not let you change your password."
	default:
		v.Fault = s.notNow(w)
	}
	m.form(w, r, s.status, v)
}
