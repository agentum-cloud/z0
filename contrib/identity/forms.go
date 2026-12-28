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
	"log/slog"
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

// The pages with which a person looks after their own way in: a forgotten password (/forgot), an account to make (/signup), an invitation (/invitation) and a
// change of password (/account/password). Each does what a route of the API does, by the same function: one throttle, one order, one work and one answer, so
// what the answers do not tell a program they do not tell here, and only the words are a person's ([hear]). They are the module's own whatever
// [WithPageHandler] gives, as the account page is. One signs a person in, with the code that proves a new address, as the route does; after the others the
// login does, with the second factor when one is on.
const (
	forgotPath      = "/forgot"
	signupPath      = "/signup"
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

// formView is a page with one form. Fault is what went wrong with no field to say it at, After what the button does besides, said before it, and More what it
// does for some, behind the line MoreLine, which opens it.
type formView struct {
	Title, Intro, Fault, After, Action, Button string
	MoreLine, More                             string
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
// somebody who has nothing to type there, in the words ForgotText. Focus is set by [Identity.form], and Says: the ids of what the page says before the field that has the focus, which
// a person who hears the page would else go past.
type formField struct {
	Name, Label, Type, Autocomplete, Mode string
	Value, Hint, Fault, Says              string
	Forgot, ForgotText                    string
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
	return fmt.Sprintf("Choose another password: at least %d characters, not one that many people use, and not the name in your address or of this site, with numbers or without.", m.acct.passwordMin.Get(ctx))
}

// notice is what the login says to the one another page sends there: what was done, or what the sign-in is for, and, behind a line that opens it, what is about
// some people alone. address says the sign-in is of who has just typed an address, which its field then holds.
type notice struct {
	says, line, more string
	address          bool
}

// notices are those of the parameter notice. Each is one text for everybody, and says nothing of what was found.
var notices = map[string]notice{
	"reset": {"Your password is changed. Sign in with the new one.", "What else is different now?",
		"API keys, connected apps and linked sign-ins that you had are ended: make again the ones you use. If you have a passkey or an authenticator app, you are asked for one of them, or for a recovery code, after the password.", true},
	"invitation": {"The invitation is accepted. Sign in with the password you have chosen.", "You had an account here before?",
		"Its password is as it was: sign in with that one, or choose a new one with “Forgot your password?”.", true},
	"signup": {says: "Your account is ready. Sign in with the password you have chosen.", address: true},
	"enrol":  {says: "Setting up a second factor needs a sign-in of the last ten minutes. Sign in again: you come back to your account, and there you press “Set up” once more."},
	"again":  {says: "This needs a sign-in of the last ten minutes, and one with your second factor if you have one. Sign in again: you come back to the same page."},
}

// welcome gives the login p what the page before it says to the person (the parameter notice), and the address they typed there.
func (p *Page) welcome(r *http.Request) {
	n := notices[r.URL.Query().Get("notice")]
	p.Notice, p.NoticeLine, p.NoticeMore = n.says, n.line, n.more
	if n.address {
		if ck, err := r.Cookie(cookieAddress); err == nil {
			p.Username = typedAddress(ck.Value)
		}
	}
}

// toLogin sends the browser to the login after what notice says: back to the page or the authorization request the person came from (request, as a form
// of the login has it), else to the first page of the application. This browser keeps the address of the person for that login, in a cookie of ten minutes: the
// address of the page would go into histories and logs. An application with no pages of its own is told of here.
func (m *Identity) toLogin(w http.ResponseWriter, request, notice, email string) {
	to := loginPath + "?request=" + url.QueryEscape(request)
	switch {
	case m.isReturn(request), request == "" && m.paged.Load():
		to = loginReturningTo(m.land(request))
	case request == "":
		m.render(w, http.StatusOK, "done", strings.TrimSpace(notices[notice].says+" "+notices[notice].more))
		return
	}
	http.SetCookie(w, keptCookie(cookieAddress, base64.RawURLEncoding.EncodeToString([]byte(email)), 10*time.Minute))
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

// keptCookie is what this browser keeps for a page of the module, out of the reach of a script and of another site, for ttl; no value takes it away.
func keptCookie(name, value string, ttl time.Duration) *http.Cookie {
	c := &http.Cookie{Name: name, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1}
	if value != "" {
		c.MaxAge = int(ttl.Seconds())
	}
	return c
}

// waitCookie is the cookie name of a page that waits for the code of a mail: the challenge, and the address that was typed.
func waitCookie(name, challenge, email string, ttl time.Duration) *http.Cookie {
	return keptCookie(name, challenge+"."+base64.RawURLEncoding.EncodeToString([]byte(email)), ttl)
}

// waiting is what the cookie name of a page of a code holds, "" for no cookie or one that [waitCookie] did not make.
func waiting(r *http.Request, name string) (challenge, email string) {
	ck, err := r.Cookie(name)
	if err != nil {
		return "", ""
	}
	challenge, enc, _ := strings.Cut(ck.Value, ".")
	if email = typedAddress(enc); email == "" || !shaped(challenge, "") {
		return "", ""
	}
	return challenge, email
}

// typedAddress is the address in a cookie, as [EmailKey] gives it, "" for what is none.
func typedAddress(enc string) string {
	typed, _ := base64.RawURLEncoding.DecodeString(enc) // what does not decode is no address
	email, err := EmailKey(string(typed))
	if err != nil {
		return ""
	}
	return email
}

// pageAt is the address of a page of the module on the way of request, where the login the person comes from goes on to; sent says a code was asked for.
func pageAt(path, request, sent string) string {
	q := url.Values{}
	for k, v := range map[string]string{"request": request, "sent": sent} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return (&url.URL{Path: path, RawQuery: q.Encode()}).String()
}

func forgotAt(request, sent string) string { return pageAt(forgotPath, request, sent) }

// forgotPage is GET /forgot: the address of the one who forgot, or, once a code was asked for (sent), the code and the new password.
func (m *Identity) forgotPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if challenge, email := waiting(r, cookieReset); q.Has("sent") && challenge != "" {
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
		After:    "This signs you out everywhere.",
		MoreLine: "What else it changes", More: "The API keys, the connected apps and the linked sign-ins of an account end with it. Passkeys, an authenticator app and recovery codes stay: " +
			"whoever has any is asked for one of them after the new password.",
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
			http.SetCookie(w, waitCookie(cookieReset, s.word("challenge"), email, m.acct.otpTTL.Get(ctx)))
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
		m.verifyCode(w, r, verifyIn{Challenge: challenge, Email: email, Purpose: PurposeReset, Code: code, Password: &password}, nil, nil)
	})
	v := m.resetForm(ctx, request, email, challenge, false)
	v.Fields[1].Value = code // to be mended
	switch s.status {
	case http.StatusNoContent:
		http.SetCookie(w, keptCookie(cookieReset, "", 0))
		m.toLogin(w, request, "reset", email)
		return
	case http.StatusUnauthorized: // of a code, whatever is wrong with it, and of an account that may not sign in
		v.Fields[1].Fault = "The code is wrong, used or too old. Look at the newest mail, or send another code."
	case http.StatusBadRequest:
		v.Fields[2].Fault = m.passwordFault(ctx) // (the policy is judged before the code, which stays good)
	default:
		v.Fault = s.notNow(w)
	}
	m.form(w, r, s.status, v)
}

// ---- an account to make ----

// signupDoor is the client a visitor comes through who came by request, as a form of the login has it, and whether it is open now: the client of the
// authorization request, or, for a page of the application, the one the application named ([WithPagesClient]). to is request as the login takes it. Nothing
// of the request names a client by itself, and one that nobody named, that is not there or that registered itself has no mode, so it is not open.
// Law: Accounts.doors_of_mode
func (m *Identity) signupDoor(ctx context.Context, request string) (to, client string, areqd areq, open bool, err error) {
	switch {
	case m.isReturn(request), request == "" && m.paged.Load():
		to, client = m.land(request), m.opt.pagesClient
	case request != "":
		if areqd, open, err = m.peekRequest(ctx, request); err != nil || !open {
			return "", "", areq{}, false, err
		}
		to, client = request, areqd.client
	}
	open, err = admitted(ctx, m.pool, client, signupModeOpen)
	return to, client, areqd, open, err
}

// signUpAt is the address of the page of an account to make for who came by request, "" where there is none: the login then says no word of it.
func (m *Identity) signUpAt(ctx context.Context, request string) string {
	to, _, _, open, err := m.signupDoor(ctx, request)
	if err != nil {
		slog.Warn("identity: the sign-in page could not ask whether its client is open, so it offers no account", "error", err)
	}
	if err != nil || !open {
		return ""
	}
	return pageAt(signupPath, to, "")
}

// atSignup is signupDoor for the two routes of the page, and answers itself where the client is not open: 404, as of a page that is not there.
func (m *Identity) atSignup(w http.ResponseWriter, r *http.Request, request string) (to, client string, areqd areq, ok bool) {
	to, client, areqd, open, err := m.signupDoor(r.Context(), request)
	switch {
	case err != nil:
		m.busyPage(w, err)
	case !open:
		m.errorPageOf(w, http.StatusNotFound, "no account is made here, or the way you came has ended. Start again from the application, or ask the people who run it to invite you.", request)
	}
	return to, client, areqd, err == nil && open
}

// signupPage is GET /signup: the address and the password of a new account, or, once a code was mailed (sent), the code. As the page of a forgotten password
// it is made of the cookie of this browser alone, so it is the same for an address that has an account.
func (m *Identity) signupPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	to, _, _, ok := m.atSignup(w, r, q.Get("request"))
	if !ok {
		return
	}
	if challenge, email := waiting(r, cookieSignup); q.Has("sent") && challenge != "" {
		m.form(w, r, http.StatusOK, m.signupCodeForm(r.Context(), to, email, challenge))
		return
	}
	m.form(w, r, http.StatusOK, m.signupForm(r.Context(), to, ""))
}

func (m *Identity) signupForm(ctx context.Context, request, email string) formView {
	return formView{Title: "Create an account", Intro: "Choose a password for " + m.appName() + ". We send a code to your address, and with the code you are in.",
		Action: signupPath, Button: "Send the code", Link: m.loginLink(request), LinkText: "You have an account? Sign in", Hidden: map[string]string{"request": request},
		Fields: []formField{{Name: "username", Label: "Email", Type: "email", Autocomplete: "username", Value: email}, m.newPasswordField(ctx, "Password")}}
}

// signupCodeForm is the page of the code. A taken address gets a mail with no code, so the page has a way on for it, and says the same to everybody.
func (m *Identity) signupCodeForm(ctx context.Context, request, email, challenge string) formView {
	return formView{Title: "Look at your mail", Intro: "A mail is on its way to this address. Type the code that is in it, and you are in. The code is good for " + durWords(m.acct.otpTTL.Get(ctx)) + ".",
		Action: pageAt(signupPath, request, "1"), Button: "Continue", Link: pageAt(signupPath, request, ""), LinkText: "Use another address",
		Hidden: map[string]string{"request": request, "challenge": challenge},
		Fields: []formField{addressField(email), {Name: "code", Label: "Code from the mail", Type: "text", Autocomplete: "one-time-code", Mode: "numeric",
			Forgot: forgotAt(request, ""), ForgotText: "No code came, or the mail says you have an account?"}}}
}

// signupSubmit is POST /signup, both steps. With no challenge it is POST {Prefix}/signup with a password, through the client the person came by: the page of the
// code it leads to, its address and its words are the same for a new and a taken address. With one it is POST {Prefix}/otp/verify, whose login is the
// browser session here: a right code proves the address, and the person is in. The mode of the client is read at every step, and again in the
// transaction of each write, so a client that is closed meanwhile lets nobody through. Where the rows of session want more than a code of a mail, the
// account is ready all the same, and the login goes on.
// Law: Accounts.verify_reads_door
func (m *Identity) signupSubmit(w http.ResponseWriter, r *http.Request) {
	if !m.posted(w, r) {
		return
	}
	request, client, areqd, ok := m.atSignup(w, r, r.PostFormValue("request"))
	if !ok {
		return
	}
	ctx := r.Context()
	email, challenge := strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("challenge")
	if challenge == "" {
		v, password := m.signupForm(ctx, request, email), r.PostFormValue("password")
		if _, err := EmailKey(email); err != nil {
			v.Fields[0].Fault = "This is not an address a mail can go to."
			m.form(w, r, http.StatusBadRequest, v)
			return
		}
		s := hear(func(w http.ResponseWriter) {
			if password == "" { // (the route takes none beside a proof)
				problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(ctx), 0)
				return
			}
			m.signUp(w, r, signupIn{Email: email, Password: password, ClientID: client})
		})
		switch s.status {
		case http.StatusAccepted:
			http.SetCookie(w, waitCookie(cookieSignup, s.word("challenge"), email, m.acct.otpTTL.Get(ctx)))
			redirectSeeOther(w, pageAt(signupPath, request, "1"))
			return
		case http.StatusBadRequest:
			v.Fields[1].Fault = m.passwordFault(ctx)
		default: // (404 too: the client was closed since the door was asked, and the next press says so)
			v.Fault = s.notNow(w)
		}
		m.form(w, r, s.status, v)
		return
	}
	code := strings.Join(strings.Fields(r.PostFormValue("code")), "")
	write, set := m.newBrowser(r)
	user, right, refused := "", false, error(nil)
	s := hear(func(w http.ResponseWriter) {
		m.verifyCode(w, r, verifyIn{Challenge: challenge, Email: email, Purpose: PurposeVerify, Code: code}, write, func(id string, err error) { user, right, refused = id, true, err })
	})
	if right {
		if refused != nil {
			m.event(r, "login", "denied", "user", user, "amr", amrEmail)
		}
		switch {
		case refused == nil:
			http.SetCookie(w, keptCookie(cookieSignup, "", 0))
			set(w)
			m.signedIn(w, r, areqd, request, user)
			return
		case errors.Is(refused, errSessionRefused), errors.Is(refused, errPasswordLogin): // the proof is kept, and no session was made
			http.SetCookie(w, keptCookie(cookieSignup, "", 0))
			m.toLogin(w, request, "signup", email)
			return
		}
		s.status = http.StatusServiceUnavailable // the whole Do rolled back, the code with it
	}
	v := m.signupCodeForm(ctx, request, email, challenge)
	v.Fields[1].Value = code // to be mended
	if s.status == http.StatusUnauthorized {
		v.Fields[1].Fault = "The code is wrong, used or too old. Look at the newest mail."
	} else {
		v.Fault = s.notNow(w)
	}
	m.form(w, r, s.status, v)
}

// ---- an invitation ----

const deadInvitation = "this invitation has been used, or it has ended. If you have accepted it, sign in. If not, ask the person who invited you for a new one."

// shutInvitation is said of a live one while its client admits nobody: it is neither used nor over.
const shutInvitation = "nobody can join here at the moment, so your invitation cannot be accepted now. It is not used up: until the day the mail says, its link works again as soon as people may join. Ask the person who invited you."

// invitedAddress is the address of the live invitation of a token, "" for none, and whether its client admits nobody at the moment. It writes nothing.
func (m *Identity) invitedAddress(ctx context.Context, token, clientID string) (email string, shut bool, err error) {
	var id string
	if err = m.pool.QueryRow(ctx, inviteSQL, inviteDigest(token), z0.At(ctx)).Scan(&id, &email); errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	c, found, err := readClient(ctx, m.pool, clientID)
	if err != nil || !found { // a link that somebody has changed
		return "", false, err
	}
	return email, c.signupMode != signupModeInvitationOnly && c.signupMode != signupModeOpen, nil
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

// invitation shows the page of a live invitation, as say has changed it, and says of any other that it is over, or that nobody can join at the moment.
func (m *Identity) invitation(w http.ResponseWriter, r *http.Request, token, clientID string, status int, say func(v *formView)) {
	switch email, shut, err := m.invitedAddress(r.Context(), token, clientID); {
	case err != nil:
		m.busyPage(w, err)
	case shut:
		m.errorPage(w, http.StatusForbidden, shutInvitation)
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
	email, shut, err := m.invitedAddress(r.Context(), in.Token, in.ClientID) // for the sign-in: once accepted the token names nobody
	switch {
	case err != nil:
		m.busyPage(w, err)
		return
	case shut:
		m.errorPage(w, http.StatusForbidden, shutInvitation)
		return
	}
	s := hear(func(w http.ResponseWriter) {
		if in.Password == "" { // (the route takes none, for a person who signs in with a code of a mail)
			problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0)
			return
		}
		m.accept(w, r, in)
	})
	switch s.status {
	case http.StatusNoContent:
		m.toLogin(w, "", "invitation", email)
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

// heldSQL is what a new password ends or leaves of the person $1: API keys, connected apps, linked sign-ins, and a second factor.
const heldSQL = `SELECT EXISTS (SELECT 1 FROM api_keys WHERE actor_id = $1 AND deleted_at IS NULL), EXISTS (SELECT 1 FROM oauth_grants WHERE actor_id = $1 AND deleted_at IS NULL),
	EXISTS (SELECT 1 FROM login_identities WHERE user_id = $1 AND deleted_at IS NULL), identity.factor_on($1)`

// passwordEnds says what a new password does to the person besides, of what they have and of nothing else.
func (m *Identity) passwordEnds(ctx context.Context, actor string) string {
	held := make([]bool, 4)
	if err := m.pool.QueryRow(ctx, heldSQL, actor).Scan(&held[0], &held[1], &held[2], &held[3]); err != nil {
		slog.Warn("identity: the page of a new password does not know what the person has, so it speaks of everything", "error", err)
		held = []bool{true, true, true, true}
	}
	says := "This signs you out everywhere else."
	var ends []string
	for i, what := range []string{"API keys", "connected apps", "linked sign-ins"} {
		if held[i] {
			ends = append(ends, what)
		}
	}
	if len(ends) > 0 {
		says += " Your " + strings.Join(ends, " and ") + " end with it: make again the ones you use."
	}
	if held[3] {
		says += " Your second factor stays: the next sign-in asks for it after the new password. If somebody else may have been in your account, make new recovery codes too."
	}
	return says
}

func (m *Identity) passwordForm(ctx context.Context, bs bsession) formView {
	back := "" // from a forgotten password to the account again, where there is a login that leads there
	if m.paged.Load() {
		back = accountPath
	}
	return formView{Title: "Change your password", Action: accountPassword, Button: "Change the password", Link: accountPath, LinkText: "Back to your account",
		After: m.passwordEnds(ctx, bs.actor),
		Fields: []formField{addressField(bs.email), {Name: "current", Label: "Password you have now", Type: "password", Autocomplete: "current-password",
			Forgot: forgotAt(back, ""), ForgotText: "Forgot it, or never had one?"},
			m.newPasswordField(ctx, "New password")}}
}

// passwordPage is GET /account/password.
func (m *Identity) passwordPage(w http.ResponseWriter, r *http.Request) {
	if bs, _, ok := m.accountUser(w, r); ok {
		m.form(w, r, http.StatusOK, m.passwordForm(r.Context(), bs))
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
	v := m.passwordForm(r.Context(), bs)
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
