// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// ignoreIt ends the text of every code, for anyone can make the module send one to any address. It never stands in a warning, whose reader must act.
const ignoreIt = "If you did not ask for this, ignore this message.\n"

// factorsStay is what the texts of a new password say of the second factors, which a new password keeps.
const factorsStay = "Your passkeys, your authenticator app and your recovery codes stay: if you have any, you are asked for one of them after the new password. " +
	"If somebody else may have been in your account, delete any passkey you do not know and make new recovery codes.\n"

// cutToo is what the texts say of the rest that ends with every password and factor of before, for a person may depend on it.
const cutToo = " Your API keys, connected apps and linked sign-ins ended with it: make again the ones you use."

// MailText gives the subject and the body, in English, of every message the module writes (the Purpose constants), for the Transport that sends them:
//
//	send, err := mail.SMTP(os.Getenv("SMTP_URL"), os.Getenv("MAIL_FROM"), id.MailText("web"))
//
// client is the client_id an invitation is accepted through, one whose sign-up mode is invitation_only or open: it is in the link of the mail, to the
// module's page at Config.Issuer. Without Config.Issuer or a client there is no such link, and an invitation has no text ([mail.ErrPermanent]): the app
// has to be set up otherwise. A client that is not there, or whose mode admits nobody, is an error that is tried again until somebody repairs it. Whoever invites
// while the mode of the client admits nobody is refused, and told so: no such mail is queued then.
//
// To change the words of one purpose, or the language by m.Locale, give the Transport a function of your own that calls this one for the rest.
func (m *Identity) MailText(client string) func(context.Context, mail.Message) (mail.Text, error) {
	if m.provider() && client != "" {
		m.invites.Store(client, true)
	}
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
			switch admits, err := admitted(ctx, m.pool, client, signupModeInvitationOnly, signupModeOpen); { // else the page would say that the invitation is over
			case err != nil:
				return mail.Text{}, fmt.Errorf("identity: the client of an invitation: %w", err)
			case !admits:
				return mail.Text{}, fmt.Errorf("identity: the client %q given to MailText is not there, or its signup_mode is neither invitation_only nor open, so nobody could accept an invitation through it", client)
			}
			by, err := m.inviter(ctx, msg.Code)
			if err != nil {
				return mail.Text{}, fmt.Errorf("identity: who made an invitation: %w", err)
			}
			return invitationText(app, by, origin, client, msg.Code, z0.At(ctx).Add(msg.ExpiresIn)), nil
		case PurposeAccountExists:
			return warning("You have an account already", "Somebody asked for a new account on "+app+" with your address. You have one already: sign in with it.",
				"If it was you, and you do not know the password or it does not let you in, "+reset+"\nIf it was not you, nothing has changed, and there is nothing to do.\n")
		case PurposePasswordChanged:
			return warning("Your password was changed", "The password of "+account+" was changed."+cutToo+" If it was you, there is nothing else to do.",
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
				notYou+"Then remove what you did not add, and make new recovery codes: whoever added it may have got some with it. If you are asked for a second factor that you do not have, tell the people who run "+app+".\n")
		case PurposeFactorRemoved:
			return warning("A second factor was removed", "A second factor, a passkey or an authenticator app, was removed from "+account+". If it was your last one, your recovery codes ended with it."+yours,
				notYou+"Then set up a second factor again.\n")
		case PurposeFactorReset:
			return warning("Your second factors were removed", "The people who run "+app+" removed every second factor of your account: the passkeys, the authenticator app and the recovery codes. "+
				"Your password alone signs you in now, so set up a second factor again."+cutToo, "If you did not ask them for this, tell them now.\n")
		case PurposeRecoveryCodesMade:
			return warning("You have recovery codes now", "Recovery codes were made for "+account+". Each of them signs in once, with your password, in place of your passkey or your authenticator app."+yours,
				notYou+"Then sign in and make new recovery codes: these then end.\n")
		case PurposeRecoveryCodesRenewed:
			return warning("New recovery codes were made", "New recovery codes were made for "+account+". Each of them signs in once, with your password, in place of your passkey or your authenticator app. "+
				"The ones you had before do not work any more."+yours,
				notYou+"Then sign in and make new recovery codes: these then end.\n")
		case PurposeRecoveryCodeUsed:
			return warning("A recovery code was used", "One of the recovery codes of "+account+" was used, and it does not work again."+yours+" Make new ones when few are left.",
				notYou+"Then make new recovery codes: whoever used this one may have the others.\n")
		}
		return mail.Text{}, fmt.Errorf("identity: the purpose %q is none of the module's: %w", msg.Purpose, mail.ErrPermanent)
	}
}

// invitationText is the mail of an invitation to app by the person by ("" for one it does not name), whose page is at origin, accepted through client by
// whoever has the token, until it ends.
func invitationText(app, by, origin, client, token string, until time.Time) mail.Text {
	link := origin + invitationPath + "?" + url.Values{"client_id": {client}, "token": {token}}.Encode()
	who, them := "You are invited to "+app+".", "who invited you"
	if by != "" {
		who, them = by+" invites you to "+app+".", by
	}
	return mail.Text{Subject: "You are invited to " + app, Body: who + " Open this link and choose a password. Then you sign in with this address and that password:\n" + link +
		"\n\nThe link is good until " + until.UTC().Format(clockFormat) +
		", and it is for you alone: do not pass it on.\n\nIf you do not know " + them + ", ignore this message.\n"}
}

// clockFormat is an instant in a mail, in UTC: a mail does not know the clock of its reader, so it says which one it goes by.
const clockFormat = "2 January 2006 at 15:04, universal time (UTC)"

// inviter is how the mail of the invitation with this token calls who made it, their name or their address, and "" when it does not. Whoever is invited is
// nobody yet, so the rows of user are asked for the inviter's record as the invitation itself: a principal whose id is that of the invitation, with no kind and
// no token, which no request ever is. It asks of the one who made it alone, and the module's first table says yes (invited-see-who-invites); a table without
// that row names nobody. The answer is a yes or a no: the `fields` of a row are not read.
func (m *Identity) inviter(ctx context.Context, token string) (string, error) {
	var invitation, id, email, name string
	err := m.pool.QueryRow(ctx, `SELECT id::text, coalesce(created_by, '') FROM invitations WHERE token_digest = $1 AND deleted_at IS NULL`, inviteDigest(token)).Scan(&invitation, &id)
	if err == nil && !uuidShaped(id) { // made by nobody of ours
		return "", nil
	}
	if err == nil {
		err = m.pool.QueryRow(ctx, `SELECT email, coalesce(to_jsonb(u) ->> 'name', '') FROM users u WHERE id = $1::uuid AND deleted_at IS NULL`, id).Scan(&email, &name)
	}
	if err == nil {
		err = m.allowed(ctx, z0.Request{Resource: "user", Op: z0.OpGet, Old: map[string]any{"id": id}}, z0.Principal{Actor: invitation})
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, z0.ErrForbidden):
		return "", nil
	case err != nil:
		return "", err
	case plainName(name):
		return name, nil
	}
	return email, nil
}

// plainName says a name is one a mail may say: letters, with a space, a hyphen, an apostrophe, or a dot with a space or nothing after it, between them. A
// person may choose their name, and a mail program makes a link of what looks like an address: "shop.example", "https://", "a@b".
func plainName(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 100 || strings.TrimSpace(s) != s {
		return false
	}
	for i, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsMark(r), r == ' ', r == '-', r == '\'', r == '’':
		case r == '.' && (i+1 == len(s) || s[i+1] == ' '):
		default:
			return false
		}
	}
	return true
}

// timeLeft is d in words, in whole minutes and never more than is left.
func timeLeft(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	return durWords(d.Truncate(time.Minute))
}
