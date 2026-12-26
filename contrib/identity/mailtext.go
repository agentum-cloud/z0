// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// ignoreIt ends the text of every code, for anyone can make the module send one to any address. It never stands in a warning, whose reader must act.
const ignoreIt = "If you did not ask for this, ignore this message.\n"

// factorsStay is what the texts of a new password say of the second factors, which a new password keeps.
const factorsStay = "Your passkeys and your authenticator app stay: if you have one, you are asked for it after the new password. Delete any passkey you do not know.\n"

// MailText gives the subject and the body, in English, of every message the module writes (the Purpose constants), for the Transport that sends them:
//
//	send, err := mail.SMTP(os.Getenv("SMTP_URL"), os.Getenv("MAIL_FROM"), id.MailText("web"))
//
// client is the client_id an invitation is accepted through, one whose sign-up mode is invitation_only or open: it is in the link of the mail, to the
// module's page at Config.Issuer. Without Config.Issuer there is no such page, and an invitation has no text here ([mail.ErrPermanent]).
//
// To change the words of one purpose, or the language by m.Locale, give the Transport a function of your own that calls this one for the rest.
func (m *Identity) MailText(client string) func(context.Context, mail.Message) (mail.Text, error) {
	return func(ctx context.Context, msg mail.Message) (mail.Text, error) {
		app := strings.Join(strings.Fields(m.appName()), " ")
		account := "your account on " + app
		// where a new password is chosen: the address of the module's page, when there are pages
		reset := "reset your password now, as if you had forgotten it.\n"
		origin := ""
		if m.provider() {
			origin, _ = m.origin()
			reset = "reset your password now, as if you had forgotten it:\n" + origin + forgotPath + "\n"
		}
		code := func(subject, what, more string) (mail.Text, error) {
			return mail.Text{Subject: subject, Body: "Your code to " + what + ": " + msg.Code + "\n\nIt is good for " + timeLeft(msg.ExpiresIn) +
				". Do not give it to anybody who asks you for it.\n\n" + more + ignoreIt}, nil
		}
		// a warning: what happened, then what to do when it was not the reader
		warning := func(subject, happened, todo string) (mail.Text, error) {
			return mail.Text{Subject: subject, Body: happened + "\n\n" + todo}, nil
		}
		const yours = " If it was you, there is nothing to do."
		notYou := "If it was not you, " + reset

		switch msg.Purpose {
		case PurposeVerify:
			return code("Verify your email address", "verify your email address for "+app, "")
		case PurposeChange:
			return code("Confirm your new email address", "change the email address of "+account+" to this one", "")
		case PurposeReset:
			return code("Reset your password", "reset your password for "+app, factorsStay+"\n")
		case PurposeInvite:
			if origin == "" || client == "" {
				return mail.Text{}, fmt.Errorf("identity: the link of an invitation needs Config.Issuer, whose page it leads to, and the client_id given to MailText: %w", mail.ErrPermanent)
			}
			link := origin + invitationPath + "?" + url.Values{"client_id": {client}, "token": {msg.Code}}.Encode()
			return mail.Text{Subject: "You are invited to " + app, Body: "You are invited to " + app + ". Open this link, choose a password, and sign in with it:\n" + link +
				"\n\nThe link is good until " + z0.At(ctx).Add(msg.ExpiresIn).UTC().Format("2 January 2006, 15:04 UTC") +
				", and it is for you alone: do not pass it on.\n\nIf you do not know who invited you, ignore this message.\n"}, nil
		case PurposeAccountExists:
			return warning("You have an account already", "Somebody asked for a new account on "+app+" with your address. You have one already: sign in with it.",
				"If it was you and you do not know the password, "+reset+"\nIf it was not you, nothing has changed, and there is nothing to do.\n")
		case PurposePasswordChanged:
			return warning("Your password was changed", "The password of "+account+" was changed."+yours,
				notYou+"That signs everybody out, whoever changed it too.\n\n"+factorsStay)
		case PurposeEmailChanged: // to the old address: a reset would be mailed to the new one
			return warning("Your email address was changed", "The email address of "+account+" was changed. This address does not sign in to it any more."+yours,
				"If it was not you, tell the people who run "+app+" now. A new password does not help: its code would go to the other address.\n")
		case PurposeLoginLinked:
			return warning("A new way to sign in was added", "A sign-in at another provider was linked to "+account+": whoever has it can sign in to your account."+yours,
				notYou+"That ends the link too, and signs everybody out.\n")
		case PurposeAuthenticatorLocked:
			return warning("Your authenticator app is locked", "Too many wrong codes of the authenticator app of "+account+" were typed, so its codes are refused for a while. Sign in with a recovery code or a passkey.",
				notYou+"Whoever typed them may know the password you have now.\n")
		case PurposeFactorAdded:
			return warning("A second factor was added", "A second factor, a passkey or an authenticator app, was added to "+account+"."+yours,
				notYou+"Then remove what you did not add. If you are asked for a second factor that you do not have, tell the people who run "+app+".\n")
		case PurposeFactorRemoved:
			return warning("A second factor was removed", "A second factor, a passkey or an authenticator app, was removed from "+account+"."+yours,
				notYou+"Then set up a second factor again.\n")
		case PurposeFactorReset:
			return warning("Your second factors were removed", "The people who run "+app+" removed every second factor of your account: the passkeys, the authenticator app and its recovery codes. "+
				"Your password alone signs you in now, so set up a second factor again.", "If you did not ask them for this, tell them now.\n")
		case PurposeRecoveryCodeUsed:
			return warning("A recovery code was used", "One of the recovery codes of "+account+" was used, and it does not work again."+yours+" Make new ones when few are left.",
				notYou+"Then make new recovery codes: whoever used this one may have the others.\n")
		}
		return mail.Text{}, fmt.Errorf("identity: the purpose %q is none of the module's: %w", msg.Purpose, mail.ErrPermanent)
	}
}

// timeLeft is d in words, in whole minutes and never more than is left.
func timeLeft(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	return durWords(d.Truncate(time.Minute))
}
