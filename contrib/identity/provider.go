// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/subtle"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// The provider is what Config.Issuer turns on: the browser session, the login and consent pages, /authorize, /token. Its paths are at the
// root of the host, because a client reads them from the metadata and the pages are a user's.
const (
	authorizePath  = "/authorize"
	loginPath      = "/login"
	mfaPath        = "/mfa"
	consentPath    = "/consent"
	tokenPath      = "/token"
	logoutPath     = "/logout"
	revokePath     = "/revoke"
	introspectPath = "/introspect"
)

// providerSettings are the lifetimes of the provider. All are high impact: a longer one keeps a login, a code or a request alive longer.
type providerSettings struct {
	code, request, browserIdle, browserAbsolute, idToken *z0.Setting[time.Duration]
	rate                                                 *z0.Setting[int]
	revokeClients                                        *z0.Setting[bool]
}

func newProviderSettings() providerSettings {
	set := func(key, doc string, def, lo, hi time.Duration) *z0.Setting[time.Duration] {
		return &z0.Setting[time.Duration]{Key: key, Default: def, Min: lo, Max: hi, Live: true, HighImpact: true, Doc: doc}
	}
	const day = 24 * time.Hour
	return providerSettings{
		revokeClients: &z0.Setting[bool]{Key: "identity.password_change.revoke_clients", Default: false, Live: true,
			Doc: "Whether a change of password also ends the tokens of the applications the person consented to (their consents stay). Off: it ends the person's other sign-ins only; a reset by mail always ends every token."},
		code:            set("identity.provider.code_ttl", "How long an authorization code can be redeemed.", time.Minute, 10*time.Second, 10*time.Minute),
		request:         set("identity.provider.request_ttl", "How long the login and the consent of one authorization request may take.", 10*time.Minute, time.Minute, time.Hour),
		browserIdle:     set("identity.browser.idle_ttl", "How long a browser session lives unused.", 2*time.Hour, time.Minute, 30*day),
		browserAbsolute: set("identity.browser.absolute_ttl", "How long a browser session lives at most, counted from the login.", 8*time.Hour, time.Minute, 90*day),
		idToken:         set("identity.provider.id_token_ttl", "How long an ID token is valid (its exp is its iat plus this).", 10*time.Minute, time.Minute, time.Hour),
		rate: &z0.Setting[int]{Key: "identity.provider.authorize_rate", Default: 120, Min: 1, Max: 100000, Live: true, HighImpact: true,
			Doc: "How many authorization requests (each stores a row of at most 4 KiB until it expires) one address may start within identity.throttle.window."},
	}
}

func (p providerSettings) all() []z0.AnySetting {
	return []z0.AnySetting{p.code, p.request, p.browserIdle, p.browserAbsolute, p.idToken, p.rate, p.revokeClients}
}

// providerRoutes mounts the provider on mux. The state-changing routes sit behind net/http's CrossOriginProtection; every answer carries the
// headers of secure.
func (m *Module) providerRoutes(mux *http.ServeMux) {
	cop := http.NewCrossOriginProtection()
	post := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, secure(cop.Handler(h))) }
	get := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, secure(h)) }
	get("GET "+authorizePath, m.authorize)
	get("GET "+loginPath, m.loginPage)
	post("POST "+loginPath, m.loginSubmit)
	post("POST "+mfaPath, m.mfaSubmit)
	get("GET "+consentPath, m.consentPage)
	post("POST "+consentPath, m.consentSubmit)
	post("POST "+logoutPath, m.logout)
	get("GET "+endSessionPath, m.endSessionGet)
	get("POST "+endSessionPath, m.endSessionPost) // not behind cop: a relying party posts it from its own site
	get("GET "+accountPath, m.accountGet)
	post("POST "+accountRevoke, m.accountRevokeApp)
	post("POST "+accountEnd, m.accountEndSession)
	for pattern, h := range map[string]http.HandlerFunc{tokenPath: m.logged("token", true, m.token), revokePath: m.logged("revoke", false, m.revoke)} { // another origin's script: cors.go
		mux.Handle("POST "+pattern, secure(m.registeredOrigin(cop, h)))
		mux.Handle("OPTIONS "+pattern, secure(preflight("POST", "*")))
	}
	post("POST "+registerPath, m.register)
	post("POST "+introspectPath, m.logged("introspect", false, m.introspect)) // server to server: never in WithCrossOrigin
}

// secure sets what a page of the provider needs: not cached, no referrer (the request id and a code are in addresses), not framed (a consent
// is clickjackable), no script, no inline style, no object.
func secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Cache-Control", "no-store")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.ServeHTTP(w, r)
	})
}

// The pages: html/template escapes every value, there is no script and no external asset. The ids and the words below are a contract (the
// OpenID conformance suite and browser tests find the fields by them): username, password, submit_button, deny_button, "Login Form".
var pages = template.Must(template.New("").Parse(`
{{define "login"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Login Form</title></head><body><h1>Login Form</h1>
{{if .Failed}}<p id="error">The email or the password is wrong.</p>{{end}}
<form method="post" action="/login"><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label>Email <input id="username" name="username" type="email" autocomplete="username" required></label>
<label>Password <input id="password" name="password" type="password" autocomplete="current-password" required></label>
<button id="submit_button" type="submit">Log in</button></form></body></html>{{end}}
{{define "mfa"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Second factor</title></head><body><h1>Second factor</h1>
{{if .Locked}}<p id="locked">Too many codes of your authenticator were wrong. Use a recovery code.</p>{{else if .Failed}}<p id="error">The code is wrong, used or expired. After a while, start again from the application.</p>{{end}}
<form method="post" action="/mfa"><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="challenge" value="{{.Challenge}}">
<label>Code of your authenticator, or a recovery code <input id="code" name="code" type="text" autocomplete="one-time-code" required></label>
<button id="submit_button" type="submit">Continue</button></form></body></html>{{end}}
{{define "consent"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Allow access</title></head><body><h1>Allow access?</h1>
{{if .SelfRegistered}}<p id="client_host">{{if .Host}}The application at <b>{{.Host}}</b>{{else}}An application{{end}} asks to {{.Acts}}.</p>
<p id="self_registered">This application registered itself with this service: nobody has checked who made it.</p>{{if .LocalOnly}}
<p id="local_only">It returns only to an address on this device, so another program on this device could pose as this application.</p>{{end}}
<p id="client_name">It calls itself <i>{{.Client}}</i>.</p>{{else}}<p><b>{{.Client}}</b> asks to {{.Acts}}.</p>{{end}}
<p id="redirect_host">When you decide, you are sent to <code>{{.RedirectHost}}</code>.</p>
<p>It asks for:</p><ul>{{range .Scopes}}<li>{{.}}</li>{{end}}</ul>
<p>For: {{range .Audience}}<code>{{.}}</code> {{end}}</p>
<p id="lifetime">{{.Lifetime}}</p>
<form method="post" action="/consent"><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}">
<button id="submit_button" name="decision" value="approve" type="submit">Allow</button>
<button id="deny_button" name="decision" value="deny" type="submit">Deny</button></form>
<form method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button id="logout_button" type="submit">Sign out</button></form></body></html>{{end}}
{{define "account"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Your account</title></head><body><h1>Your account</h1>
{{if .Notice}}<p id="notice">{{.Notice}}</p>{{end}}
<h2>Connected applications</h2>{{if not .Apps}}<p id="no_apps">No application is connected.</p>{{end}}<ul id="apps">
{{range .Apps}}<li><b>{{.Name}}</b>{{if .Host}} at <code>{{.Host}}</code>{{end}} ({{.Source}}): {{range .Scopes}}{{.}} {{end}}; allowed as {{.ConsentKind}} on {{.GrantedAt.Format "2006-01-02"}}{{if .LastUsedAt}}, last used {{.LastUsedAt.Format "2006-01-02 15:04 MST"}}{{end}}
<form method="post" action="/account/revoke"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button type="submit">Disconnect</button></form></li>
{{end}}</ul>
<h2>Sessions</h2><ul id="sessions">
{{range .Sessions}}<li>{{.Type}} since {{.CreatedAt.Format "2006-01-02 15:04 MST"}}, last used {{.LastUsedAt.Format "2006-01-02 15:04 MST"}}{{if .Current}} <b>(this browser)</b>{{end}}
<form method="post" action="/account/end"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button type="submit">{{if .Current}}Sign out{{else}}End{{end}}</button></form></li>
{{end}}</ul></body></html>{{end}}
{{define "logout"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Sign out</title></head><body><h1>Sign out?</h1>
<p id="question">Do you want to sign out of this browser?</p>{{if .RedirectHost}}<p id="redirect_host">After you sign out, you are sent to <code>{{.RedirectHost}}</code>.</p>{{end}}
<form method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRF}}">{{range $name, $value := .Fields}}<input type="hidden" name="{{$name}}" value="{{$value}}">{{end}}
<button id="submit_button" name="decision" value="yes" type="submit">Sign out</button>
<button id="deny_button" name="decision" value="no" type="submit">Stay signed in</button></form></body></html>{{end}}
{{define "stayed"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Still signed in</title></head><body><h1>Still signed in</h1><p id="message">You are still signed in.</p></body></html>{{end}}
{{define "signedout"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Signed out</title></head><body><h1>Signed out</h1><p id="message">You are signed out of this browser.</p></body></html>{{end}}
{{define "error"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Error</title></head><body><h1>Error</h1><p id="message">{{.}}</p></body></html>{{end}}
`))

// scopeWords says a scope in words where the module knows it; any other scope is shown by its name.
var scopeWords = map[string]string{"openid": "know who you are", "email": "see your email address", "profile": "see your profile", "offline_access": "stay connected when you are away"}

func render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := pages.ExecuteTemplate(w, name, data); err != nil {
		slog.Warn("identity: a page was not written", "page", name, "error", err)
	}
}

// Page is what an application's own handler ([WithPageHandler]) finds with [PageFrom] to write the login page or the consent page. Its
// form posts to /login, /mfa or /consent with the fields request (Request), csrf (CSRF), and username and password, or challenge (Challenge) and code, or decision (approve or deny); the consent page also offers a form that posts csrf to /logout.
// The values are plain text: the handler escapes them (html/template does). Failed says the last login was wrong. Status is the status to
// write: 200, or 401 after a wrong login. Locked, with Failed, says the authenticator of the second factor is locked and only a recovery
// code is taken. The security headers are already set; the handler adds nothing that loosens them.
type Page struct {
	Name             string // "login", "mfa" or "consent"
	Status           int
	Request, CSRF    string
	Failed           bool
	Challenge        string   // mfa: the pending login, posted back to /mfa with code
	Locked           bool     // mfa: ask for a recovery code
	Client, Acts     string   // consent: the name of the client as registered, and what it will be, in words
	Scopes, Audience []string // consent: the scopes in words and the addresses the token is for
	Lifetime         string   // consent: how long the consent and the tokens of it last, in words
	// consent: the host of a client that is an address (a Client ID Metadata Document: its identity, never its name), where the user is sent after the
	// decision (the host of the redirect address, or its scheme for a private-use one), and whether the client registered itself (a registration, a document)
	Host, RedirectHost string
	SelfRegistered     bool
	LocalOnly          bool // consent: every redirect address of the client is on the device of the user (loopback, private-use scheme)
}

type pageKey struct{}

// PageFrom returns the page a request of the provider asks for; ok is false for any other request.
func PageFrom(r *http.Request) (Page, bool) {
	p, ok := r.Context().Value(pageKey{}).(Page)
	return p, ok
}

// WithPageHandler gives the login page and the consent page to an application's own handler, which reads what it shows with [PageFrom]. The
// provider still checks, posts and answers everything else; the error page stays the module's. Without it the module's default pages are
// shown (no script, no external asset). A handler that does not carry the fields above breaks the login of its application, never its security.
func WithPageHandler(h http.Handler) Option { return func(o *options) { o.pages = h } }

// page writes a page: the application's handler when it gave one, the module's template otherwise.
func (m *Module) page(w http.ResponseWriter, r *http.Request, p Page) {
	if m.opt.pages != nil {
		m.opt.pages.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), pageKey{}, p)))
		return
	}
	render(w, p.Status, p.Name, p)
}

// errorPage is shown to the user for what must never be redirected: an unknown client or redirect address, a request that is gone.
func errorPage(w http.ResponseWriter, status int, msg string) { render(w, status, "error", msg) }

// csrf sets a new double-submit token and returns it for the hidden field: the cookie is not sent by another site (SameSite=Strict, the
// __Host- prefix) and the form field must equal it.
func csrf(w http.ResponseWriter) string {
	t, _, err := newToken("")
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: cookieCSRF, Value: t, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 3600})
	return t
}

func csrfOK(r *http.Request) bool {
	ck, err := r.Cookie(cookieCSRF)
	f := r.PostFormValue("csrf")
	return err == nil && len(f) >= bodyLen && subtle.ConstantTimeCompare([]byte(ck.Value), []byte(f)) == 1
}

// kindWords says what a client of this ceiling is.
func kindWords(ceiling string) string {
	if ceiling == string(z0.KindAgent) {
		return "act as an assistant on your behalf"
	}
	return "act on your behalf"
}

func words(scopes []string) []string {
	out := make([]string, len(scopes))
	for i, s := range scopes {
		if w, ok := scopeWords[s]; ok {
			out[i] = w + " (" + s + ")"
		} else {
			out[i] = strings.TrimSpace(s)
		}
	}
	return out
}
