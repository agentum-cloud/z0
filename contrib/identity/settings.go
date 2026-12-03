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
type lifetimes struct{ access, idle, absolute, grace *z0.Setting[time.Duration] }

func newLifetimes(o options) lifetimes {
	set := func(key, doc string, def, lo, hi time.Duration) *z0.Setting[time.Duration] {
		return &z0.Setting[time.Duration]{Key: key, Default: def, Min: min(lo, def), Max: max(hi, def), Live: true, Doc: doc}
	}
	const day = 24 * time.Hour
	return lifetimes{
		access:   set("identity.token.access_ttl", "How long an access token lives.", o.access, time.Minute, day),
		idle:     set("identity.token.idle_ttl", "How long a refresh token lives unused.", o.idle, time.Hour, 365*day),
		absolute: set("identity.token.absolute_ttl", "How long a login's family of refresh tokens lives at most, counted from the login.", o.absolute, time.Hour, 3*365*day),
		grace:    set("identity.token.reuse_grace", "How long after its use a refresh token is only refused; presented later, its family is revoked.", o.grace, 0, time.Hour),
	}
}

func (l lifetimes) all() []z0.AnySetting {
	return []z0.AnySetting{l.access, l.idle, l.absolute, l.grace}
}

// The lifetimes read at the moment of an issue: the stored setting, or the default (the option) when the context is not the app's or
// no settings module stores any.
func (m *Module) accessTTL(ctx context.Context) time.Duration       { return m.life.access.Get(ctx) }
func (m *Module) refreshIdle(ctx context.Context) time.Duration     { return m.life.idle.Get(ctx) }
func (m *Module) refreshAbsolute(ctx context.Context) time.Duration { return m.life.absolute.Get(ctx) }
func (m *Module) reuseGrace(ctx context.Context) time.Duration      { return m.life.grace.Get(ctx) }

// throttleSettings are the numbers of the throttle of the password routes. Both are high impact: a larger number or a shorter window lets a
// stranger try more passwords.
type throttleSettings struct {
	attempts *z0.Setting[int]
	window   *z0.Setting[time.Duration]
}

func newThrottleSettings() throttleSettings {
	return throttleSettings{
		attempts: &z0.Setting[int]{Key: "identity.throttle.attempts", Default: 5, Min: 1, Max: 1000, Live: true, HighImpact: true,
			Doc: "How many attempts one email may make from one address within the window (an address may make ten times as many, an account twenty times as many in an hour). A successful login is not counted."},
		window: &z0.Setting[time.Duration]{Key: "identity.throttle.window", Default: 15 * time.Minute, Min: time.Minute, Max: 24 * time.Hour, Live: true, HighImpact: true,
			Doc: "The window of the attempts of a pair of an email and an address."},
	}
}

func (t throttleSettings) all() []z0.AnySetting { return []z0.AnySetting{t.attempts, t.window} }
