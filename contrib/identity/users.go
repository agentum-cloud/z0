// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/net/idna"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// User is the resource of the people who log in: the table public.users. Its create and its actions verify_email, confirm_email_change,
// confirm_authenticator and remove_authenticator (and the person's own and the administrator's reset_factors, [userOnly]) are made by the identity module alone (z0.Handler.Only): the engine refuses them to every other request
// whatever the rows say, so the API cannot make a user, verify an address, change it or confirm a factor. The password hash is not a column of it: it lives in the
// Private table password.
//
// To add fields, embed it in a type of your own named User (the table is users): the type holds z0.Schema and identity.User,
// and its Fields method returns the fields of identity.User{} and yours (a type that declares its own Actions returns identity.User{}.Actions()
// with them). A type that embeds only identity.User is not found by "z0 generate", which looks for z0.Schema in the struct, and is left out of
// schema.All without a word.
type User struct{ z0.Schema }

// Actor: the id of a user is an actor's, so the API names none; the module draws it ([createUser]) and writes it as its own.
func (User) Actor() bool { return true }

// Fields: email is the address as [EmailKey] gives it, in lower case as core keeps an Email: what a person reads and what a login matches. The members of the module are
// Immutable (only its actions change them) or HookSet: the marks of an administrator's action, which the Hook stamps with the instant of the request, so
// that no body names one and no form asks for it.
func (User) Fields() []z0.Field {
	return []z0.Field{
		z0.Email("email").MaxLen(maxEmail).Unique().Filter().Immutable().Comment("The address, in lower case: what the person signs in with. No two users have the same."),
		z0.Bool("person").Default(true).Immutable().Label("Is a person, and no program").Comment("The kind of the user, set at the create and never changed: true a person, who signs in; false a client's actor (an agent, a service), which never holds a person's login (identity.can_login). The rows of user judge a create with it."), //mutant:equivalent negate-bool the module alone makes a user (userOnly), and createUser always writes person: no create falls to the default
		z0.Time("email_verified_at").Optional().Immutable(),
		z0.Time("disabled_at").Optional().HookSet().Comment("Set: the user cannot log in. The module's actions disable and enable set and clear it."),
		z0.Time("mfa_confirmed_at").Generated().Label("Second factor on since").Comment("The newest confirmation of the user's live second factors (the authenticator confirmed, each passkey not deleted), empty when none is on: kept by a trigger of the database after every write of a factor and every mark, read-only to the API. A row of session reads it with count(user ...)."),
		z0.Int("recovery_codes_left").Generated().Comment("How many recovery codes of the person are unused, while a second factor is on, an authenticator or a passkey: kept by a trigger of the database; empty when none is left."),
		z0.Time("authenticator_confirm_until").Generated().Comment("The instant an enrolled and not yet confirmed authenticator stops waiting for its code (identity.mfa.confirm_ttl from the enrolment): kept by a trigger of the database; empty when no enrolment is half done. An instant that has passed means not pending: compare it with now."),
		z0.Time("authenticator_locked_until").Generated().Comment("The instant the authenticator's codes stop being refused, after too many wrong ones: kept by a trigger of the database; empty when never locked. An instant that has passed means not locked: compare it with now (a recovery code clears it at once)."),
		z0.Time("credentials_changed_at").Optional().Immutable().Comment("The instant of the last change that ends the user's keys, consents and links (a password change or reset, the proof of an address that had a password): the module's, read-only. A key, a consent or a link made before it does not authenticate."),
		z0.Time("sessions_valid_after").Optional().HookSet().Comment("The instant of the last disable or end_sessions of the user, written at its commit: a login made at or before it (a token, a session, an open code) does not authenticate. Only rises."),
		z0.Time("factors_reset_at").Optional().HookSet().Comment("The instant of the last reset_factors of the user, written at its commit: a second factor confirmed, and a login, key or consent made, at or before it does not count. Only rises."),
		z0.String("signup_client_id").NotEdge().MaxLen(255).Optional().Immutable().Comment("The door the user came through: the client_id of the client a sign-up went through (the provider's), written by the create alone. A verify of the address, the sign-up's own code or one sent again, asks the mode of that client again. Empty for a user made another way."),
	}
}

// The actions of a user. A row of a table names each by its value.
const (
	userActionVerifyEmail             = "verify_email"
	userActionRequestEmailChange      = "request_email_change"
	userActionConfirmEmailChange      = "confirm_email_change"
	userActionChangePassword          = "change_password"
	userActionEnrolAuthenticator      = "enrol_authenticator"
	userActionConfirmAuthenticator    = "confirm_authenticator"
	userActionRemoveAuthenticator     = "remove_authenticator"
	userActionRegenerateRecoveryCodes = "regenerate_recovery_codes"
	userActionResetFactors            = "reset_factors"
	userActionBeginPasskey            = "begin_passkey"
	userActionAddPasskey              = "add_passkey"
	userActionBeginLink               = "begin_link"
	userActionLink                    = "link"
	userActionDisable                 = "disable"
	userActionEnable                  = "enable"
	userActionEndSessions             = "end_sessions"
	userActionEndOtherSessions        = "end_other_sessions"
)

// Actions are the handler's writes of a user: verify_email (a code proved the address, and the instant of a credential change), confirm_email_change
// (the address swapped for the one a code proved), confirm_authenticator and remove_authenticator (facts the module checked, [userConfirms]); the
// person's own change_password, request_email_change, enrol_authenticator, regenerate_recovery_codes, begin_link, link, begin_passkey and add_passkey,
// with end_other_sessions (overrides, judged by the rows); and the four an administrator does:
// end_sessions, disable and enable through core's route POST /users/{id}/{action}, no Only of the module, and reset_factors, the module's override
// ([Identity.resetFactors]), which deletes the factor, the codes, the keys, the grants and the links in its own transaction. The rows of the application
// judge the administrator of each (the age and the methods of the login, the kind, the scopes), an app with no row for one has it closed, and the Hook writes
// the marks at the commit ([marksOf]), so none of the four takes a body. The three that end something are high impact: a client asks its person first,
// with the Comment of the action, which says what happens to the user in words for that person. The
// module's handler only deletes the open codes after it ([Identity.collect]). The person's own ones are steps of a page or a program, so no record offers
// a control for them (z0.Route.NoControl).
func (User) Actions() []z0.Action {
	return []z0.Action{
		z0.Act(userActionVerifyEmail).Input("email_verified_at", "credentials_changed_at"),
		z0.Act(userActionConfirmEmailChange).Input("email", "email_verified_at"),
		z0.Act(userActionConfirmAuthenticator).Comment("An authenticator was confirmed with its first code (mfa_confirmed_at follows it). The module's route POST /users/{id}/confirm_authenticator (an override, Only) and the confirmation of a login's enrolment make it; it is a fact the module checked (Confirms), so no row judges it."),
		z0.Act(userActionRemoveAuthenticator).Comment("The authenticator was removed, against a code or a recovery code (mfa_confirmed_at follows it). The module's route POST /users/{id}/remove_authenticator (an override, Only); a fact the module checked (Confirms), so no row judges it."),
		z0.Act(userActionBeginPasskey).Comment("A person asked for the options of a new passkey (WebAuthn Level 3 PublicKeyCredentialCreationOptionsJSON): the module's route POST /users/{id}/begin_passkey (an override, Only), judged by the rows. The challenge is bound to the user and to the session that asked."),
		z0.Act(userActionAddPasskey).Comment("A person registered a passkey with the answer of their authenticator (RegistrationResponseJSON): the module's route POST /users/{id}/add_passkey (an override, Only), judged by the rows. The module makes the passkey, and recovery codes with it for a person who has none, answered once and in no record."),
		z0.Act(userActionEnrolAuthenticator).Comment("A person asked for a new authenticator: the module's route POST /users/{id}/enrol_authenticator (an override, Only), judged by the rows. The secret is answered once and is in no record."),
		z0.Act(userActionRegenerateRecoveryCodes).Comment("A person asked for new recovery codes, the old ones void, and is told by a mail: the module's route POST /users/{id}/regenerate_recovery_codes (an override, Only), judged by the rows. The codes are answered once and are in no record."),
		z0.Act(userActionEndSessions).HighImpact().Comment("They are signed out everywhere, and can sign in again at once. An app they connected has to sign them in again too. Their API keys go on working."),
		z0.Act(userActionResetFactors).HighImpact().Comment("Their second factor is removed, with their recovery codes, passkeys, API keys, connected apps and links to other sign-ins. They are signed out everywhere and have to set these up again. Their password stays."),
		z0.Act(userActionDisable).HighImpact().Comment("They are signed out everywhere and cannot sign in until their account is enabled again. Until then their API keys and the apps they connected do not work either."),
		z0.Act(userActionEnable).Comment("They can sign in again, and their API keys and the apps they connected work again."),
		z0.Act(userActionEndOtherSessions).Comment("A person ended every login of their own but the one they asked from: the module's route POST /users/{id}/end_other_sessions (an override, Only), judged by the rows."),
		z0.Act(userActionBeginLink).Comment("A person asked for the nonce of a link to another provider's sign-in: the module's route POST /users/{id}/begin_link (an override, Only), judged by the rows. The nonce is answered once."),
		z0.Act(userActionLink).Comment("A person linked another provider's sign-in to their account, with the nonce and the provider's proof: the module's route POST /users/{id}/link (an override, Only), judged by the rows. The module makes the login_identity."),
		z0.Act(userActionChangePassword).Input("credentials_changed_at").Comment("A person set a new password for themselves: the module's route POST /users/{id}/change_password (an override, Only), judged by the rows. The password is in no record. It stamps credentials_changed_at, as a reset does: the person's keys, consents and links of before end."),
		z0.Act(userActionRequestEmailChange).Comment("A person asked to change their own address: the module's route POST /users/{id}/request_email_change (an override, Only), judged by the rows. The address changes later, by confirm_email_change, when a code proves it."),
	}
}

// userConfirms are the actions of a user that record a fact the module checked itself, a code or a factor (z0.Handler.Confirms): its own write of
// them needs no row of the application.
var userConfirms = []z0.Need{{Resource: "user", Op: userActionVerifyEmail}, {Resource: "user", Op: userActionConfirmEmailChange}, {Resource: "user", Op: userActionConfirmAuthenticator}, {Resource: "user", Op: userActionRemoveAuthenticator}}

// userOnly are the writes of a user the module alone makes (z0.Handler.Only): the create, the actions of [userConfirms] and the overrides
// end_other_sessions, change_password, request_email_change, enrol_authenticator, regenerate_recovery_codes, begin_link and link, and the
// administrator's reset_factors. These are no confirmed
// fact: they are a person's acts, so the rows of the application judge them ($request.handler = identity; reset_factors' administrator first by
// the rows of the action itself, which the override asks with z0.Allowed).
var userOnly = append([]z0.Need{{Resource: "user", Op: z0.OpCreate}, {Resource: "user", Op: userActionEndOtherSessions}, {Resource: "user", Op: userActionChangePassword}, {Resource: "user", Op: userActionRequestEmailChange},
	{Resource: "user", Op: userActionEnrolAuthenticator}, {Resource: "user", Op: userActionRegenerateRecoveryCodes}, {Resource: "user", Op: userActionBeginLink}, {Resource: "user", Op: userActionLink},
	{Resource: "user", Op: userActionResetFactors}, {Resource: "user", Op: userActionBeginPasskey}, {Resource: "user", Op: userActionAddPasskey}}, userConfirms...)

// The predicates of the module are SQL functions of identity.sql (the module's one SQL file, [SQL]), one each, which every statement calls (Law:
// IdentityPredicates.cut_spellings): identity.cut(k, user) is the instant at or below which a row of kind k of the user is dead ('S' a login row: a token,
// a browser session, a pending step, an open code; 'K' a key, a grant or a link: a disable is not in it, a key and a grant are refused while the user
// is disabled and work again after an enable; 'F' a second factor), identity.can_act(user), identity.can_login(user), identity.session_live(token, idle),
// identity.login_fresh(token, idle, w), identity.factor_on(user), identity.holds_credential(user, idle), identity.session_listed(session, idle) and
// identity.end_credentials(user, proof).

// marksOf are the marks each action of an administrator writes at its commit: the Hook sets each to the instant of the request (the trigger
// identity.mark_floor raises it above every row issued before it), whatever the body says.
var marksOf = map[string][]string{userActionDisable: {"sessions_valid_after"}, userActionEndSessions: {"sessions_valid_after"}, userActionResetFactors: {"factors_reset_at"}}

// asPerson runs fn in one [z0.Do] of the module's handler for the person id (the user the write is for): the module's Only writes pass, and the
// rows of the application judge the rest as that person's own. The module's confirmed facts ([userConfirms]) are not made so: they are
// the handler's own write, [z0.AsHandler], which needs no row.
func (m *Identity) asPerson(ctx context.Context, id string, fn func(tx z0.Tx) error) error {
	return z0.Do(ctx, z0.AsHandlerFor(m.self, z0.Principal{Actor: id, Kind: z0.KindPerson}), fn)
}

// actUser makes the action of the user id: the members named (a time as the instant of the Do).
func actUser(tx z0.Tx, id, action string, set map[string]any) error {
	_, err := tx.Action("user", id, action, set)
	return err
}

// stamp is a time as the RFC 3339 string a record member takes.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// instant is the instant of the Do as a member of a record.
func instant(tx z0.Tx) string { return stamp(z0.At(tx.Context())) }

// credentialsStamp is the instant a change of credentials stamps on the user (credentials_changed_at), in the Do of the change: after the instant of the
// Do, after the creation instant of every live key of the user and after the last write (updated_at: a consent is a create or a widen) of every live
// grant of the user, so that the verifier of a key (which refuses a key made at or before the stamp) and the readers of a grant (which use a grant only
// when it is newer than the stamp) stop everything of the user that the commit has, whatever the clock of the replica that made it. They are read through
// the Do's own transaction: a mint or a consent that commits in between makes a cycle of SERIALIZABLE and one of the two aborts and runs again. A module
// that is no provider has no grants table. The stamp only rises (Offboard: no path lowers credentials_changed_at): it is also above the cut it
// replaces, read in the same statement, so a stamp that a replica whose clock led set ahead of this instant is never lowered. And it is above the
// registration and the last use of every live passkey, instants of the database's clock, so none of before counts as one after it ([selCredential]).
// (identity.cut also reads factors_reset_at, as the law's stamp does; no live passkey is below it and issued_max reads each, so no test can tell it from
// credentials_changed_at alone.)
// Law: ResetFactors.row_lt_stamp
func (m *Identity) credentialsStamp(ctx context.Context, db queryer, userID string) (string, error) {
	var at time.Time
	err := db.QueryRow(ctx, `SELECT greatest($2::timestamptz, identity.issued_max($1::uuid), identity.cut('K', $1::uuid),
			(SELECT max(greatest(c.created_at, p.last_used_at)) FROM passkeys p JOIN passkey_credential c ON c.passkey_id = p.id WHERE p.user_id = $1::uuid AND p.deleted_at IS NULL))
		+ interval '1 microsecond'`, userID, z0.At(ctx)).Scan(&at)
	return stamp(at), err
}

// passwordStamp is the credentialsStamp of a new password that keeps the second factors, a reset of a proved address and a change by the person: each
// passkey live before the stamp is made live above it ([keepPasskeys]), HERE, before the action of the user raises the cut (after it none is live and
// none would be kept), so a factor is on without a break. From then on a passkey answers a second step, and signs in alone again once it has answered
// one ([selCredential]). None is spared: nothing tells the person's own from one that somebody else has added.
// Law: ResetFactors.facs_change
func (m *Identity) passwordStamp(dtx z0.Tx, userID string) (string, error) {
	stamp, err := m.credentialsStamp(dtx.Context(), platform.SQL(dtx), userID)
	if err == nil {
		_, err = platform.SQL(dtx).Exec(dtx.Context(), keepPasskeys, userID, stamp)
	}
	return stamp, err
}

// endCredentialsOf is the ONE end of a user's credentials, in the Do of a password reset and of the proof of an address: it stamps the user
// (credentials_changed_at, with set), makes the action of the user ONCE (a record is written once in a Do), revokes every token of the user and deletes
// the open codes (identity.end_credentials; for the proof of an address, proof, also the password and the authenticator), and deletes the
// user's keys, grants and links ([Identity.cutRows]; for a proof also the passkeys), all in that one transaction; the recovery codes go with the last factor. A reset of a proved address (proof
// false) keeps the second factors, the passkeys too ([Identity.passwordStamp]): a mailbox alone never passes one.
// Law: ResetFactors.reset_answers_second_step
func (m *Identity) endCredentialsOf(dtx z0.Tx, userID, action string, set map[string]any, proof bool) error {
	var stamp string
	var err error
	if proof {
		stamp, err = m.credentialsStamp(dtx.Context(), platform.SQL(dtx), userID)
	} else {
		stamp, err = m.passwordStamp(dtx, userID)
	}
	if err != nil {
		return err
	}
	if set == nil {
		set = map[string]any{}
	}
	set["credentials_changed_at"] = stamp
	if err = actUser(dtx, userID, action, set); err != nil {
		return err
	}
	if _, err = platform.SQL(dtx).Exec(dtx.Context(), `SELECT identity.end_credentials($1::uuid, $2)`, userID, proof); err != nil {
		return err
	}
	return m.cutRows(dtx, userID, proof)
}

// cutRows deletes, in the transaction of a cut (after its stamp), every key of the user (a pending one too), every link, every passkey (passkeys: the
// proof of an address and a factor reset; a new password keeps them, [Identity.passwordStamp]) and, for a provider, every
// grant, with the engine's set delete as the Do's authority, the module's handler: each judged by the rows for $request.handler = identity (the
// module's Needs), with its Hook and its outbox row, whatever their number. By the floor of the stamp (identity.issued_max) the user's rows and the rows
// at or below the cut are one set, so the cut leaves none live and the lists show none from its commit. A refusal of one (a row of the app, a Hook,
// a record that names one) fails the cut whole, its stamp included: a setup fault, which z0 logs as an error.
// Law: Offboard.cut_is_set_delete
func (m *Identity) cutRows(dtx z0.Tx, userID string, passkeys bool) error {
	// Law: Offboard.cut_all_or_nothing
	if _, err := dtx.DeleteWhere("api_key", z0.Eq("actor_id", userID)); err != nil {
		return err
	}
	if _, err := dtx.DeleteWhere("login_identity", z0.Eq("user_id", userID)); err != nil {
		return err
	}
	// the passkeys: each made at or below the cut by its floor, so none is the last way in that passkey_keeps_signin keeps (PK-14)
	if passkeys {
		if _, err := dtx.DeleteWhere("passkey", z0.Eq("user_id", userID)); err != nil {
			return err
		}
	}
	if !m.provider() {
		return nil // the grants are the provider's
	}
	// Law: Offboard.cut_ends_all
	_, err := endGrants(dtx, z0.Eq("actor_id", userID))
	return err
}

// errAtCut refuses the issue of a grant or a link stamped at or below its user's cut (cutK): it could never act, and a cut that commits first has
// deleted every row of the user, so it is not made.
var errAtCut = fmt.Errorf("identity: the issue is at or below its user's cut: %w", z0.ErrForbidden)

// refuseAtCut is the refusal of an issue of a grant (its create or its widen) or a link, in its own transaction: the instant of the Do (the stamp
// the engine writes) against the user's cut read from the user row in this transaction, never a cache, so a cut that commits between makes a cycle of
// SERIALIZABLE and one of the two aborts. The comparison is SQL's, on the stored precision.
// Law: Offboard.cut_inv
func refuseAtCut(dtx z0.Tx, userID string) error {
	var dead bool
	if err := platform.SQL(dtx).QueryRow(dtx.Context(), linkDead, z0.At(dtx.Context()), userID).Scan(&dead); err != nil {
		return err
	}
	if dead {
		return errAtCut
	}
	return nil
}

// Every statement that issues a login row (a pair of tokens, a browser session, a code, a second step, an enrolment) inserts only WHERE
// identity.can_login(user) (identity.can_act for client credentials, a machine's own) AND created_at > identity.cut('S', user), read in the transaction that inserts: a disable or a mark that commits between the read
// and the commit of the issue makes a cycle of SERIALIZABLE and one of the two aborts, and a row stamped at or below the mark (a replica whose clock lags)
// is not made. A statement that inserted no row was refused: [errCannotAct].
// Law: IdentityPredicates.listed_iff_live
// The control, a login issued at the cut: IdentityPredicates.login_at_cut_breaks.

// errCannotAct is an issue of a credential for a user who is disabled, gone, no person (a person's login) or cut at the instant of the issue.
var errCannotAct = errors.New("identity: the user is disabled, gone or no person, or the issue is at or below the user's mark: nothing was issued")

// wrote turns the answer of an issuing INSERT ... WHERE identity.can_act(...) into an error when it wrote no row.
// Law: Offboard.racing_issue_refused_or_revoked
func wrote(tag pgconn.CommandTag, err error) error {
	if err == nil && tag.RowsAffected() == 0 {
		return errCannotAct
	}
	return err
}

// NoRestore: a user that was deleted is not restored.
func (User) NoRestore() bool { return true }

// Hook keeps what the fields cannot: an address that [EmailKey] takes, as it gives it, on every write that sets or changes one, and a create with no credential change (Immutable lets a create set any member; mfa_confirmed_at is the database's, Generated). The rest is the engine's: the create and
// the actions are the module's alone (Only), the members of the module change only by those actions (Immutable); the last live owner is the
// database's (the trigger users_last_owner of identity.sql), so it holds whatever Hook an application gives. This Hook runs before that of an application that embeds User.
func (User) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch req.Op {
		case z0.OpCreate:
			if rec["credentials_changed_at"] != nil { // (no body names a mark: HookSet)
				return errors.New("a user is made with no credential change")
			}
		case z0.OpUpdate, z0.OpPatch:
			if marks, admin := marksOf[req.Action]; admin || req.Action == userActionEnable {
				now := z0.At(ctx) // the instant of the request, never the caller's: a body names none of the marks (HookSet)
				at := stamp(now)
				for _, f := range marks { // a mark only rises: one microsecond above the stored one when that is not before the instant
					t := now
					if old, ok := req.Old[f].(time.Time); ok && !old.Add(time.Microsecond).Before(t) {
						t = old.Add(time.Microsecond)
					}
					rec[f] = stamp(t)
				}
				switch {
				case req.Action == userActionEnable:
					rec["disabled_at"] = nil
				case req.Action == userActionDisable && req.Old["disabled_at"] == nil:
					rec["disabled_at"] = at
				case req.Action == userActionDisable:
					rec["disabled_at"] = timeString(req.Old["disabled_at"]) // an earlier disable keeps its instant
				}
				return nil
			}
			if rec["email"] == req.Old["email"] {
				return nil
			}
		default:
			return nil
		}
		if k, err := EmailKey(asString(rec["email"])); err != nil || rec["email"] != k {
			return errors.New("the address of a user is not one the module accepts")
		}
		return nil
	}
}

// timeString is a stored time as the RFC 3339 string a record member takes; any other value is returned as it is.
func timeString(v any) any {
	if t, ok := v.(time.Time); ok {
		return stamp(t)
	}
	return v
}

// asString is v when it is a string, else "".
func asString(v any) string { s, _ := v.(string); return s }

// same reports whether a member holds the same value before and after a write (a time by its instant, so a record sent back whole is not a change).
func same(a, b any) bool {
	if ta, ok := a.(time.Time); ok {
		tb, ok := b.(time.Time)
		return ok && ta.Equal(tb)
	}
	return a == b
}

// Account is a user as the module reads it.
type Account struct {
	ID              string
	Email           string // as [EmailKey] gives it
	EmailVerifiedAt *time.Time
	DisabledAt      *time.Time
	Person          bool // the kind: false for a client's actor ([Identity.CreateNonPerson])
	canLogin        bool // identity.can_login, as the login reads it
}

// EmailKey returns the match key of an address, or [ErrInvalidEmail]. The rule is the narrowest that is safe: an address of
// printable ASCII only, one @, a dot-atom local part of at most 64 characters that does not begin with a hyphen (the pattern of `mail.to` refuses it) and a domain of letters, digits and hyphens with at
// least two labels that core's z0.Email also takes (the key is stored in an Email field), at most 254 characters in all; the key is that address in ASCII lower case. So an address with a bidirectional
// control, a default-ignorable, zero-width or fullwidth character, a lookalike letter or any other non-ASCII rune is refused
// by construction, and two spellings of one key can differ in ASCII case only. Addresses with non-ASCII characters (internationalized
// email) are refused.
// ponytail: accept them when an application asks, with NFC and the classes above refused by the unicode tables.
func EmailKey(email string) (string, error) {
	if len(email) > maxEmail {
		return "", ErrInvalidEmail
	}
	at := strings.LastIndexByte(email, '@')
	if at < 1 || at > 64 || strings.Count(email, "@") != 1 {
		return "", ErrInvalidEmail
	}
	local, domain := email[:at], email[at+1:]
	if local[0] == '.' || local[0] == '-' || local[len(local)-1] == '.' || strings.Contains(local, "..") { // a leading hyphen is the mail's own rule: a Transport may hand the address to a command line
		return "", ErrInvalidEmail
	}
	for i := 0; i < len(local); i++ {
		if c := local[i]; !alnum(c) && strings.IndexByte("!#$%&'*+/=?^_`{|}~-.", c) < 0 {
			return "", ErrInvalidEmail
		}
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return "", ErrInvalidEmail
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", ErrInvalidEmail
		}
		for i := 0; i < len(l); i++ {
			if c := l[i]; !alnum(c) && c != '-' {
				return "", ErrInvalidEmail
			}
		}
	}
	if last := labels[len(labels)-1]; strings.Trim(last, "0123456789") == "" { // an IP address, not a name
		return "", ErrInvalidEmail
	}
	if _, err := idna.Lookup.ToASCII(domain); err != nil { // core's Email holds the domain to these rules (a label with hyphens at its 3rd and 4th place, a bad xn-- label): the key never names an address the user's own field would refuse
		return "", ErrInvalidEmail
	}
	return strings.ToLower(email), nil
}

// CreateUser makes a user with no password and returns it. verified true makes the user with a verified address: for an application
// that already knows it belongs to them (it sent the invitation, an administrator typed it). With false the user is unverified and
// cannot log in with a password (see [Config.AllowUnverifiedLogin]) until the address is verified. A user the application
// makes has no way to log in with a password until the reset flow sets one, which also verifies the address. It fills the system columns of the resource itself (a
// UUID v4 id, version 1, created_at and updated_at): the API reads such a row like any other. The write leaves the outbox rows of a create of
// the resource user, in one [z0.Do] of the module's handler for the principal of ctx (the new user itself when ctx has none): the module's row
// judges the create (a create is the module's alone, z0.Handler.Only), and the outbox rows of the create carry that actor. ctx must be the context of a request of the app (a handler's, a route's, a
// public path's, [z0.App.Context]), else the user is not made; never a Hook's (a [z0.Do] inside a Hook is refused: use a handler, a route or the
// context of the app). The owner the deploy declares is made by the declaration of the start (the OwnerResolve of [z0.Plugin]), through the engine too.
// ErrInvalidEmail is returned for an address [EmailKey] refuses, ErrEmailTaken for one a live user has.
func (m *Identity) CreateUser(ctx context.Context, email string, verified bool) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	return m.newUser(ctx, key, verified, true)
}

// CreateNonPerson makes a user who is no person and returns it: the actor of a client that signs in as itself (client_credentials, an agent or a
// service), the only user an oauth_client's actor_id may name. It never holds a person's login: no password, no code, no session, no passkey, no
// factor, no link, no invitation (identity.can_login), and a reset to its address answers as one to an address no account has. Its kind never
// changes. The create is made as [Identity.CreateUser]'s is, and the rows of user judge it with person false in the record: who may make one is
// theirs to say. Its address is the key of the account, never verified.
func (m *Identity) CreateNonPerson(ctx context.Context, email string) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	return m.newUser(ctx, key, false, false)
}

// newUser makes the user through the engine, as the principal of ctx (the new user itself when ctx has none), in one Do of the module's handler.
func (m *Identity) newUser(ctx context.Context, key string, verified, person bool) (Account, error) {
	newID := newUUID()
	p, ok := z0.PrincipalFrom(ctx)
	if !ok || p.Actor == "" {
		p = z0.Principal{Actor: newID, Kind: z0.KindPerson}
	}
	var id string
	var made bool
	err := z0.Do(ctx, z0.AsHandlerFor(m.self, p), func(tx z0.Tx) (e error) {
		id, made, e = createUser(tx, newID, key, verified, person, "")
		return e
	})
	if err != nil {
		return Account{}, err
	}
	if !made {
		return Account{}, ErrEmailTaken
	}
	a := Account{ID: id, Email: key, Person: person}
	if verified {
		now := z0.At(ctx)
		a.EmailVerifiedAt = &now
	}
	return a, nil
}

// createUser makes the user of an address key in tx through the engine when no user has the key, and says whether it did (id is then the new
// one, else the existing user's): the one create of the account's, sign-up's, the invitation's and the owner's resolve (each a person) and of
// [Identity.CreateNonPerson]. client is the door a sign-up came through (the provider's client_id, "" for none), kept on the row for ever: the
// verify of the address asks that client's mode again. Every sign-up through a client passes its client here, and no other path writes the column
// (Immutable; a user made another way has none, and its verify asks no client).
// Law: Accounts.self_has_door
func createUser(tx z0.Tx, id, key string, verified, person bool, client string) (gotID string, made bool, err error) {
	rec := map[string]any{"id": id, "email": key, "person": person}
	if verified {
		rec["email_verified_at"] = instant(tx)
	}
	if client != "" {
		rec["signup_client_id"] = client
	}
	return tx.CreateIfAbsentOn("user", "email", rec)
}

// account reads the user of a key and the stored hash ("" when there is none). ok is false for no user.
func (m *Identity) account(ctx context.Context, key string) (a Account, hash string, ok bool, err error) {
	err = m.serializable(ctx, true, func(tx pgx.Tx) error {
		a, hash, ok = Account{}, "", false
		e := tx.QueryRow(ctx, `SELECT u.id, u.email, u.email_verified_at, u.disabled_at, u.person, identity.can_login(u.id), coalesce(p.hash, '')
			FROM users u LEFT JOIN password p ON p.user_id = u.id AND p.deleted_at IS NULL
			WHERE u.email = $1 AND u.deleted_at IS NULL`, key).
			Scan(&a.ID, &a.Email, &a.EmailVerifiedAt, &a.DisabledAt, &a.Person, &a.canLogin, &hash)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		ok = e == nil
		return e
	})
	return a, hash, ok, err
}

// conflict says a unique or an exclusion constraint refused the write, still there after the one run again that runTransaction makes.
func conflict(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23P01")
}

// markVerified, in the handler's Do for the person userID (the action verify_email), sets email_verified_at of a user whose address is not verified yet (the
// caller read it so). Whatever credentials the user holds may be a stranger's (an account pre-hijack: signing up with another person's address), so,
// whatever they are, the password, the second factor (pending or on) and its recovery codes are deleted, every token of the user revoked and the open
// challenges deleted in the same transaction, the user is patched ONCE with the address verified and the instant of the credential change
// (credentials_changed_at; the Hook clears mfa_confirmed_at in that patch), and the keys, grants and links of the user are deleted
// ([Identity.endCredentialsOf]); a reset of an unverified address does the same before it sets the new password: the owner who proved the address
// sets a password of their own and logs in with no second step (the passkeys go too, [Identity.cutRows]). The one exception is signup: the proof made through the challenge the sign-up answered
// comes from the one who holds that challenge, who set the password, so only the address is verified.
// Law: IdentityPredicates.proofNew_clears_holds
func (m *Identity) markVerified(dtx z0.Tx, userID string, signup bool) error {
	at := instant(dtx)
	if signup {
		return actUser(dtx, userID, userActionVerifyEmail, map[string]any{"email_verified_at": at})
	}
	return m.endCredentialsOf(dtx, userID, userActionVerifyEmail, map[string]any{"email_verified_at": at}, true)
}

// deleteOpenCodes deletes the open challenges of a user, in tx: a change of password or of address end what a code of before could still do (a
// reset and the proof of an address do it in identity.end_credentials). A transaction that calls it locks the user's row (FOR NO KEY
// UPDATE) before anything else, so two of one user go one after the other: without it a proof holds its own code while the other
// writer, who holds what the proof writes next, deletes that code: a deadlock, found only after deadlock_timeout, which spends half
// the retry budget (409 contention under load). No code is kept for the client of a sign-up: the door is on the user's row (signup_client_id).
func deleteOpenCodes(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM otp WHERE user_id = $1 AND used_at IS NULL`, userID)
	return err
}

func alnum(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }
