// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"time"

	"github.com/agentum-cloud/z0"
)

// dur, num and on declare the live settings of the module. doc is read by an administrator on the settings page: what the setting does for the
// people of the app and what happens when it is longer, higher or off, with a danger first. A route, a standard, the key of another setting and a
// name of Go stand in docs/identity.md (TestTheSettingsSpeakToAnAdministrator). The one bound rule: the bounds stretch to hold the default, so an option that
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
		access:         dur("identity.token.access_ttl", "How long an application a person signed in to can work before it renews its access, which it does by itself. Longer: fewer renewals, and a stolen access works for longer.", o.access, time.Minute, day),
		idle:           dur("identity.token.idle_ttl", "How long an application can stay unused before the person has to sign in to it again. Longer is more comfortable; a lost phone or laptop stays signed in for longer.", o.idle, time.Hour, 365*day),
		absolute:       dur("identity.token.absolute_ttl", "The longest a person stays signed in to an application, however much they use it; then they sign in again. Longer: a stolen sign-in can be used for longer.", o.absolute, time.Hour, 3*365*day),
		publicAccess:   dur("identity.token.public_access_ttl", "How long an application that cannot keep a secret (a phone app, a page in the browser, most AI assistants) can work before it renews its access by itself. It only shortens: when the time for all applications is shorter, that one counts.", 5*time.Minute, time.Minute, day),
		publicIdle:     dur("identity.token.public_idle_ttl", "How long an application that cannot keep a secret (a phone app, a page in the browser, most AI assistants) can stay unused before the person has to sign in to it again. It only shortens: when the time for all applications is shorter, that one counts.", 7*day, time.Hour, 365*day),
		publicAbsolute: dur("identity.token.public_absolute_ttl", "The longest a person stays signed in to an application that cannot keep a secret (a phone app, a page in the browser, most AI assistants), however much they use it. It only shortens: when the time for all applications is shorter, that one counts.", 30*day, time.Hour, 3*365*day),
		grace:          dur("identity.token.reuse_grace", "When an application that proves itself with a secret renews its access twice with the same renewal code, how long the second try is only refused. Later than that it is taken for theft and the person has to sign in to the application again. Longer: a theft is noticed later. For every other application the second try is taken for theft at once.", o.grace, 0, maxGrace),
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
		attempts: num("identity.throttle.attempts", "How many failed sign-ins for one email address, from one network address, are let through within the counting period; then the person has to wait. Higher: somebody who guesses passwords gets more tries. Lower: people who mistype are stopped sooner. One network address may fail ten times as often over all people, and one person twenty times as often in an hour, wherever the tries come from.", 5, 1, 1000),
		window:   dur("identity.throttle.window", "The counting period of the limits on tries and requests. Shorter: somebody who guesses passwords gets more tries in a day. Longer: people who used up their tries wait longer.", 15*time.Minute, time.Minute, day),
		revokeRate: num("identity.revoke.rate", "How many requests to end an access that end nothing one application may send from one network address within the counting period before it has to wait. A request that does end one is never refused, so people can always disconnect an application.",
			100, 1, 100000),
		ipRate: num("identity.token.ip_rate", "How many requests to renew or end an access that come to nothing one network address may send within the counting period before it has to wait. Higher: a stranger can make the server do more useless work. A request that does renew or end one is never refused.",
			1000, 10, 100000),
		// at most 100 (NIST SP 800-63B 5.2.2); the lock and its decay are RFC 4226 7.2 (docs/identity.md, "The lockout")
		maxFailures: num("identity.mfa.max_failures", "How many wrong codes lock a person's authenticator app for an hour. A recovery code still works, and unlocks it. The count halves with every hour without a wrong code. Higher: somebody who stole a password gets more guesses at the code.",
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
