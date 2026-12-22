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
	loginTTL, confirmTTL        *z0.Setting[time.Duration]
	loginMaxFailures            *z0.Setting[int]
	maxKeyTTL                   *z0.Setting[time.Duration]
	inviteTTL                   *z0.Setting[time.Duration]
	proofMaxAge                 *z0.Setting[time.Duration] // the provider's only: how far from now the iat of a door's proof may lie
}

func newAccountSettings(cfg Config, o options) accountSettings {
	a := accountSettings{
		allowUnverified: on("identity.login.allow_unverified", "Whether a user whose email is not verified may log in. Turn it on only when nothing trusts the email of a user: with sign-up open, anyone can sign up with another person's address.",
			cfg.AllowUnverifiedLogin),
		otpTTL:      dur("identity.otp.ttl", "How long a code mailed to an email address (a verify, a reset, a change of email address) is good for.", 10*time.Minute, time.Minute, time.Hour),
		otpAttempts: num("identity.otp.attempts", "How many guesses one mailed code judges before it is spent.", 3, 1, 10),
		otpDigits:   num("identity.otp.digits", "How many digits a code mailed to an email address has. A code made before a change keeps its length.", 8, minDigits, maxDigits),
		otpSendRate: num("identity.otp.send_rate", "How many codes one email address may be sent from one IP address in an hour (an email address may be sent four times as many from all IP addresses).", 5, 1, 100),
		passwordMin: num("identity.password.min_length", "The fewest characters of a new password (sign-up, change, reset). A stored password shorter than this still logs in.", minPassword, minPassword, 64),
		loginTTL: dur("identity.mfa.login_ttl", "How long a login that passed its first factor waits for the second step (a code of the authenticator or a recovery code).",
			5*time.Minute, time.Minute, 30*time.Minute),
		loginMaxFailures: num("identity.mfa.login_max_failures", "How many wrong codes one waiting login takes before it is spent and the person logs in again.", 5, 1, 10),
		confirmTTL: dur("identity.mfa.confirm_ttl", "How long a new authenticator waits for the code that confirms it; an older unconfirmed one is confirmed by nothing.",
			10*time.Minute, time.Minute, time.Hour),
		maxKeyTTL: newMaxKeyTTL(o.maxKey),
		inviteTTL: newInviteTTL(),
	}
	if cfg.Issuer == "" { // with the provider the mode of the client decides who may sign up, never a global switch
		a.signupOpen = on("identity.signup.open", "Whether anyone may sign up (POST /signup). Off: the route answers 404. Only without the provider: with it, the mode of each client decides.", cfg.SignupOpen)
	} else { // only a provider has doors that take another provider's proof
		a.proofMaxAge = dur("identity.proof.max_age", "How far from now the issue time (iat) of another provider's ID token may lie for a sign-up or an accept of an invitation to take it as a proof; a proof also works once. A longer time leaves a stolen live token usable longer.",
			5*time.Minute, time.Minute, proofMaxAgeMax)
	}
	return a
}

// newMaxKeyTTL is the setting of the longest life of a key: it is the default of a hand-listed APIKey (z0 ddl).
func newMaxKeyTTL(def time.Duration) *z0.Setting[time.Duration] {
	return dur("identity.api_key.max_ttl", "The longest life of a new API key: a create with no expires_at gets it, one that asks for later is refused. 0 is no cap. A stored key keeps the end it has.",
		def, 0, 3650*day)
}

func (a accountSettings) all() []z0.AnySetting {
	var all []z0.AnySetting
	if a.signupOpen != nil { // none with the provider
		all = append(all, a.signupOpen)
	}
	if a.proofMaxAge != nil { // none without the provider
		all = append(all, a.proofMaxAge)
	}
	return append(all, a.allowUnverified, a.otpTTL, a.otpAttempts, a.otpDigits, a.otpSendRate, a.passwordMin, a.loginTTL, a.loginMaxFailures, a.confirmTTL, a.maxKeyTTL, a.inviteTTL)
}
