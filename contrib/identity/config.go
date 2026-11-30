// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"path"
	"strings"
	"time"
)

// Config is what [New] needs. The zero value is not valid: Prefix is required, and so is Resource or Tokens.
type Config struct {
	// Prefix is where the routes are mounted, such as "/auth": it starts with "/", does not end with one and is clean.
	Prefix string
	// Resource is the public address of the service, as given to z0.WithAuth (such as https://api.example.com, no trailing slash). The
	// tokens the module issues name it, and Resource + "/mcp", in their audience; [Module.Issuer] is Resource + Prefix. Required
	// unless Tokens is set.
	Resource string
	// Tokens turns a verified login into an access token. Nil (the default): the module issues its own access and refresh tokens
	// and keys (see README.md). Set: POST /login and POST /otp/verify answer with the token it issues, with no refresh token (Issue
	// gets the user id only, so the amr of the login is not in it).
	Tokens TokenIssuer
	// Sender delivers a code by mail or any other channel; the module renders no mail. Nil: no code is sent.
	Sender Sender
	// SignupOpen lets anyone sign up. Off (the default), POST /signup answers 404.
	SignupOpen bool
	// AllowUnverifiedLogin lets a user whose email is not verified log in. Off (the default): such a login answers the same 401 as a
	// wrong password, after the same throttle count and hash. Turn it on only when nothing trusts the email of a user: with SignupOpen,
	// anyone can sign up with another person's address and a password of their own (an account pre-hijack), and an unverified
	// login would hand them a token for an account that carries the victim's address.
	AllowUnverifiedLogin bool
	// TrustedProxies are the networks of your reverse proxies. Only a request that arrives from one of them has its
	// X-Forwarded-For read, from the right, up to the first address that is not one of them. Empty: RemoteAddr only.
	TrustedProxies []netip.Prefix
}

// The purposes of a [Message]. A code is for PurposeVerify (the address of a new user, or the new address of a change) and PurposeReset (a
// forgotten password). The others carry no code: PurposeAccountExists tells the owner of an address that someone signed up with it,
// PurposePasswordChanged and PurposeEmailChanged tell the user (the second one goes to the OLD address) that the change happened.
const (
	PurposeVerify          = "verify"
	PurposeReset           = "reset"
	PurposeAccountExists   = "account_exists"
	PurposePasswordChanged = "password_changed"
	PurposeEmailChanged    = "email_changed"
)

// Message is what the module hands to the [Sender]: for To, a Purpose and, for a verify or a reset, a Code of 8 digits valid for ExpiresIn,
// in the Locale the request asked for (the Accept-Language it carried, cut to 100 bytes, "" when none). Never log or store the Code.
type Message struct {
	To        string
	Purpose   string
	Code      string
	ExpiresIn time.Duration
	Locale    string
}

// A Sender delivers m. It runs after the database commit, in a goroutine of the module; an error is logged and the answer to the
// client is not changed (it must not tell whether the address exists). Queue inside it if you need the message to survive a crash.
type Sender func(ctx context.Context, m Message) error

// TokenIssuer makes the access token of a user who proved a password. The module never reads a token back.
type TokenIssuer interface {
	// Issue returns the token for the user with this id and how long it is valid.
	Issue(ctx context.Context, userID string) (token string, expiresIn time.Duration, err error)
}

func (c Config) check() error {
	var errs []error
	if c.Prefix == "" || c.Prefix[0] != '/' || strings.HasSuffix(c.Prefix, "/") || path.Clean(c.Prefix) != c.Prefix || strings.ContainsAny(c.Prefix, "?#%") {
		errs = append(errs, errors.New("identity: Config.Prefix must start with / , not end with one, be clean and hold no ? # or %, such as /auth"))
	}
	if c.Tokens == nil && c.Resource == "" {
		errs = append(errs, errors.New("identity: Config.Resource is required when Config.Tokens is nil"))
	}
	if c.Resource != "" && (strings.HasSuffix(c.Resource, "/") || !strings.HasPrefix(c.Resource, "http")) {
		errs = append(errs, errors.New("identity: Config.Resource must be an http(s) address with no trailing slash"))
	}
	return errors.Join(errs...)
}

// An Option changes how the module issues tokens.
type Option func(*options)

type options struct {
	scopes                 []string
	access, idle, absolute time.Duration
	grace                  time.Duration
	maxKey                 time.Duration
}

// WithScopes lists the scopes the module may carry, beyond identity:keys, which it always has. A login gets all of them, a key any
// subset of its minter's. The scopes of a token become Principal.Scopes as they are: a Rule decides on them, z0 does not.
func WithScopes(scopes ...string) Option {
	return func(o *options) { o.scopes = append(o.scopes, scopes...) }
}

// WithAccessTTL is the life of an access token (default 1 hour).
func WithAccessTTL(d time.Duration) Option { return func(o *options) { o.access = d } }

// WithRefreshTTL is how long a refresh token lives unused (idle, default 30 days) and how long a login's family of them lives at most
// (absolute, default 90 days, counted from the login).
func WithRefreshTTL(idle, absolute time.Duration) Option {
	return func(o *options) { o.idle, o.absolute = idle, absolute }
}

// WithReuseGrace is how long after its use a refresh token is only refused; presented after it, the whole family is revoked (default
// 10 seconds): the answer a client lost can be retried inside it.
func WithReuseGrace(d time.Duration) Option { return func(o *options) { o.grace = d } }

// WithMaxKeyTTL caps the life of a key: a POST /keys without expires_at gets this one, one that asks for later is a 422. Default: none,
// a key may never expire.
func WithMaxKeyTTL(d time.Duration) Option { return func(o *options) { o.maxKey = d } }

// keysScope is the scope that POST {Prefix}/keys needs; every login has it.
const keysScope = "identity:keys"

func newOptions(opts []Option) (options, error) {
	o := options{access: time.Hour, idle: 30 * 24 * time.Hour, absolute: 90 * 24 * time.Hour, grace: 10 * time.Second}
	for _, f := range opts {
		f(&o)
	}
	if o.access <= 0 || o.idle <= 0 || o.absolute < o.idle || o.grace < 0 || o.maxKey < 0 {
		return o, errors.New("identity: the lifetimes must be positive, the absolute refresh life at least the idle one, the grace and the longest life of a key not negative")
	}
	seen := map[string]bool{keysScope: true}
	scopes := []string{keysScope}
	for _, s := range o.scopes {
		if !validScope(s) {
			return o, fmt.Errorf("identity: %q is not a scope (printable ASCII without a space, a quote or a backslash)", s)
		}
		if !seen[s] {
			seen[s] = true
			scopes = append(scopes, s)
		}
	}
	o.scopes = scopes
	return o, nil
}

// validScope is the scope-token of RFC 6749 §3.3: visible ASCII but the quote and the backslash.
func validScope(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}
