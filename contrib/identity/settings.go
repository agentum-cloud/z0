// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"time"

	"github.com/agentum-cloud/z0"
)

// lifetimes are the settings of the token lifetimes. Their defaults are the With...TTL options (the built-in ones when none is given); the
// bounds stretch to hold the default, so an option never makes the start refuse.
type lifetimes struct {
	access, idle, absolute, grace            *z0.Setting[time.Duration]
	publicAccess, publicIdle, publicAbsolute *z0.Setting[time.Duration] // the caps of a public client's tokens
}

func newLifetimes(o options) lifetimes {
	set := func(key, doc string, def, lo, hi time.Duration) *z0.Setting[time.Duration] {
		return &z0.Setting[time.Duration]{Key: key, Default: def, Min: min(lo, def), Max: max(hi, def), Live: true, Doc: doc}
	}
	const day = 24 * time.Hour
	return lifetimes{
		access:         set("identity.token.access_ttl", "How long an access token lives.", o.access, time.Minute, day),
		idle:           set("identity.token.idle_ttl", "How long a refresh token lives unused.", o.idle, time.Hour, 365*day),
		absolute:       set("identity.token.absolute_ttl", "How long a login's family of refresh tokens lives at most, counted from the login.", o.absolute, time.Hour, 3*365*day),
		publicAccess:   set("identity.token.public_access_ttl", "The most an access token of a public client (no secret: it cannot prove who it is) lives; the shorter of this and identity.token.access_ttl.", 5*time.Minute, time.Minute, day),
		publicIdle:     set("identity.token.public_idle_ttl", "The most a refresh token of a public client lives unused; the shorter of this and identity.token.idle_ttl.", 7*day, time.Hour, 365*day),
		publicAbsolute: set("identity.token.public_absolute_ttl", "The most a family of refresh tokens of a public client lives, counted from the login; the shorter of this and identity.token.absolute_ttl.", 30*day, time.Hour, 3*365*day),
		grace:          set("identity.token.reuse_grace", "How long after its use a refresh token is only refused; presented later, its family is revoked.", o.grace, 0, maxGrace),
	}
}

func (l lifetimes) all() []z0.AnySetting {
	return []z0.AnySetting{l.access, l.idle, l.absolute, l.grace, l.publicAccess, l.publicIdle, l.publicAbsolute}
}

// The lifetimes read at the moment of an issue: the stored setting, or the default (the option) when the context is not the app's or
// no settings module stores any.
func (m *Module) accessTTL(ctx context.Context) time.Duration       { return m.life.access.Get(ctx) }
func (m *Module) refreshIdle(ctx context.Context) time.Duration     { return m.life.idle.Get(ctx) }
func (m *Module) refreshAbsolute(ctx context.Context) time.Duration { return m.life.absolute.Get(ctx) }
func (m *Module) reuseGrace(ctx context.Context) time.Duration      { return m.life.grace.Get(ctx) }

// throttleSettings are the numbers of the throttle of the password routes and of the second factor. All are high impact: a larger number or
// a shorter window lets a stranger try more passwords or codes.
type throttleSettings struct {
	attempts, revokeRate, addressRate, maxFailures *z0.Setting[int]
	window                                         *z0.Setting[time.Duration]
}

func newThrottleSettings() throttleSettings {
	return throttleSettings{
		attempts: &z0.Setting[int]{Key: "identity.throttle.attempts", Default: 5, Min: 1, Max: 1000, Live: true, HighImpact: true,
			Doc: "How many attempts one email may make from one address within the window (an address may make ten times as many, an account twenty times as many in an hour). A successful login is not counted."},
		window: &z0.Setting[time.Duration]{Key: "identity.throttle.window", Default: 15 * time.Minute, Min: time.Minute, Max: 24 * time.Hour, Live: true, HighImpact: true,
			Doc: "The window of the attempts of a pair of an email and an address."},
		revokeRate: &z0.Setting[int]{Key: "identity.revoke.rate", Default: 100, Min: 1, Max: 100000, Live: true, HighImpact: true,
			Doc: "How many revocations (POST /revoke, every attempt counted, a good one too) one client may make from one address within identity.throttle.window; an address may make ten times as many (RFC 7009 5)."},
		addressRate: &z0.Setting[int]{Key: "identity.token.address_rate", Default: 1000, Min: 10, Max: 100000, Live: true, HighImpact: true,
			Doc: "How many requests that name no client and end or refresh nothing (a refused refresh at POST /token, a POST /revoke of no live token) one address may make within identity.throttle.window, the two routes together; one that refreshes or revokes is never refused."},
		// at most 100 (NIST SP 800-63B 5.2.2)
		maxFailures: &z0.Setting[int]{Key: "identity.mfa.max_failures", Default: 100, Min: 1, Max: 100, Live: true, HighImpact: true,
			Doc: "How many authenticator (TOTP) codes of one person may be wrong since the last right code or recovery code before no authenticator code is judged any more (RFC 4226 7.2); a recovery code unlocks."},
	}
}

func (t throttleSettings) all() []z0.AnySetting {
	return []z0.AnySetting{t.attempts, t.window, t.revokeRate, t.addressRate, t.maxFailures}
}

// capped is d, or the setting limit when the tokens are a public client's and it is the shorter.
func (m *Module) capped(ctx context.Context, d time.Duration, public bool, limit *z0.Setting[time.Duration]) time.Duration {
	if public {
		return min(d, limit.Get(ctx))
	}
	return d
}
