// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed" // pages.html, pages.css, account.js
	"encoding/base64"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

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
var secretOverlap = dur("identity.client.secret_overlap", "After somebody makes a new secret for an application, how long the old one still works, so that the application can take the new one without a stop. 0: the old one stops at once, which is right when it has leaked.", time.Hour, 0, 30*day)

func newProviderSettings() providerSettings {
	return providerSettings{
		code: dur("identity.provider.code_ttl", "When a person signs in to another application through this one, how long the last step between the two may take. The applications do it by themselves, in seconds: raise it only when a slow one fails there. Longer: a stolen step can be used for longer.", time.Minute, 10*time.Second, 10*time.Minute),
		// (the bound of an hour is what deadMarks keeps a client's mark beyond)
		request:         dur("identity.provider.request_ttl", "When another application sends a person here to sign in, how long they have to sign in and agree before they go back to that application and start again.", 10*time.Minute, time.Minute, time.Hour),
		browserIdle:     dur("identity.browser.idle_ttl", "How long a person can leave the pages of this app alone before they have to sign in again. Longer is more comfortable; a computer left alone stays signed in for longer.", 2*time.Hour, time.Minute, 30*day),
		browserAbsolute: dur("identity.browser.absolute_ttl", "The longest a person stays signed in to the pages of this app, even while they work; then they sign in again. Longer: a stolen sign-in can be used for longer.", 8*time.Hour, time.Minute, 90*day),
		idToken:         dur("identity.provider.id_token_ttl", "How long the statement that tells another application who signed in is valid. The application reads it at the sign-in, so a short time is enough. Longer: a stolen one can be used for longer.", 10*time.Minute, time.Minute, time.Hour),
		rate: num("identity.provider.authorize_rate", "How many sign-ins from other applications one network address may start within the counting period before it has to wait. Lower can stop an office whose people share one address. Higher: a stranger can make the server keep more sign-ins that nobody finishes.",
			120, 1, 100000),
	}
}

func (p providerSettings) all() []z0.AnySetting {
	return []z0.AnySetting{p.code, p.request, p.browserIdle, p.browserAbsolute, p.idToken, secretOverlap, p.rate}
}

// secure sets what a page of the provider needs: not cached, no referrer (the request id and a code are in addresses), not framed (a consent
// is clickjackable), no script, no style but the module's own, no object.
func secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Cache-Control", "no-store")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Content-Security-Policy", baseCSP)
		h.ServeHTTP(w, r)
	})
}

//go:embed pages.html
var pagesHTML string

//go:embed pages.css
var pagesCSS string

//go:embed account.js
var accountJS string

// blockComment is a comment of the stylesheet or of the script, which html/template drops from a page.
var blockComment = regexp.MustCompile(`(?s)/\*.*?\*/\s*`)

// pageStyle is the stylesheet every page carries in its head: pages.css without its comments, which html/template would drop, so that the hash of
// baseCSP is of the bytes the browser reads. It is in the page and not at an address of its own: the module serves no file.
var pageStyle = strings.TrimSpace(blockComment.ReplaceAllString(pagesCSS, ""))

// accountScript is the script of the pages of the account and of the page of the recovery codes (account.js, without its comments): the ceremony that makes a
// passkey, the button that copies the codes, a second press that sends nothing, and what the password manager is told of the passkeys that still sign
// in. Each page works without it but for the ceremony and the copy, whose buttons it shows.
var accountScript = bytesScript + strings.TrimSpace(blockComment.ReplaceAllString(accountJS, ""))

// bytesScript is what both scripts begin with: b64 writes the bytes of a credential in base64url and bin reads them, as the JSON forms of WebAuthn have
// them. The browser's own (parseCreationOptionsFromJSON, toJSON) came years after WebAuthn, and a password manager may hand over a credential with
// no toJSON: with these a browser that signs in with a passkey makes one too.
const bytesScript = `const b64=function(b){var s="",a=new Uint8Array(b);for(var i=0;i<a.length;i++){s+=String.fromCharCode(a[i])}return btoa(s).split("+").join("-").split("/").join("_").split("=")[0]};
const bin=function(s){var r=atob(s.split("-").join("+").split("_").join("/")),a=new Uint8Array(r.length);for(var i=0;i<r.length;i++){a[i]=r.charCodeAt(i)}return a};
`

// The pages (pages.html). app, home and signin are the module's, given by [Identity.templates]: what the application is called, the first page of the
// app's pages and the login that leads there, "" for the last two in an application with no pages of its own ([Identity.Session]).
var pages = template.Must(template.New("").Funcs(template.FuncMap{"otpauth": otpauthLink, "qr": qrPicture, "app": noWord, "home": noWord, "signin": noWord}).
	Parse(strings.NewReplacer("/*style*/", pageStyle, "/*script*/", passkeyScript, "/*account*/", accountScript).Replace(pagesHTML)))

func noWord() string { return "" }

// templates are the pages with the words of the module m.
func (m *Identity) templates() *template.Template {
	ifPaged := func(to func() string) func() string {
		return func() string {
			if m.paged.Load() {
				return to()
			}
			return ""
		}
	}
	return template.Must(pages.Clone()).Funcs(template.FuncMap{
		"app":    func() string { return m.appName() },
		"home":   ifPaged(func() string { return m.land("") }),
		"signin": ifPaged(func() string { return loginReturningTo(m.land("")) }),
	})
}

// appName is what the pages call the application: the name [WithAppName] gives, else the host a person signs in at.
func (m *Identity) appName() string {
	if m.opt.appName != "" {
		return m.opt.appName
	}
	return m.totpIssuer()
}

// passkeyScript is the script of the login, the second-step pages and the forms of a new password. It shows the button that shows the password (a field that is shown is a
// password field again when the form is sent), and runs the passkey ceremony: where the browser has WebAuthn it shows the
// form passkey_form, and on its submit posts the form's challenge (the second step's) or nothing to the options of data-options, asks the
// authenticator (navigator.credentials.get: no account named, user verification required, as the options say), writes the
// AuthenticationResponseJSON into the field credential and submits the form, whose request and CSRF token are the page's. A failure shows
// passkey_error, whose words are the page's and the same whatever failed: the login's for everybody, the second step's by what that page says already that
// the person has. Where the browser can look on this device alone (getClientCapabilities, immediateGet; one that cannot say it cannot), the form asks
// for that (uiMode "immediate"): with no passkey here it fails at once and opens nothing, and only then is there the button passkey_other, which opens the
// browser's dialog, for a phone or a security key. The two use one challenge, for as long as it has two minutes left, the time to take out a phone, so the second press takes no row and none of
// what the throttle lets an address ask; and a press while another is answered does nothing. It asks for nothing until the button is pressed: a passkey offered in the field of the address (mediation "conditional") needs its options at
// every load of the login, each a row and one of the few an address may ask for in the time of the throttle, so an office behind one address would run out
// of them by opening the page. It names no user and reads nothing of the page but its forms. No comment: html/template drops them, and the hash is of these
// bytes.
const passkeyScript = bytesScript + `(function(){var w=document.getElementById("password"),s=document.getElementById("show_password");if(!w||!s){return}
s.hidden=false;s.addEventListener("click",function(){var hidden=w.type==="password";w.type=hidden?"text":"password";s.textContent=hidden?"Hide":"Show";s.setAttribute("aria-label",hidden?"Hide password":"Show password")});
w.form.addEventListener("submit",function(){w.type="password"})})();
(function(){var f=document.getElementById("passkey_form");if(!f||!window.PublicKeyCredential||!navigator.credentials){return}
const no=document.getElementById("passkey_error"),other=document.getElementById("passkey_other");var busy=false,kept=null;
const options=function(){if(kept&&kept.until-Date.now()>120000){return kept}
var p=f.elements.namedItem("challenge"),t=Date.now();return fetch(f.dataset.options,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(p?{challenge:p.value}:{})}).then(function(r){if(!r.ok){throw r.status}return r.json()}).then(function(o){o.until=t+o.timeout;kept=o;return o})};
const here=function(){return Promise.resolve().then(function(){return PublicKeyCredential.getClientCapabilities()}).then(function(c){return c.immediateGet===true}).catch(function(){return false})};
const ask=function(where){if(busy){return}busy=true;no.hidden=true;
Promise.all([where(),options()]).then(function(a){var o=a[1],q={publicKey:{challenge:bin(o.challenge),rpId:o.rpId,timeout:o.until-Date.now(),userVerification:o.userVerification,allowCredentials:[]}};if(!a[0]){return navigator.credentials.get(q)}
q.uiMode="immediate";return navigator.credentials.get(q).catch(function(e){other.hidden=e.name!=="NotAllowedError";throw e})}).then(function(c){var a=c.response;f.elements.namedItem("credential").value=JSON.stringify({id:c.id,rawId:b64(c.rawId),type:c.type,response:{clientDataJSON:b64(a.clientDataJSON),authenticatorData:b64(a.authenticatorData),signature:b64(a.signature),userHandle:a.userHandle?b64(a.userHandle):""}});kept=null;f.submit()}).catch(function(){no.hidden=false}).then(function(){busy=false})};
f.hidden=false;f.addEventListener("submit",function(e){e.preventDefault();ask(here)});
other.addEventListener("click",function(){ask(function(){return false})})})();` // #nosec G101 -- a browser script, no credential

// hashSource is the CSP source of an inline script or style of these bytes.
func hashSource(s string) string {
	h := sha256.Sum256([]byte(s))
	return "'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
}

// baseCSP is the policy of every page: no script, no request, and no style but pageStyle, by its hash, and a stylesheet of the page's own origin (for the
// pages an application writes itself, [WithPageHandler]). pageCSP is the policy of the login and the second-step pages: the same, with passkeyScript
// allowed by its hash (no other script, inline or not, runs) and the fetch of its options from the page's own origin. accountCSP is the same for the pages
// that carry accountScript.
var (
	baseCSP    = "default-src 'none'; style-src 'self' " + hashSource(pageStyle) + "; base-uri 'none'; frame-ancestors 'none'"
	pageCSP    = scriptCSP(passkeyScript)
	accountCSP = scriptCSP(accountScript)
)

func scriptCSP(script string) string {
	return "default-src 'none'; script-src " + hashSource(script) + "; connect-src 'self'; style-src 'self' " + hashSource(pageStyle) + "; base-uri 'none'; frame-ancestors 'none'"
}

// otpauthLink lets the page link to the otpauth address of an authenticator app (html/template refuses every scheme but http, https and mailto);
// anything that is not one becomes a dead link.
func otpauthLink(s string) template.URL {
	if !strings.HasPrefix(s, "otpauth://totp/") {
		return "#"
	}
	return template.URL(s) // #nosec G203 -- an otpauth address the module made, and only that scheme
}

func (m *Identity) render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := m.tmpl.ExecuteTemplate(w, name, data); err != nil {
		slog.Warn("identity: a page was not written", "page", name, "error", err)
	}
}

// Page is what an application's own handler ([WithPageHandler]) finds with [PageFrom] to write the login page, the second-step page, the
// enrolment page or the consent page. Its form posts to /login, /mfa, /mfa/enrol or /consent with the fields request (Request), csrf (CSRF),
// and username and password, or challenge (Challenge) and code, or decision (approve or deny), and for the consent page kind (Kind, required: when the field is missing or the kind of the
// consent has changed since the page was shown, the page is shown again and nothing is written) and mark (Mark, required for both decisions, bound to the request, session and client); the consent page also offers a form that posts csrf to /logout.
// The values are plain text: the handler escapes them (html/template does). Failed says the last login was wrong. Status is the status to
// write: 200, or 401 after a wrong login. Locked, with Failed, says the authenticator of the second factor is locked and only a recovery
// code is taken. The security headers are already set; the handler adds nothing that loosens them.
//
// Request is posted back as it is: the id of an authorization request, or, for a login begun by a page of the application ([Identity.Session]), the
// address of that page.
//
// The pages "login" and "mfa" also sign in with a passkey (WebAuthn Level 3): a script asks Options for the options (POST, JSON: {} on the login
// page, {"challenge": Challenge} on the second-step page), runs navigator.credentials.get with them and posts the AuthenticationResponseJSON as the
// field credential, with request and csrf (and challenge on the second-step page), to /login/passkey or /mfa/passkey. Options is "" where the origin of the
// pages is none that makes and takes passkeys ([WithPasskeys]): offer none then. The module's pages run its own
// script, which their Content-Security-Policy allows by its hash and nothing else; a handler that writes these pages runs its own ceremony and sets
// the policy its script needs.
//
// The page "mfa_enrol" is shown to a person the rules of the application ask a second factor of and who has none, and to one who asked to set one up.
// The module's page shows the QR code of the secret (the id totp_qr, drawn in the page: nothing of it leaves the server), the secret as letters
// (totp_secret), a link that an authenticator app on the same device opens (totp_link; URI is its otpauth address, and what the QR code holds) and a
// field of the first code (totp_code, name code) with the button enrol_button. A handler that writes this page draws URI itself; its form posts
// request, csrf, challenge and code to /mfa/enrol.
//
// The pages of a forgotten password (/forgot?request=<Request>, the way to it from a login page), of an account to make (SignUp), of an invitation and of the account, with its passkeys and
// the button that makes new recovery codes, are the module's own always. They send the person to the login, whose Notice says what was done or asked.
//
// The page "recovery_codes" is the answer of the first right code of that form (the person's session is made), of a passkey made on the page of the account by
// a person who has no recovery code left, and of the button of the account that makes new ones (Renewed: the codes of before are void). Codes are the recovery codes, shown now and never again (the module's page lists them in the element
// recovery_codes, copies them with a button of its script, and its form, a GET with the field request, goes on to /consent, which leads to the account too). A
// handler that writes it shows the codes and goes on to /consent?request=<Request>; one that does not leaves the person with codes they never saw.
type Page struct {
	Name             string   // "login", "mfa", "mfa_enrol", "recovery_codes" or "consent"
	Codes            []string // recovery_codes: the recovery codes, shown once
	Renewed          bool     // recovery_codes: they take the place of the ones the person had, which are void
	Status           int
	Request, CSRF    string
	Failed           bool
	Username         string // login, with Failed or Notice: the address the person typed, to show again
	NoFactor         bool   // login: what the person asked for needs a second factor and they have none; a form that posts request and csrf alone to /mfa/enrol sets one up
	Notice           string // consent: review a changed request or session. On login: what the person has just done (accepted an invitation, set a new password), in words, "" for nothing
	NoticeLine       string // login, with Notice: what else there is to say, for those it is about: a line that opens NoticeMore, "" for nothing
	NoticeMore       string
	SignUp           string // login: the address of the page where a visitor makes an account, "" where the client they come through is not open ([WithPagesClient])
	Code             string // mfa, mfa_enrol, with Failed: the code the person typed, to be mended
	Authenticator    bool   // mfa: the person has an authenticator, a passkey (Passkey), recovery codes (CodesLeft): what there is to ask for
	Passkey          bool
	CodesLeft        int
	Owner            bool     // mfa: the person is an owner of the application, whom nobody but another owner can help
	OldLogin         bool     // login, with NoFactor: the sign-in is too old to set one up; the person signs in again first, and the form of NoFactor is not offered
	Challenge        string   // mfa, mfa_enrol: the pending login, posted back with code (to /mfa, to /mfa/enrol) or credential (to /mfa/passkey)
	Options          string   // login, mfa: the address ({Prefix}/login/passkey/options) a passkey ceremony asks its options of, with the body {} or {"challenge"}; "" where these pages offer no passkey
	Secret, URI      string   // mfa_enrol: the new authenticator's secret in letters (base32), and its otpauth address
	Locked           bool     // mfa: ask for a recovery code
	Email            string   // consent: the signed-in account from the browser session
	Client, Acts     string   // consent: the name of the client as registered, and what it will be, in words
	Held, Adding     string   // consent at this audience, and the additional scopes
	Scopes, Audience []string // consent: what the scopes let, in words, and the addresses the token is for
	Names            []string // consent: the exact scopes behind each of Scopes, in the same order. The module's page has them folded away
	Limit            string   // consent: that what it saves waits for a person who puts it in force, in words; "" where that is not so
	Reaches          bool     // consent: a scope of the application is among them, which lets the client at what the person can reach, what others made too
	Lifetime         string   // consent: how long the consent and the tokens of it last, in words
	Kind             string   // consent: the kind the page shows the consent at, posted back as the field kind (a form without it, or with another, shows the page again)
	Mark             string   // consent: opaque value to post unchanged as mark with either decision. A stale or missing value shows the page again
	// consent: the host of a client that is an address (a Client ID Metadata Document: its identity, never its name), where the user is sent after the
	// decision (the host of the redirect address, or its scheme for a private-use one), and whether the client registered itself (a registration, a document) or was made
	// through the API by somebody who is no owner of the application
	Host, RedirectHost string
	SelfRegistered     bool
	Unendorsed         bool // API registration without current owner endorsement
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
// shown (no external asset). A handler that does not carry the fields above breaks the login of its application, never its security.
func WithPageHandler(h http.Handler) Option { return func(o *options) { o.pages = h } }

// WithAppName sets what the pages of the provider call the application, at their top and in the title of the tab. Without it, the host of
// Config.Issuer.
func WithAppName(name string) Option { return func(o *options) { o.appName = name } }

// page writes a page: the application's handler when it gave one, the module's template otherwise. The login and the second-step pages carry the
// address of a passkey's options (Options) and the policy that lets passkeyScript run (pageCSP), the page of the recovery codes that of accountScript.
func (m *Identity) page(w http.ResponseWriter, r *http.Request, p Page) {
	switch p.Name {
	case "login", "mfa":
		if p.Name == "mfa" {
			m.askedOf(r.Context(), &p)
		} else {
			p.SignUp = m.signUpAt(r.Context(), p.Request)
		}
		if m.passkeysHere() && (p.Name == "login" || p.Passkey) {
			p.Options = m.cfg.Prefix + "/login/passkey/options"
		}
		w.Header().Set("Content-Security-Policy", pageCSP)
	case "recovery_codes":
		w.Header().Set("Content-Security-Policy", accountCSP)
	}
	if m.opt.pages != nil {
		m.opt.pages.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), pageKey{}, p)))
		return
	}
	m.render(w, p.Status, p.Name, p)
}

// ownerIs is true of an owner of the application, whose id follows it, and a bracket.
const ownerIs = `EXISTS (SELECT 1 FROM (SELECT ids FROM "z0_owner" ORDER BY "at" DESC, id DESC LIMIT 1) o, json_array_elements_text(o.ids::json) i(id) WHERE i.id = `

// askedOf fills in what the person of the second step p has to answer it with. Who has the challenge has passed the first factor, so this tells a stranger
// nothing; of a challenge that is gone the page speaks as if they had everything.
func (m *Identity) askedOf(ctx context.Context, p *Page) {
	err := m.pool.QueryRow(ctx, `SELECT identity.totp_on(u.id), EXISTS (SELECT 1 FROM passkeys k WHERE k.user_id = u.id AND k.deleted_at IS NULL), coalesce(u.recovery_codes_left, 0),
			`+ownerIs+`u.id::text)
		FROM token t JOIN users u ON u.id = t.actor_id WHERE t.digest = $1 AND t.kind = 'mfa'`, z0.DigestOf(p.Challenge)).Scan(&p.Authenticator, &p.Passkey, &p.CodesLeft, &p.Owner)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("identity: the page of the second step does not know what the person has", "error", err)
		}
		p.Authenticator, p.Passkey, p.CodesLeft = true, true, recoveryCodes
	}
}

// errorPage is shown to the user for what must never be redirected: an unknown client or redirect address, a request that is gone.
func (m *Identity) errorPage(w http.ResponseWriter, status int, msg string) {
	m.errorPageOf(w, status, msg, "")
}

// errorText is what the error page shows: the words, and the address of the login that returns to the page asked, "" when none is known.
type errorText struct{ Message, Login string }

// errorPageOf is errorPage for a form whose field request is known: a login begun by a page of the application keeps, in its link, the address that page asked.
func (m *Identity) errorPageOf(w http.ResponseWriter, status int, msg, request string) {
	to := ""
	if m.isReturn(request) {
		to = loginReturningTo(m.land(request))
	}
	m.render(w, status, "error", errorText{msg, to})
}

// csrf returns the double-submit token for the hidden field and gives it to the browser: a form of another site does not send the cookie (SameSite=Lax, the
// __Host- prefix) and the form field must equal it. Not Strict: a login opened by a link of another site or a mail would come without the cookie, get a new
// one, and break the form of the login already open. A browser that has a token of the right shape keeps it, with a new Max-Age, so that a second page
// of the login leaves the form of the first good; any other gets a new one.
func csrf(w http.ResponseWriter, r *http.Request) string {
	t, _ := newToken("")
	if ck, err := r.Cookie(cookieCSRF); err == nil && shaped(ck.Value, "") {
		t = ck.Value
	}
	http.SetCookie(w, &http.Cookie{Name: cookieCSRF, Value: t, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 3600})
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
