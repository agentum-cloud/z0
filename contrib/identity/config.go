// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/agentum-cloud/z0"
)

// Config is what [New] needs. The zero value is not valid: Prefix is required, and so is Resource or Tokens.
type Config struct {
	// Prefix is where the routes are mounted, such as "/auth": it starts with "/", does not end with one and is clean.
	Prefix string
	// Resource is the public address of the service, as given to z0.WithAuth (such as https://api.example.com, no trailing slash). The
	// tokens the module issues name it, and Resource + "/mcp", in their audience; [Identity.Issuer] is Resource + Prefix. Required.
	Resource string
	// SignupOpen lets anyone sign up. Off (the default), POST /signup answers 404. It is the default of the setting identity.signup.open. Only for
	// a module without the provider: with Issuer the mode of each client decides (the signup of its record), and [New] refuses SignupOpen together
	// with Issuer.
	SignupOpen bool
	// AllowUnverifiedLogin (the default of the setting identity.login.allow_unverified) lets a user whose email is not verified log in. Off (the default): such a login answers the same 401 as a
	// wrong password, after the same throttle count and hash. Turn it on only when nothing trusts the email of a user: with SignupOpen,
	// anyone can sign up with another person's address and a password of their own (an account pre-hijack), and an unverified
	// login would hand them a token for an account that carries the victim's address.
	AllowUnverifiedLogin bool
	// TrustedProxies are the networks of your reverse proxies. Only a request that arrives from one of them has its
	// X-Forwarded-For read, from the right, up to the first address that is not one of them. Empty: RemoteAddr only.
	TrustedProxies []netip.Prefix
	// Issuer turns the provider on: the address of this authorization server (RFC 8414), an https URL with no query, fragment or trailing
	// slash, a path allowed (https://id.example.com, https://example.com/auth; http only for localhost). With it the module keeps signing keys,
	// serves /.well-known/jwks.json and the RFC 8414 document; their private keys are a Secret field sealed by core, so the app needs its key
	// encryption key (z0.WithKeyEncryptionKey) and refuses to start without one. Empty (the default): none of that, and [Identity.Issuer] is
	// Resource + Prefix.
	Issuer string
}

// The purposes of a [Message] that carries a code, which the text ([Identity.MailText]) says how to use: PurposeVerify proves the address of a new user, PurposeReset sets
// a new password for a forgotten one, PurposeChange proves the new address a user asked to change to (POST /otp/verify takes each by the same
// word), and PurposeInvite is the token of an invitation (POST /invitations/accept). The text of a reset also says: your passkeys,
// your authenticator and your recovery codes stay, and one of them is asked for after the new password; whoever fears that somebody else was in the account deletes
// any passkey they do not know and makes new recovery codes.
const (
	PurposeVerify = "verify"
	PurposeReset  = "reset"
	PurposeChange = "change"
	PurposeInvite = "invite"
)

// The purposes of a [Message] that is a notice and carries no code: PurposeAccountExists tells the owner of an address that someone signed up with
// it, PurposePasswordChanged and PurposeEmailChanged tell the user (the second one goes to the OLD address) that the change happened,
// PurposeAuthenticatorLocked that too many codes of their authenticator were wrong and only a recovery code is taken now, PurposeFactorAdded and
// PurposeFactorRemoved that a second factor was turned on or removed, PurposeFactorReset that an administrator removed every one,
// PurposeRecoveryCodeUsed that one of their recovery codes was spent (NIST SP 800-63B-4 4.1.2.1, 4.2), PurposeRecoveryCodesMade that a person who had none left got a set
// of them, and PurposeRecoveryCodesRenewed that a set took the place of another, whoever drew it (never the codes), PurposeLoginLinked that a sign-in at
// another provider was linked to the account (ASVS V6.3.7). The text of PurposePasswordChanged says of the passkeys what a reset's does.
const (
	PurposeAccountExists        = "account_exists"
	PurposePasswordChanged      = "password_changed"
	PurposeEmailChanged         = "email_changed"
	PurposeAuthenticatorLocked  = "authenticator_locked"
	PurposeFactorAdded          = "factor_added"
	PurposeFactorRemoved        = "factor_removed"
	PurposeFactorReset          = "factor_reset"
	PurposeRecoveryCodeUsed     = "recovery_code_used"
	PurposeRecoveryCodesMade    = "recovery_codes_made"
	PurposeRecoveryCodesRenewed = "recovery_codes_renewed"
	PurposeLoginLinked          = "login_linked"
)

// Message is what identity's handler writes as a record of the resource mail (contrib/mail) after the commit of what it is about, when the app lists
// that plugin and it is on: for To, a Purpose and, for a verify, a reset or a change, a Code of identity.otp.digits digits (8) valid for ExpiresIn,
// in the Locale the request asked for (the Accept-Language it carried, cut to 100 bytes, "" when none). The write is asynchronous and
// its result changes no answer (it must not tell whether the address exists). With no mail plugin nothing is sent. The rows of the app
// admit the create: $request.handler = identity on mail (docs/identity.md). Never log or store the Code.
type Message struct {
	To        string
	Purpose   string
	Code      string
	ExpiresIn time.Duration
	Locale    string
}

func (c Config) check() error {
	var errs []error
	if c.Prefix == "" || c.Prefix[0] != '/' || strings.HasSuffix(c.Prefix, "/") || path.Clean(c.Prefix) != c.Prefix || strings.ContainsAny(c.Prefix, "?#%{}") {
		errs = append(errs, errors.New("identity: Config.Prefix must start with / , not end with one, be clean and hold no ? # % { or }, such as /auth"))
	}
	if c.Resource == "" || strings.HasSuffix(c.Resource, "/") || !strings.HasPrefix(c.Resource, "http") {
		errs = append(errs, errors.New("identity: Config.Resource is required: an http(s) address with no trailing slash"))
	}
	if c.Issuer != "" {
		if err := checkIssuer(c.Issuer); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// An Option changes how the module issues tokens.
type Option func(*options)

type options struct {
	scopes                 []string
	scopesGiven            bool // WithScopes was given, with no name too: bind takes none of the application's
	access, idle, absolute time.Duration
	grace                  time.Duration
	maxKey                 time.Duration
	algs                   []string
	jwksAge, retiredWindow time.Duration
	pages                  http.Handler
	prefix, appName        string // the prefix of the application's pages, and what the module's pages call the application ("": the host)
	ownClient              bool
	pagesClient            string   // the client_id of the client whose mode says whether a visitor of the pages may sign up ("": none does)
	rpID                   string   // the RP ID of the passkeys ("": the host of Issuer, else of Resource)
	origins                []string // the origins whose passkey ceremonies are taken (nil: the origin of Issuer, else of Resource)
	related                []string // those of origins that are not on the RP ID (WebAuthn Level 3 §5.11), which the RP ID's domain has to name too
}

// WithPasskeys sets the relying party of the passkeys (W3C WebAuthn Level 3): rpID, the RP ID a passkey is bound to (a host, such as
// example.com), and origins, the origins of the pages that call navigator.credentials (such as https://app.example.com), each https (http for
// localhost only), as a browser writes it (§5.1.4.1, §13.4.9). Without it the RP ID is the host of Config.Issuer (else of Config.Resource)
// and the one origin is that address's: a single-origin app needs no option.
//
// An origin on rpID or a host below it needs no more. Any other is of another site, https alone, and its passkeys work where the domain rpID says so
// (§5.11): the application answers GET /.well-known/webauthn with these origins, and browsers read it at https://<rpID>. At most five sites, counted
// by the name before the public suffix. So an application moves to another address and keeps its passkeys:
//
//	identity.WithPasskeys("old.example.app", "https://new.example.com", "https://old.example.app")
//
// Name only what is yours: whoever can put a page or a script at an origin named here can sign in as any person who uses a passkey on it, and what
// they do then stays when the name goes. The domain of the RP ID is needed for as long as its passkeys are (docs/identity.md, "An application that moves to
// another address"). A passkey works only at the RP ID it was made for: changing rpID leaves every one made before unusable, and people get in with
// their password and a recovery code.
//
// Law: Passkey.named_only
// The control, an origin that is read from a request: Passkey.request_origin_admits_any.
func WithPasskeys(rpID string, origins ...string) Option {
	return func(o *options) { o.rpID, o.origins = rpID, append([]string(nil), origins...) }
}

// maxRelated is how many sites besides the RP ID's the passkeys may be of: a browser reads five at the least (WebAuthn Level 3 §5.11.1), and what it does
// with a sixth is its own matter.
const maxRelated = 5

// passkeyParty checks the relying party of the passkeys against the address the module serves (from: Issuer, else Resource) and fills the
// defaults: the RP ID is a host with no port, every origin is one as a browser writes it ([webOrigin]: a browser's is compared whole), https (http for
// localhost), and one whose host is neither the RP ID nor below it is https on a name that has an owner (no address, no public suffix).
func (o *options) passkeyParty(from string) error {
	own := webOrigin(from)
	u, err := url.Parse(own)
	if err != nil {
		return err
	}
	if o.rpID == "" {
		o.rpID = u.Hostname()
	}
	if len(o.origins) == 0 {
		o.origins = []string{own}
	}
	if o.rpID == "" || strings.ContainsAny(o.rpID, "/:@?#% ") || o.rpID != strings.ToLower(o.rpID) {
		return errors.New("identity: WithPasskeys: the RP ID is a host in lower case with no scheme, port or path, such as example.com")
	}
	sites := map[string]bool{}
	o.related = nil
	for _, s := range o.origins {
		ou, err := url.Parse(s)
		if err != nil || webOrigin(s) != s || strings.Contains(s, "*") || strings.HasSuffix(ou.Hostname(), ".") || !browserPort(ou.Port()) {
			return fmt.Errorf("identity: WithPasskeys: %q is not an origin as a browser writes it: https, the host in lower case and in ASCII, a port that is not 443, and no more, such as https://example.com", s)
		}
		host := ou.Hostname()
		if host == o.rpID || strings.HasSuffix(host, "."+o.rpID) {
			if ou.Scheme != "https" && host != "localhost" && host != "127.0.0.1" {
				return fmt.Errorf("identity: WithPasskeys: %q is not https (http is for localhost)", s)
			}
			continue
		}
		domain, err := publicsuffix.EffectiveTLDPlusOne(host)
		last := host[strings.LastIndexByte(host, '.')+1:] // of digits alone: an address, in one of the forms a browser reads
		if err != nil || strings.Trim(last, "0123456789") == "" || strings.Contains(host, ":") || ou.Scheme != "https" {
			return fmt.Errorf("identity: WithPasskeys: %q is not on the RP ID %s, so it has to be https on a domain of your own", s, o.rpID)
		}
		site, _, _ := strings.Cut(domain, ".")
		sites[site] = true
		o.related = append(o.related, s)
	}
	if len(sites) > maxRelated {
		return fmt.Errorf("identity: WithPasskeys: %d sites besides the RP ID %s: a browser reads %d", len(sites), o.rpID, maxRelated)
	}
	return nil
}

// browserPort says a browser writes the port of an origin so: a number from 1 to 65535 with no zero before it, or none.
func browserPort(p string) bool {
	n, err := strconv.ParseUint(p, 10, 16)
	return p == "" || err == nil && n > 0 && strconv.FormatUint(n, 10) == p
}

// WithScopes lists the scopes the module may carry, in place of every scope of the application, which it takes when the application opens: one for each
// operation (notes:read, notes:list, notes:create..., api_keys:create...) and each route behind the token, those of every plugin among them. An
// application needs it only to keep some of them out of every key and client; WithScopes() with no name keeps them all out. A login gets all of the
// list, a key any subset of its minter's. The scopes of a token become Principal.Scopes as they are, and a token the module issues to a client or as a
// key is always checked: it passes an operation only when it holds that operation's own name, so a name outside the list grants nothing.
// A person's own login carries no names and is not checked: the rows alone judge it, a new action of a later release too.
func WithScopes(scopes ...string) Option {
	return func(o *options) { o.scopes, o.scopesGiven = append(o.scopes, scopes...), true }
}

// The four lifetimes below are the DEFAULTS of settings (identity.token.access_ttl, idle_ttl, absolute_ttl and reuse_grace) that
// [Identity.Plugin] declares: an app that wires contrib/settings lets an administrator change them live, and a stored value wins over
// the option. Without it they are what the options say. A lifetime is whole milliseconds.

// WithAccessTTL is the life of an access token (default 1 hour).
func WithAccessTTL(d time.Duration) Option { return func(o *options) { o.access = d } }

// WithRefreshTTL is how long a refresh token lives unused (idle, default 30 days) and how long a login's family of them lives at most
// (absolute, default 90 days, counted from the login).
func WithRefreshTTL(idle, absolute time.Duration) Option {
	return func(o *options) { o.idle, o.absolute = idle, absolute }
}

// WithReuseGrace is how long after its use a refresh token is only refused when it is presented by an authenticated confidential client;
// presented after it, the whole family is revoked (default 10 seconds, at most 60; 0 is no grace). The grace is for two refreshes of such a
// client that race: the second is refused and the family lives. For a public client and for a login's family (nobody was authenticated, so a
// thief and the owner look alike) there is none: a used token presented again revokes its family at once, a race included (RFC 9700 4.14.2,
// ASVS 5.0 V10.4.5), and the person whose two tabs refresh together signs in again. The grace does not give a lost answer back either: a
// retry inside it is invalid_grant too, so a client refreshes one at a time and logs in again when it lost one.
func WithReuseGrace(d time.Duration) Option { return func(o *options) { o.grace = d } }

// WithMaxKeyTTL is the default of the setting identity.api_key.max_ttl (90 days, 0 to 3650 days): the longest life of a key. A POST /api_keys
// without expires_at gets it, one that asks for later is a 422. 0 is no cap: a key without expires_at never expires. A key that is
// already stored keeps the end it has, or none.
func WithMaxKeyTTL(d time.Duration) Option { return func(o *options) { o.maxKey = d } }

// maxGrace is the longest reuse grace, of the option and of the setting: inside it a replay of a stolen refresh token goes unnoticed.
const maxGrace = time.Minute

func newOptions(opts []Option) (options, error) {
	o := options{access: time.Hour, idle: 30 * 24 * time.Hour, absolute: 90 * 24 * time.Hour, grace: 10 * time.Second, maxKey: 90 * 24 * time.Hour, jwksAge: 10 * time.Minute, retiredWindow: 24 * time.Hour, prefix: defaultPagesPrefix}
	for _, f := range opts {
		f(&o)
	}
	if err := checkPagesPrefix(o.prefix); err != nil {
		return o, err
	}
	for _, d := range []time.Duration{o.access, o.idle, o.absolute, o.grace} {
		if d%time.Millisecond != 0 {
			return o, errors.New("identity: a lifetime is whole milliseconds")
		}
	}
	if o.access <= 0 || o.idle <= 0 || o.absolute < o.idle || o.grace < 0 || o.maxKey < 0 || o.jwksAge < 0 || o.retiredWindow <= 0 {
		return o, errors.New("identity: the lifetimes must be positive, the absolute refresh life at least the idle one, the grace and the longest life of a key not negative")
	}
	if o.grace > maxGrace {
		return o, errors.New("identity: the reuse grace is at most 60 seconds")
	}
	seen := map[string]bool{}
	scopes := []string{} // never nil: a login with no WithScopes stores '', and the column is NOT NULL
	for _, s := range o.scopes {
		if !z0.ValidScope(s) {
			return o, fmt.Errorf("identity: %q is not a scope (printable ASCII without a space, a quote or a backslash)", s)
		}
		if !seen[s] {
			seen[s] = true
			scopes = append(scopes, s)
		}
	}
	o.scopes = scopes
	if len(o.algs) == 0 {
		o.algs = []string{"RS256"}
	}
	for i, a := range o.algs {
		if a != "RS256" && a != "ES256" || slices.Contains(o.algs[:i], a) {
			return o, errUnsupportedAlgSet
		}
	}
	if !slices.Contains(o.algs, "RS256") { // OpenID Core 15.1 and Discovery 3: every OP signs ID tokens with RS256 and lists it
		return o, errors.New("identity: WithSigningAlgorithms must include RS256 (OpenID Connect requires it)")
	}
	return o, nil
}
