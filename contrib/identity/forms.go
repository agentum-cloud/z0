// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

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

// formView is a page with one form. Fault is what went wrong with no field to say it at, After what the button does besides.
type formView struct {
	Title, Intro, Fault, After, Action, Button string
	Link, LinkText                             string // the way back, or on
	Hidden                                     map[string]string
	Fields                                     []formField
	CSRF                                       string // this and Script are set by [Identity.form]
	Script                                     bool   // a field has the button that shows a password
}

// formField is a field of a [formView]: its name is its id. Show gives it the button that shows a password, Focus is set by [Identity.form].
type formField struct {
	Name, Label, Type, Autocomplete, Mode string
	Value, Hint, Fault                    string
	Min                                   int
	ReadOnly, Show, Focus                 bool
}

// Described is the id of the line that says something of the field: its fault, else its hint, which a fault takes the place of.
func (f formField) Described() string {
	switch {
	case f.Fault != "":
		return f.Name + "_error"
	case f.Hint != "":
		return f.Name + "_hint"
	}
	return ""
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
	if v.Script {
		w.Header().Set("Content-Security-Policy", pageCSP)
	}
	if focus >= 0 {
		v.Fields[focus].Focus = true
	}
	v.CSRF = csrf(w, r)
	m.render(w, status, "form", v)
}

// posted reads a form of these pages and its CSRF token. It answers the refusal itself.
func (m *Identity) posted(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !csrfOK(r) {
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

// notices are what the login says to the one these pages send there, by the parameter notice. Each is one text for everybody: it says what was done,
// never what was found.
var notices = map[string]string{
	"reset": "Your password is changed. Sign in with the new one.",
	"invitation": "The invitation is accepted. Sign in with the password you have chosen. If you had an account here before, its password is as it was: " +
		"sign in with that one, or choose a new one with “Forgot your password?”.",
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

// forgotPage is GET /forgot: the address of the one who forgot. request is where the login they come from goes on to.
func (m *Identity) forgotPage(w http.ResponseWriter, r *http.Request) {
	m.form(w, r, http.StatusOK, m.forgotForm(r.URL.Query().Get("request"), ""))
}

func (m *Identity) forgotForm(request, email string) formView {
	return formView{Title: "Forgot your password?", Intro: "Type the address you sign in with. We send a code to it, and with the code you choose a new password.",
		Action: forgotPath, Button: "Send the code", Link: m.loginLink(request), LinkText: "Back to the sign-in", Hidden: map[string]string{"request": request},
		Fields: []formField{{Name: "username", Label: "Email", Type: "email", Autocomplete: "username", Value: email}}}
}

func (m *Identity) resetForm(ctx context.Context, request, email, challenge string) formView {
	return formView{Title: "Choose a new password",
		Intro:  "If an account here has this address, a code is on its way to it. The code is good for " + durWords(m.acct.otpTTL.Get(ctx)) + ".",
		Action: forgotPath, Button: "Set the new password", Link: forgotPath + "?request=" + url.QueryEscape(request), LinkText: "Send another code",
		After:  "This signs you out everywhere. The passkeys, the API keys and the connected apps of your account end with it.",
		Hidden: map[string]string{"request": request, "challenge": challenge},
		Fields: []formField{addressField(email), {Name: "code", Label: "Code from the mail", Type: "text", Autocomplete: "one-time-code", Mode: "numeric"},
			m.newPasswordField(ctx, "New password")}}
}

// forgotSubmit is POST /forgot, both steps. With no challenge it is POST {Prefix}/otp for a reset: the next page, its status and its words are the
// same for every address, known, unknown or disabled. With one it is POST {Prefix}/otp/verify without the login that route issues: a right code sets
// the password and ends what was open ([Identity.win]), and the person goes on to the login.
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
			m.form(w, r, http.StatusOK, m.resetForm(ctx, request, email, s.word("challenge")))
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
	v := m.resetForm(ctx, request, email, challenge)
	switch s.status {
	case http.StatusNoContent:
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
	m.invitation(w, r, q.Get("token"), q.Get("client_id"), http.StatusOK, func(*formView) {})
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
	return formView{Title: "Change your password", Action: accountPassword, Button: "Change the password", Link: accountPath, LinkText: "Back to your account",
		After: "This signs you out everywhere else. The passkeys, the API keys and the connected apps of your account end with it.",
		Fields: []formField{addressField(email), {Name: "current", Label: "Password you have now", Type: "password", Autocomplete: "current-password"},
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
		m.errorPage(w, http.StatusUnauthorized, notSignedIn)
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
