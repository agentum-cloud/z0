// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"time"

	"github.com/agentum-cloud/z0"
)

// accountSettings are the choices of the account routes: who may sign up and log in, the codes mailed to an address, the second step of a
// login and the life of a key. The default of each is what the Config, an option or the code always had; the bounds hold it.
type accountSettings struct {
	signupOpen, allowUnverified *z0.Setting[bool]
	otpTTL                      *z0.Setting[time.Duration]
	otpAttempts, otpDigits      *z0.Setting[int]
	otpSendRate, passwordMin    *z0.Setting[int]
	pendingTTL, confirmTTL      *z0.Setting[time.Duration]
	pendingAttempts             *z0.Setting[int]
	maxKeyTTL                   *z0.Setting[time.Duration]
}

func newAccountSettings(cfg Config, o options) accountSettings {
	return accountSettings{
		signupOpen: &z0.Setting[bool]{Key: "identity.signup.open", Default: cfg.SignupOpen, Live: true,
			Doc: "Whether anyone may sign up (POST /signup). Off: the route answers 404."},
		allowUnverified: &z0.Setting[bool]{Key: "identity.login.allow_unverified", Default: cfg.AllowUnverifiedLogin, Live: true,
			Doc: "Whether a user whose email is not verified may log in. Turn it on only when nothing trusts the email of a user: with sign-up open, anyone can sign up with another person's address."},
		otpTTL: &z0.Setting[time.Duration]{Key: "identity.otp.ttl", Default: 10 * time.Minute, Min: time.Minute, Max: time.Hour, Live: true,
			Doc: "How long a code mailed to an address (a verify, a reset, a change of address) is good for."},
		otpAttempts: &z0.Setting[int]{Key: "identity.otp.attempts", Default: 3, Min: 1, Max: 10, Live: true,
			Doc: "How many guesses one mailed code judges before it is spent."},
		otpDigits: &z0.Setting[int]{Key: "identity.otp.digits", Default: 8, Min: minDigits, Max: maxDigits, Live: true,
			Doc: "How many digits a code mailed to an address has. A code made before a change keeps its length."},
		otpSendRate: &z0.Setting[int]{Key: "identity.otp.send_rate", Default: 5, Min: 1, Max: 100, Live: true,
			Doc: "How many codes one email may be sent from one address in an hour (an email may be sent four times as many from all addresses)."},
		passwordMin: &z0.Setting[int]{Key: "identity.password.min_length", Default: minPassword, Min: minPassword, Max: 64, Live: true,
			Doc: "The fewest characters of a new password (sign-up, change, reset). A stored password shorter than this still logs in."},
		pendingTTL: &z0.Setting[time.Duration]{Key: "identity.mfa.pending_ttl", Default: 5 * time.Minute, Min: time.Minute, Max: 30 * time.Minute, Live: true,
			Doc: "How long a login that passed its first factor waits for the second step (a code of the authenticator or a recovery code)."},
		pendingAttempts: &z0.Setting[int]{Key: "identity.mfa.pending_attempts", Default: 5, Min: 1, Max: 10, Live: true,
			Doc: "How many wrong codes one waiting login takes before it is spent and the person logs in again."},
		confirmTTL: &z0.Setting[time.Duration]{Key: "identity.mfa.confirm_ttl", Default: 10 * time.Minute, Min: time.Minute, Max: time.Hour, Live: true,
			Doc: "How long a new authenticator waits for the code that confirms it; an older unconfirmed one is confirmed by nothing."},
		maxKeyTTL: &z0.Setting[time.Duration]{Key: "identity.api_key.max_ttl", Default: o.maxKey, Min: 0, Max: max(3650*24*time.Hour, o.maxKey), Live: true,
			Doc: "The longest life of a new API key: a mint with no expires_at gets it, one that asks for later is refused. 0 is no cap. A stored key keeps the end it has."},
	}
}

func (a accountSettings) all() []z0.AnySetting {
	return []z0.AnySetting{a.signupOpen, a.allowUnverified, a.otpTTL, a.otpAttempts, a.otpDigits, a.otpSendRate, a.passwordMin, a.pendingTTL, a.pendingAttempts, a.confirmTTL, a.maxKeyTTL}
}
