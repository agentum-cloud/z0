// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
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

// providerSettings are the lifetimes of the provider (a longer one keeps a login, a code or a request alive longer), the rate of its
// authorization requests and what a change of password ends.
type providerSettings struct {
	code, request, browserIdle, browserAbsolute, idToken *z0.Setting[time.Duration]
	rate                                                 *z0.Setting[int]
}

// secretOverlap is how long a client's old secret still opens after a regenerate. One package-level setting, as the Fields of
// [OAuthClientSecret] and the module's settings both name it: an app that declares OAuthClientSecret{} itself reads the stored value too.
var secretOverlap = dur("identity.client.secret_overlap", "How long the old secret of a client still opens /token after a person regenerates it, so a deploy can roll the new one out. 0: the old one stops at once.", time.Hour, 0, 30*day)

func newProviderSettings() providerSettings {
	return providerSettings{
		code:            dur("identity.provider.code_ttl", "How long an authorization code can be redeemed.", time.Minute, 10*time.Second, 10*time.Minute),
		request:         dur("identity.provider.request_ttl", "How long the login and the consent of one authorization request may take.", 10*time.Minute, time.Minute, time.Hour),
		browserIdle:     dur("identity.browser.idle_ttl", "How long a browser session lives unused.", 2*time.Hour, time.Minute, 30*day),
		browserAbsolute: dur("identity.browser.absolute_ttl", "How long a browser session lives at most, counted from the login.", 8*time.Hour, time.Minute, 90*day),
		idToken:         dur("identity.provider.id_token_ttl", "How long an ID token is valid (its exp is its iat plus this).", 10*time.Minute, time.Minute, time.Hour),
		rate: num("identity.provider.authorize_rate", "How many authorization requests (each stores a row of at most 4 KiB until it expires) one IP address may start within identity.throttle.window.",
			120, 1, 100000),
	}
}

func (p providerSettings) all() []z0.AnySetting {
	return []z0.AnySetting{p.code, p.request, p.browserIdle, p.browserAbsolute, p.idToken, secretOverlap, p.rate}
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

// The pages: html/template escapes every value, and there is no external asset. The one script is passkeyScript, on the login and the second-step
// pages only, allowed by its hash (pageCSP). The ids and the words below are a contract (the OpenID conformance suite and browser tests find the
// fields by them): username, password, submit_button, deny_button, "Login Form".
var pages = template.Must(template.New("").Funcs(template.FuncMap{"otpauth": otpauthLink}).Parse(`
{{define "login"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Login Form</title></head><body><h1>Login Form</h1>
{{if .Failed}}<p id="error">The sign-in failed: the email or the password is wrong, or the passkey was not accepted. After a password reset or change, sign in with the new password first: your passkey is asked for after it.</p>{{end}}
<form method="post" action="/login"><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label>Email <input id="username" name="username" type="email" autocomplete="username" required></label>
<label>Password <input id="password" name="password" type="password" autocomplete="current-password" required></label>
<button id="submit_button" type="submit">Log in</button></form>
<form id="passkey_form" method="post" action="/login/passkey" data-options="{{.Options}}" hidden><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="credential">
<button id="passkey_button" type="submit">Sign in with a passkey</button></form><p id="passkey_error" hidden>The passkey could not be used. Try again, or sign in with your password.</p>
<script>` + passkeyScript + `</script></body></html>{{end}}
{{define "mfa"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Second factor</title></head><body><h1>Second factor</h1>
{{if .Locked}}<p id="locked">Too many codes of your authenticator were wrong. Use a recovery code.</p>{{else if .Failed}}<p id="error">The code is wrong, used or expired, or the passkey was not accepted. After a while, start again from the application.</p>{{end}}
<form method="post" action="/mfa"><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="challenge" value="{{.Challenge}}">
<label>Code of your authenticator, or a recovery code <input id="code" name="code" type="text" autocomplete="one-time-code" required></label>
<button id="submit_button" type="submit">Continue</button></form>
<form id="passkey_form" method="post" action="/mfa/passkey" data-options="{{.Options}}" hidden><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="challenge" value="{{.Challenge}}"><input type="hidden" name="credential">
<button id="passkey_button" type="submit">Use a passkey</button></form><p id="passkey_error" hidden>The passkey could not be used. Try again, or use a code.</p>
<script>` + passkeyScript + `</script></body></html>{{end}}
{{define "mfa_enrol"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Set up a second factor</title></head><body><h1>Set up a second factor</h1>
<p>This application asks for a second factor. Add this key to an authenticator app on your phone, then type the code the app shows.</p>
{{if .Failed}}<p id="error">The code is wrong, used or expired. Check the key in the app and try the next code.</p>{{end}}
<p>Key: <code id="totp_secret">{{.Secret}}</code></p>
<p><a id="totp_link" href="{{otpauth .URI}}">Open it in an authenticator app on this device</a></p>
<form method="post" action="/mfa/enrol"><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="challenge" value="{{.Challenge}}">
<label>Code of your authenticator <input id="totp_code" name="code" type="text" inputmode="numeric" autocomplete="one-time-code" required></label>
<button id="enrol_button" type="submit">Turn it on and continue</button></form></body></html>{{end}}
{{define "recovery_codes"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Recovery codes</title></head><body><h1>Keep your recovery codes</h1>
<p>Your second factor is on. If you lose your phone, each of these codes lets you sign in once. They are shown now and never again: write them down or save them somewhere safe.</p>
<ul id="recovery_codes">{{range .Codes}}<li><code>{{.}}</code></li>{{end}}</ul>
<form method="get" action="/consent"><input type="hidden" name="request" value="{{.Request}}"><button id="continue_button" type="submit">I have saved them, continue</button></form></body></html>{{end}}
{{define "consent"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Allow access</title></head><body><h1>Allow access?</h1>
{{if .SelfRegistered}}<p id="client_host">{{if .Host}}The application at <b>{{.Host}}</b>{{else}}An application{{end}} asks to {{.Acts}}.</p>
<p id="self_registered">This application registered itself with this service: nobody has checked who made it.</p>{{if .LocalOnly}}
<p id="local_only">It returns only to an address on this device, so another program on this device could pose as this application.</p>{{end}}
<p id="client_name">It calls itself <i>{{.Client}}</i>.</p>{{else}}<p><b>{{.Client}}</b> asks to {{.Acts}}.</p>{{end}}
<p id="redirect_host">When you decide, you are sent to <code>{{.RedirectHost}}</code>.</p>
<p>It asks for:</p><ul>{{range .Scopes}}<li>{{.}}</li>{{end}}</ul>
<p>For: {{range .Audience}}<code>{{.}}</code> {{end}}</p>
<p id="lifetime">{{.Lifetime}}</p>
<form method="post" action="/consent"><input type="hidden" name="request" value="{{.Request}}"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="kind" value="{{.Kind}}">
<button id="submit_button" name="decision" value="approve" type="submit">Allow</button>
<button id="deny_button" name="decision" value="deny" type="submit">Deny</button></form>
<form method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button id="logout_button" type="submit">Sign out</button></form></body></html>{{end}}
{{define "account"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Your account</title></head><body><h1>Your account</h1>
{{if .Notice}}<p id="notice">{{.Notice}}</p>{{end}}
<h2>Connected applications</h2>{{if not .Apps}}<p id="no_apps">No application is connected.</p>{{end}}<ul id="apps">
{{range .Apps}}<li><b>{{.Name}}</b> <code>{{.ClientID}}</code> ({{.Source}}): {{range .Scopes}}{{.}} {{end}}for <code>{{.Resource}}</code>; allowed as {{.ConsentKind}} on {{.GrantedAt.Format "2006-01-02"}}{{if .LastUsedAt}}, last used {{.LastUsedAt.Format "2006-01-02 15:04 MST"}}{{end}}
<form method="post" action="/account/revoke"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button type="submit">Disconnect</button></form></li>
{{end}}</ul>
<h2>Sessions</h2><ul id="sessions">
{{range .Sessions}}<li>{{.Type}} since {{.CreatedAt.Format "2006-01-02 15:04 MST"}}{{if .Current}} <b>(this browser)</b>{{end}}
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

// passkeyScript is the passkey ceremony of the login and the second-step pages: where the browser has WebAuthn it shows the
// form passkey_form, and on its submit posts the form's challenge (the second step's) or nothing to the options of data-options, asks the
// authenticator (navigator.credentials.get: no account named, user verification required, as the options say), writes the
// AuthenticationResponseJSON into the field credential and submits the form, whose request and CSRF token are the page's. A failure shows
// passkey_error. It names no user and reads nothing of the page but the form. No comment: html/template drops them, and the hash is of these
// bytes.
const passkeyScript = `(function(){var f=document.getElementById("passkey_form");if(!f||!window.PublicKeyCredential||!navigator.credentials){return}
var b64=function(b){var s="",a=new Uint8Array(b);for(var i=0;i<a.length;i++){s+=String.fromCharCode(a[i])}return btoa(s).split("+").join("-").split("/").join("_").split("=")[0]};
var bin=function(s){var r=atob(s.split("-").join("+").split("_").join("/")),a=new Uint8Array(r.length);for(var i=0;i<r.length;i++){a[i]=r.charCodeAt(i)}return a};
f.hidden=false;
f.addEventListener("submit",function(e){e.preventDefault();var p=f.elements.namedItem("challenge");
fetch(f.dataset.options,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(p?{challenge:p.value}:{})}).then(function(r){if(!r.ok){throw r.status}return r.json()}).then(function(o){return navigator.credentials.get({publicKey:{challenge:bin(o.challenge),rpId:o.rpId,timeout:o.timeout,userVerification:o.userVerification,allowCredentials:[]}})}).then(function(c){var a=c.response;f.elements.namedItem("credential").value=JSON.stringify({id:c.id,rawId:b64(c.rawId),type:c.type,response:{clientDataJSON:b64(a.clientDataJSON),authenticatorData:b64(a.authenticatorData),signature:b64(a.signature),userHandle:a.userHandle?b64(a.userHandle):""}});f.submit()}).catch(function(){document.getElementById("passkey_error").hidden=false})})})();` // #nosec G101 -- a browser script, no credential

// pageCSP is the policy of the login and the second-step pages: secure's, with passkeyScript allowed by its SHA-256 (no other script, inline or
// not, runs) and the fetch of its options from the page's own origin.
var pageCSP = func() string {
	h := sha256.Sum256([]byte(passkeyScript))
	return "default-src 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'; connect-src 'self'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'"
}()

// otpauthLink lets the page link to the otpauth address of an authenticator app (html/template refuses every scheme but http, https and mailto);
// anything that is not one becomes a dead link.
func otpauthLink(s string) template.URL {
	if !strings.HasPrefix(s, "otpauth://totp/") {
		return "#"
	}
	return template.URL(s) // #nosec G203 -- an otpauth address the module made, and only that scheme
}

// scopeWords says a scope in words where the module knows it; any other scope is shown by its name.
var scopeWords = map[string]string{"openid": "know who you are", "email": "see your email address", "offline_access": "stay connected when you are away"}

func render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := pages.ExecuteTemplate(w, name, data); err != nil {
		slog.Warn("identity: a page was not written", "page", name, "error", err)
	}
}

// Page is what an application's own handler ([WithPageHandler]) finds with [PageFrom] to write the login page, the second-step page, the
// enrolment page or the consent page. Its form posts to /login, /mfa, /mfa/enrol or /consent with the fields request (Request), csrf (CSRF),
// and username and password, or challenge (Challenge) and code, or decision (approve or deny), and for the consent page kind (Kind, required: when the field is missing or the kind of the
// consent has changed since the page was shown, the page is shown again and nothing is written); the consent page also offers a form that posts csrf to /logout.
// The values are plain text: the handler escapes them (html/template does). Failed says the last login was wrong. Status is the status to
// write: 200, or 401 after a wrong login. Locked, with Failed, says the authenticator of the second factor is locked and only a recovery
// code is taken. The security headers are already set; the handler adds nothing that loosens them.
//
// The pages "login" and "mfa" also sign in with a passkey (WebAuthn Level 3): a script asks Options for the options (POST, JSON: {} on the login
// page, {"challenge": Challenge} on the second-step page), runs navigator.credentials.get with them and posts the AuthenticationResponseJSON as the
// field credential, with request and csrf (and challenge on the second-step page), to /login/passkey or /mfa/passkey. The module's pages run its own
// script, which their Content-Security-Policy allows by its hash and nothing else; a handler that writes these pages runs its own ceremony and sets
// the policy its script needs.
//
// The page "mfa_enrol" is shown to a person the rules of the application ask a second factor of and who has none. The module's page shows the
// secret as letters (the id totp_secret), a link that an authenticator app on the same device opens (totp_link; URI is its otpauth address) and a
// field of the first code (totp_code, name code) with the button enrol_button. It draws no QR code: an application that wants one writes this
// page itself and draws URI with any library; the form still posts request, csrf, challenge and code to /mfa/enrol.
//
// The page "recovery_codes" is the answer of the first right code of that form: the person's session is made, and Codes are the recovery codes,
// shown now and never again (the module's page lists them in the element recovery_codes, and its form, a GET with the field request, goes on to /consent). A
// handler that writes it shows the codes and goes on to /consent?request=<Request>; one that does not leaves the person with codes they never saw.
type Page struct {
	Name             string   // "login", "mfa", "mfa_enrol", "recovery_codes" or "consent"
	Codes            []string // recovery_codes: the recovery codes, shown once
	Status           int
	Request, CSRF    string
	Failed           bool
	Challenge        string   // mfa, mfa_enrol: the pending login, posted back with code (to /mfa, to /mfa/enrol) or credential (to /mfa/passkey)
	Options          string   // login, mfa: the address ({Prefix}/login/passkey/options) a passkey ceremony asks its options of, with the body {} or {"challenge"}
	Secret, URI      string   // mfa_enrol: the new authenticator's secret in letters (base32), and its otpauth address
	Locked           bool     // mfa: ask for a recovery code
	Client, Acts     string   // consent: the name of the client as registered, and what it will be, in words
	Scopes, Audience []string // consent: the scopes in words and the addresses the token is for
	Lifetime         string   // consent: how long the consent and the tokens of it last, in words
	Kind             string   // consent: the kind the page shows the consent at, posted back as the field kind (a form without it, or with another, shows the page again)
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

// WithPageHandler gives the login page, the second-step page, the enrolment page (mfa_enrol) and the consent page to an application's own handler, which reads what it shows with [PageFrom]. The
// provider still checks, posts and answers everything else; the error page stays the module's. Without it the module's default pages are
// shown (no script, no external asset). A handler that does not carry the fields above breaks the login of its application, never its security.
func WithPageHandler(h http.Handler) Option { return func(o *options) { o.pages = h } }

// page writes a page: the application's handler when it gave one, the module's template otherwise. The login and the second-step pages carry the
// address of a passkey's options (Options) and the policy that lets passkeyScript run (pageCSP).
func (m *Identity) page(w http.ResponseWriter, r *http.Request, p Page) {
	if p.Name == "login" || p.Name == "mfa" {
		p.Options = m.cfg.Prefix + "/login/passkey/options"
		w.Header().Set("Content-Security-Policy", pageCSP)
	}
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
	t, _ := newToken("")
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
