// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"time"

	"github.com/agentum-cloud/z0"
)

// dur, num and on declare the live settings of the module. The one bound rule: the bounds stretch to hold the default, so an option that
// gives the default never makes the start refuse.
func dur(key, doc string, def, lo, hi time.Duration) *z0.Setting[time.Duration] {
	return &z0.Setting[time.Duration]{Key: key, Default: def, Min: min(lo, def), Max: max(hi, def), Live: true, Doc: doc}
}

func num(key, doc string, def, lo, hi int) *z0.Setting[int] {
	return &z0.Setting[int]{Key: key, Default: def, Min: min(lo, def), Max: max(hi, def), Live: true, Doc: doc}
}

func on(key, doc string, def bool) *z0.Setting[bool] {
	return &z0.Setting[bool]{Key: key, Default: def, Live: true, Doc: doc}
}

const day = 24 * time.Hour

// lifetimes are the settings of the token lifetimes. Their defaults are the With...TTL options (the built-in ones when none is given).
type lifetimes struct {
	access, idle, absolute, grace            *z0.Setting[time.Duration]
	publicAccess, publicIdle, publicAbsolute *z0.Setting[time.Duration] // the caps of a public client's tokens
}

func newLifetimes(o options) lifetimes {
	return lifetimes{
		access:         dur("identity.token.access_ttl", "How long an access token lives.", o.access, time.Minute, day),
		idle:           dur("identity.token.idle_ttl", "How long a refresh token lives unused.", o.idle, time.Hour, 365*day),
		absolute:       dur("identity.token.absolute_ttl", "How long a login's family of refresh tokens lives at most, counted from the login.", o.absolute, time.Hour, 3*365*day),
		publicAccess:   dur("identity.token.public_access_ttl", "The most an access token of a public client (no secret: it cannot prove who it is) lives; the shorter of this and identity.token.access_ttl.", 5*time.Minute, time.Minute, day),
		publicIdle:     dur("identity.token.public_idle_ttl", "The most a refresh token of a public client lives unused; the shorter of this and identity.token.idle_ttl.", 7*day, time.Hour, 365*day),
		publicAbsolute: dur("identity.token.public_absolute_ttl", "The most a family of refresh tokens of a public client lives, counted from the login; the shorter of this and identity.token.absolute_ttl.", 30*day, time.Hour, 3*365*day),
		grace:          dur("identity.token.reuse_grace", "How long after its use a refresh token is only refused when an authenticated confidential client presents it; presented later, its family is revoked. A public client's and a login's family have no grace.", o.grace, 0, maxGrace),
	}
}

func (l lifetimes) all() []z0.AnySetting {
	return []z0.AnySetting{l.access, l.idle, l.absolute, l.grace, l.publicAccess, l.publicIdle, l.publicAbsolute}
}

// The lifetimes read at the moment of an issue: the stored setting, or the default (the option) when the context is not the app's or
// no settings module stores any.
func (m *Identity) accessTTL(ctx context.Context) time.Duration   { return m.life.access.Get(ctx) }
func (m *Identity) refreshIdle(ctx context.Context) time.Duration { return m.life.idle.Get(ctx) }
func (m *Identity) refreshAbsolute(ctx context.Context) time.Duration {
	return m.life.absolute.Get(ctx)
}
func (m *Identity) reuseGrace(ctx context.Context) time.Duration { return m.life.grace.Get(ctx) }

// throttleSettings are the numbers of the throttle of the password routes and of the second factor: a larger number or a shorter window
// lets a stranger try more passwords or codes.
type throttleSettings struct {
	attempts, revokeRate, ipRate, maxFailures *z0.Setting[int]
	window                                    *z0.Setting[time.Duration]
}

func newThrottleSettings() throttleSettings {
	return throttleSettings{
		attempts: num("identity.throttle.attempts", "How many attempts one email address may make from one IP address within the window (an IP address may make ten times as many, an account twenty times as many in an hour). A successful login is not counted.", 5, 1, 1000),
		window:   dur("identity.throttle.window", "The window of the attempts of a pair of an email address and an IP address.", 15*time.Minute, time.Minute, day),
		revokeRate: num("identity.revoke.rate", "How many revocations (POST /revoke, every attempt counted, a good one too) one client may make from one IP address within identity.throttle.window; an IP address may make ten times as many (RFC 7009 5).",
			100, 1, 100000),
		ipRate: num("identity.token.ip_rate", "How many requests that name no client and end or refresh nothing (a refused refresh at POST /token, a POST /revoke of no live token), and token or code misses of a public client at POST /token, one IP address may make within identity.throttle.window, the two routes together; one that refreshes or revokes is never refused.",
			1000, 10, 100000),
		// at most 100 (NIST SP 800-63B 5.2.2)
		maxFailures: num("identity.mfa.max_failures", "How many authenticator (TOTP) codes of one person may be wrong before no authenticator code is judged any more (RFC 4226 7.2). The count halves for every full hour since the last wrong code (a locked factor admits about half of this many more tries an hour); a right authenticator code keeps it and a recovery code clears it at once.",
			10, 1, 100),
	}
}

func (t throttleSettings) all() []z0.AnySetting {
	return []z0.AnySetting{t.attempts, t.window, t.revokeRate, t.ipRate, t.maxFailures}
}

// capped is d, or the setting limit when the tokens are a public client's and it is the shorter.
func (m *Identity) capped(ctx context.Context, d time.Duration, public bool, limit *z0.Setting[time.Duration]) time.Duration {
	if public {
		return min(d, limit.Get(ctx))
	}
	return d
}
