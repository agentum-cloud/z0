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
		allowUnverified: on("identity.login.allow_unverified", "Dangerous while anyone may sign up: somebody can register with another person's email address and sign in under it. On: people sign in without proving that their address is theirs. Off: they prove it first, with a code sent to it by mail.",
			cfg.AllowUnverifiedLogin),
		otpTTL:      dur("identity.otp.ttl", "How long a code sent by mail works: to prove an address, to choose a new password or to change the address. Longer helps where mail is slow; a mail that somebody else reads is useful for longer.", 10*time.Minute, time.Minute, time.Hour),
		otpAttempts: num("identity.otp.attempts", "How many tries a person has with one code sent by mail before it stops working and they ask for a new one. Higher: the code is easier to guess.", 3, 1, 10),
		otpDigits:   num("identity.otp.digits", "How many digits a code sent by mail has. Fewer are easier to type and easier to guess. A code that was sent already keeps its length.", 8, minDigits, maxDigits),
		otpSendRate: num("identity.otp.send_rate", "How many codes one email address may be sent in an hour when they are asked for from one network address; from all of them together, four times as many. Higher: a stranger can fill somebody's mailbox with more mails. Lower: people whose mail is slow wait longer before they can ask again.", 5, 1, 100),
		passwordMin: num("identity.password.min_length", "The fewest characters of a new password. Higher: passwords are harder to guess, and people are refused more often while they choose one. Whoever has a shorter one already keeps signing in with it.", minPassword, minPassword, 64),
		loginTTL: dur("identity.mfa.login_ttl", "How long a person has for the second step of a sign-in, after the password, before they start again. Longer: a half-finished sign-in on a shared computer stays open for longer.",
			5*time.Minute, time.Minute, 30*time.Minute),
		loginMaxFailures: num("identity.mfa.login_max_failures", "How many wrong codes one sign-in takes at its second step before the person starts again with the password. Higher: somebody who stole a password gets more guesses in a row.", 5, 1, 10),
		confirmTTL: dur("identity.mfa.confirm_ttl", "How long a person who sets up an authenticator app has to type its first code before they start the set-up again. Longer: a set-up left open on a shared computer can be finished by somebody else for longer.",
			10*time.Minute, time.Minute, time.Hour),
		maxKeyTTL: newMaxKeyTTL(o.maxKey),
		inviteTTL: newInviteTTL(),
	}
	if cfg.Issuer == "" { // with the provider the mode of the client decides who may sign up, never a global switch
		a.signupOpen = on("identity.signup.open", "On: anyone who can reach the app can make an account. Off: nobody can make their own without an invitation; the accounts that exist stay as they are.", cfg.SignupOpen)
	} else { // only a provider has doors that take another provider's proof
		a.proofMaxAge = dur("identity.proof.max_age", "When a person signs up or accepts an invitation with an account they have at another provider, how long ago that provider may have confirmed who they are. Longer: a stolen confirmation can be used for longer. Each works only once.",
			5*time.Minute, time.Minute, proofMaxAgeMax)
	}
	return a
}

// newMaxKeyTTL is the setting of the longest life of a key: it is the default of a hand-listed APIKey (z0 ddl).
func newMaxKeyTTL(def time.Duration) *z0.Setting[time.Duration] {
	return dur("identity.api_key.max_ttl", "Careful with 0: it is no limit, and a lost key then works until somebody deletes it. This is the longest life of a new API key; a key made without an end gets this one. Keys that exist keep the end they have.",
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
