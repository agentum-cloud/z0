// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/netip"
	"path"
	"strings"
	"time"
)

// Config is what [New] needs. The zero value is not valid: Prefix and Tokens are required.
type Config struct {
	// Prefix is where the routes are mounted, such as "/auth": it starts with "/", does not end with one and is clean.
	Prefix string
	// Tokens turns a verified login into an access token.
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

// Message is what the module hands to the [Sender]: a code for To, for a Purpose ("verify", "login" or "reset"), valid for
// ExpiresIn, in the Locale the request asked for (the Accept-Language it carried, "" when none).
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
	if c.Tokens == nil {
		errs = append(errs, errors.New("identity: Config.Tokens is required"))
	}
	return errors.Join(errs...)
}
