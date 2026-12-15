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

	"github.com/agentum-cloud/z0"
)

// User is the resource of the people who log in: the table public.users. Its create and its actions proof, change, confirm_factor and remove_factor
// (and the person's own and the administrator's factor_reset, [userOnly]) are made by the identity module alone (z0.Handler.Only): the engine refuses them to every other request
// whatever the rows say, so the API cannot make a user, verify an address, change it or confirm a factor. The password hash is not a column of it: it lives in identity.password.
//
// To add fields, embed it in a type of your own named User (the table is users): the type holds z0.Schema and identity.User,
// and its Fields method returns the fields of identity.User{} and yours (a type that declares its own Actions returns identity.User{}.Actions()
// with them). A type that embeds only identity.User is not found by "z0 generate", which looks for z0.Schema in the struct, and is left out of
// schema.All without a word.
type User struct{ z0.Schema }

// Actor: the id of a user is an actor's, so the API names none; the module draws it ([createUser]) and writes it as its own.
func (User) Actor() bool { return true }

// Fields: email is what the user typed; email_key is the match key (see [EmailKey]), the only column a lookup uses. The members of the module are
// Immutable (only its actions change them) or HookSet (the application's own SQL sets them).
func (User) Fields() []z0.Field {
	return []z0.Field{
		z0.String("email").MaxLen(maxEmail).Filter().Immutable().Comment("The address as the user typed it."),
		z0.String("email_key").MaxLen(maxEmail).Unique().Immutable().Comment("The address in lower case: what a login matches."),
		z0.Time("email_verified_at").Optional().Immutable(),
		z0.Time("disabled_at").Optional().Immutable().Comment("Set: the user cannot log in. The module's actions disable and enable set and clear it."),
		z0.Time("mfa_confirmed_at").Optional().HookSet().Comment("Set when a second factor is confirmed, empty when it is removed or reset: the Hook sets it on the actions confirm_factor and remove_factor, read-only to the API. A row of session reads it with count(user ...)."),
		z0.Int("recovery_left").Generated().Comment("How many recovery codes of the second factor are unused: kept by a trigger of the database; empty when none is left."),
		z0.Time("mfa_pending_until").Generated().Comment("The instant an enrolled and not yet confirmed authenticator stops waiting for its code (identity.mfa.confirm_ttl from the enrolment): kept by a trigger of the database; empty when no enrolment is half done. An instant that has passed means not pending: compare it with now."),
		z0.Time("mfa_locked_until").Generated().Comment("The instant the authenticator's codes stop being refused, after too many wrong ones: kept by a trigger of the database; empty when never locked. An instant that has passed means not locked: compare it with now (a recovery code clears it at once)."),
		z0.Time("credentials_changed_at").Optional().Immutable().Comment("The instant of the last change that ends the user's keys, consents and links (a password change or reset, the proof of an address that had a password): the module's, read-only. A key, a consent or a link made before it does not authenticate."),
		z0.Time("sessions_valid_after").Optional().Immutable().Comment("The instant of the last disable or end_sessions of the user, written at its commit: a login made at or before it (a token, a session, an open code) does not authenticate. Only rises."),
		z0.Time("factors_reset_at").Optional().Immutable().Comment("The instant of the last factor_reset of the user, written at its commit: a second factor confirmed, and a login, key or consent made, at or before it does not count. Only rises."),
	}
}

// Actions are the module's writes of a user: proof (a code proved: the address verified, and the instant of a credential change), change (the
// address swapped for the one a code proved), confirm_factor and remove_factor (a second factor confirmed or removed, the two Confirms); the
// person's own change_password, change_email, enrol_factor, regenerate_recovery, start_link and link, with end_other_sessions (overrides, judged by the rows); and the four an administrator does:
// end_sessions, disable and enable through core's route POST /users/{id}/{action}, no Only of the module, and factor_reset, the module's override
// ([Module.factorReset]), which deletes the factor, the codes, the keys, the grants and the links in its own transaction. The rows of the application
// judge the administrator of each (the age and the methods of the login, the kind, the scopes), an app with no row for one has it closed, and the Hook writes
// the marks at the commit ([marksOf]). The module's handler only deletes the open codes after it ([Module.collect]).
func (User) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("proof").Input("email_verified_at", "credentials_changed_at"),
		z0.Act("change").Input("email", "email_key", "email_verified_at"),
		z0.Act("confirm_factor").Comment("A second factor was confirmed with its first code: the Hook stamps mfa_confirmed_at. The module's route POST /users/{id}/confirm_factor (an override, Only) and the confirmation of a login's enrolment make it; it is a fact the module checked (Confirms), so no row judges it."),
		z0.Act("remove_factor").Comment("The second factor was removed, against a code or a recovery code: the Hook clears mfa_confirmed_at. The module's route POST /users/{id}/remove_factor (an override, Only); a fact the module checked (Confirms), so no row judges it."),
		z0.Act("enrol_factor").Comment("A person asked for a new authenticator: the module's route POST /users/{id}/enrol_factor (an override, Only), judged by the rows. The secret is answered once and is in no record."),
		z0.Act("regenerate_recovery").Comment("A person asked for new recovery codes, the old ones void: the module's route POST /users/{id}/regenerate_recovery (an override, Only), judged by the rows. The codes are answered once and are in no record."),
		z0.Act("end_sessions").Input("sessions_valid_after").Comment("An administrator ended every login of the user: tokens, sessions and open codes, not the keys and not the consents."),
		z0.Act("factor_reset").Input("factors_reset_at").Comment("An administrator removed the second factor and its recovery codes, a credential change: the keys, consents and links of before are deleted in the same transaction. The module's route POST /users/{id}/factor_reset (an override, Only), judged by the rows as the administrator."),
		z0.Act("disable").Input("disabled_at", "sessions_valid_after").Comment("An administrator disabled the user: every login ends for good, and the keys and consents are refused while the user is disabled."),
		z0.Act("enable").Input("disabled_at").Comment("An administrator enabled the user: the keys and consents work again, nothing that ended for good comes back."),
		z0.Act("end_other_sessions").Comment("A person ended every login of their own but the one they asked from: the module's route POST /users/{id}/end_other_sessions (an override, Only), judged by the rows."),
		z0.Act("start_link").Comment("A person asked for the nonce of a link to another provider's sign-in: the module's route POST /users/{id}/start_link (an override, Only), judged by the rows. The nonce is answered once."),
		z0.Act("link").Comment("A person linked another provider's sign-in to their account, with the nonce and the provider's proof: the module's route POST /users/{id}/link (an override, Only), judged by the rows. The module makes the login_identity."),
		z0.Act("change_password").Input("credentials_changed_at").Comment("A person set a new password for themselves: the module's route POST /users/{id}/change_password (an override, Only), judged by the rows. The password is in no record. It stamps credentials_changed_at, as a reset does: the person's keys, consents and links of before end."),
		z0.Act("change_email").Comment("A person asked to change their own address: the module's route POST /users/{id}/change_email (an override, Only), judged by the rows. The address changes later, by the change of a code that proved it."),
	}
}

// userConfirms are the actions of a user that record a fact the module checked itself, a code or a factor (z0.Handler.Confirms): its own write of
// them needs no row of the application.
var userConfirms = []z0.Need{{Resource: "user", Op: "proof"}, {Resource: "user", Op: "change"}, {Resource: "user", Op: "confirm_factor"}, {Resource: "user", Op: "remove_factor"}}

// userOnly are the writes of a user the module alone makes (z0.Handler.Only): the create, the actions of [userConfirms] and the overrides
// end_other_sessions, change_password, change_email, enrol_factor, regenerate_recovery, start_link and link, and the administrator's factor_reset. These are no confirmed
// fact: they are a person's acts, so the rows of the application judge them ($request.handler = identity; factor_reset's administrator first by
// the rows of the action itself, which the override asks with z0.Allowed).
var userOnly = append([]z0.Need{{Resource: "user", Op: z0.OpCreate}, {Resource: "user", Op: "end_other_sessions"}, {Resource: "user", Op: "change_password"}, {Resource: "user", Op: "change_email"},
	{Resource: "user", Op: "enrol_factor"}, {Resource: "user", Op: "regenerate_recovery"}, {Resource: "user", Op: "start_link"}, {Resource: "user", Op: "link"},
	{Resource: "user", Op: "factor_reset"}}, userConfirms...)

// cutS is the SQL scalar of the instant at or before which a login row (a token, a browser session, a pending step, an open code) of the user whose
// uuid is the expression id is dead: the later of the two marks. A row is live only when its instant is strictly above it. No mark is -infinity.
func cutS(id string) string { return cutSHead + id + cutTail }

// cutSHead, cutKHead and cutTail are the text of cutS and cutK, constants so a statement built of them stays a constant (z0vet's txonly
// reads a pool's SELECT only when its text is known).
const (
	cutSHead = `coalesce((SELECT greatest(cu.sessions_valid_after, cu.factors_reset_at) FROM users cu WHERE cu.id = `
	cutKHead = `coalesce((SELECT greatest(cu.credentials_changed_at, cu.factors_reset_at) FROM users cu WHERE cu.id = `
	cutTail  = `), '-infinity')`
)

// cutK is cutS for a key and a grant: the later of the last credential change and the last factor reset. A disable or end_sessions is not in it:
// a key and a grant are refused while the user is disabled (every use reads disabled_at) and work again after an enable.
func cutK(id string) string { return cutKHead + id + cutTail }

// cutF is cutS for a second factor: its last reset only.
func cutF(id string) string {
	return `coalesce((SELECT cu.factors_reset_at FROM users cu WHERE cu.id = ` + id + `), '-infinity')`
}

// confirmedLive is the condition on identity.mfa that its factor is confirmed after the last reset: a factor at or before factors_reset_at reads as none.
var confirmedLive = `confirmed_at IS NOT NULL AND confirmed_at > ` + cutF("user_id")

// recoveryLive is the condition on identity.recovery that the confirmed factor of the user $1 is live: the codes of a factor a reset ended are dead with it.
var recoveryLive = `EXISTS (SELECT 1 FROM identity.mfa WHERE user_id = $1 AND ` + confirmedLive + `)`

// marksOf are the marks each action of an administrator writes at its commit: the Hook sets each to the instant of the request (the trigger
// identity.mark_floor raises it above every row issued before it), whatever the body says.
var marksOf = map[string][]string{"disable": {"sessions_valid_after"}, "end_sessions": {"sessions_valid_after"}, "factor_reset": {"factors_reset_at"}}

// asPerson runs fn in one [z0.Do] of the module's handler for the person id (the user the write is for): the module's Only writes pass, and the
// rows of the application judge the rest as that person's own. The module's confirmed facts (proof, change, factor) are not made so: they are
// the module's own write, [z0.AsHandler], which needs no row.
func (m *Module) asPerson(ctx context.Context, id string, fn func(tx z0.Tx) error) error {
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
// that is no provider has no grants table.
func (m *Module) credentialsStamp(ctx context.Context, db queryer, userID string) (string, error) {
	var at time.Time
	err := db.QueryRow(ctx, `SELECT greatest($2::timestamptz, identity.issued_max($1::uuid)) + interval '1 microsecond'`, userID, z0.At(ctx)).Scan(&at)
	return stamp(at), err
}

// endCredentialsOf is the ONE end of a user's credentials, in the Do of a password reset and of the proof of an address that had a password: it stamps
// the user (credentials_changed_at, with set), makes the action of the user ONCE (a record is written once in a Do), revokes every token of the user,
// deletes the open codes and deletes the user's keys, grants and links ([Module.cutRows]), all in that one transaction.
func (m *Module) endCredentialsOf(dtx z0.Tx, userID, action string, set map[string]any) error {
	stamp, err := m.credentialsStamp(dtx.Context(), dtx.SQL(), userID)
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
	if err = revokeTokensOf(dtx.Context(), dtx.SQL(), userID); err != nil {
		return err
	}
	if err = deleteOpenCodes(dtx.Context(), dtx.SQL(), userID); err != nil {
		return err
	}
	return m.cutRows(dtx, userID)
}

// cutRows deletes, in the transaction of a cut (after its stamp), every key of the user (a pending one too), every link and, for a provider, every
// grant, with the engine's set delete as the Do's authority, the module's handler: each judged by the rows for $request.handler = identity (the
// module's Needs), with its Hook and its outbox row, whatever their number. By the floor of the stamp (identity.issued_max) the user's rows and the rows
// at or below the cut are one set, so the cut leaves none live and the lists show none from its commit. A refusal of one (a row of the app, a Hook,
// a record that names one) fails the cut whole, its stamp included: a setup fault, which z0 logs as an error.
// Law: Offboard.cut_is_set_delete, Offboard.cut_all_or_nothing, Offboard.cut_ends_all
func (m *Module) cutRows(dtx z0.Tx, userID string) error {
	if _, err := dtx.DeleteWhere("api_key", z0.Eq("actor_id", userID)); err != nil {
		return err
	}
	if _, err := dtx.DeleteWhere("login_identity", z0.Eq("user_id", userID)); err != nil {
		return err
	}
	if !m.provider() {
		return nil // the grants are the provider's
	}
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
	if err := dtx.SQL().QueryRow(dtx.Context(), linkDead, z0.At(dtx.Context()), userID).Scan(&dead); err != nil {
		return err
	}
	if dead {
		return errAtCut
	}
	return nil
}

// canActSQL is the ONE condition of every statement that issues a credential (a pair of tokens, a browser session, a code, a second step, an
// enrolment; the key's trigger identity.key_minter_check holds the same two tests): the user is neither disabled nor gone, read in the transaction
// that inserts, so a disable that commits between the read and the commit of the issue makes a cycle of SERIALIZABLE and one of the two aborts. actor is
// the parameter of the user ("$3"). A statement that inserted no row was refused: [errCannotAct].
func canActSQL(actor string) string {
	return `EXISTS (SELECT 1 FROM users WHERE id = ` + actor + `::uuid AND disabled_at IS NULL AND deleted_at IS NULL)`
}

// errCannotAct is an issue of a credential for a user who is disabled or gone.
var errCannotAct = errors.New("identity: the user is disabled or gone: nothing was issued")

// wrote turns the answer of an issuing INSERT ... WHERE canActSQL into an error when it wrote no row.
func wrote(tag pgconn.CommandTag, err error) error {
	if err == nil && tag.RowsAffected() == 0 {
		return errCannotAct
	}
	return err
}

// Hook keeps what the fields cannot: no restore of a deleted user, an address and its key kept together on every write that sets or changes them,
// and a create with no second factor and no credential change (Immutable lets a create set any member). The rest is the engine's: the create and
// the actions are the module's alone (Only), the members of the module change only by those actions (Immutable). An application that wraps this Hook must call it and keep its refusal.
func (User) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch req.Op {
		case z0.OpRestore:
			return errors.New("a user that was deleted is not restored")
		case z0.OpCreate:
			if rec["mfa_confirmed_at"] != nil || rec["credentials_changed_at"] != nil || rec["sessions_valid_after"] != nil || rec["factors_reset_at"] != nil {
				return errors.New("a user is made with no second factor, no credential change and no revocation mark")
			}
		case z0.OpUpdate, z0.OpPatch:
			switch req.Action { // the instant of the Do, never the caller's: the factor row of the same transaction holds the same one
			case "confirm_factor":
				rec["mfa_confirmed_at"] = stamp(z0.At(ctx))
				return nil
			case "remove_factor":
				rec["mfa_confirmed_at"] = nil
				return nil
			}
			if marks, admin := marksOf[req.Action]; admin || req.Action == "enable" {
				now := z0.At(ctx) // a body value is overwritten: the instant of the commit is the request's, never the caller's
				at := stamp(now)
				for _, f := range marks { // a mark only rises: one microsecond above the stored one when that is not before the instant
					t := now
					if old, ok := req.Old[f].(time.Time); ok && !old.Add(time.Microsecond).Before(t) {
						t = old.Add(time.Microsecond)
					}
					rec[f] = stamp(t)
				}
				switch {
				case req.Action == "enable":
					rec["disabled_at"] = nil
				case req.Action == "disable" && req.Old["disabled_at"] == nil:
					rec["disabled_at"] = at
				case req.Action == "disable":
					rec["disabled_at"] = timeString(req.Old["disabled_at"]) // an earlier disable keeps its instant
				}
				return nil
			}
			if rec["email"] == req.Old["email"] && rec["email_key"] == req.Old["email_key"] {
				return nil
			}
		default:
			return nil
		}
		if k, err := EmailKey(asString(rec["email"])); err != nil || rec["email_key"] != k {
			return errors.New("the address of a user is not its key")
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
	Email           string
	EmailKey        string
	EmailVerifiedAt *time.Time
	DisabledAt      *time.Time
}

// EmailKey returns the match key of an address, or [ErrInvalidEmail]. The rule is the narrowest that is safe: an address of
// printable ASCII only, one @, a dot-atom local part of at most 64 characters that does not begin with a hyphen (the pattern of `mail.to` refuses it) and a domain of letters, digits and hyphens with at
// least two labels, at most 254 characters in all; the key is that address in ASCII lower case. So an address with a bidirectional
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
// context of the app). A script with no app makes users with [AddUser], which writes as the operator
// through the engine; the owner the deploy declares is made by the declaration of the start ([z0.WithOwnerLookup]), through the engine too.
// ErrInvalidEmail is returned for an address [EmailKey] refuses, ErrEmailTaken for one a live user has.
func (m *Module) CreateUser(ctx context.Context, email string, verified bool) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	id, made, err := m.engineUser(ctx, email, key, verified)
	if err != nil {
		return Account{}, err
	}
	if !made {
		return Account{}, ErrEmailTaken
	}
	a := Account{ID: id, Email: email, EmailKey: key}
	if verified {
		now := z0.At(ctx)
		a.EmailVerifiedAt = &now
	}
	return a, nil
}

// engineUser makes the user through the engine, as the principal of ctx (the new user itself when ctx has none).
func (m *Module) engineUser(ctx context.Context, email, key string, verified bool) (id string, made bool, err error) {
	newID := newUUID()
	p, ok := z0.PrincipalFrom(ctx)
	if !ok || p.Actor == "" {
		p = z0.Principal{Actor: newID, Kind: z0.KindPerson}
	}
	err = z0.Do(ctx, z0.AsHandlerFor(m.self, p), func(tx z0.Tx) (e error) {
		id, made, e = createUser(tx, newID, email, key, verified)
		return e
	})
	return id, made, err
}

// createUser makes the user of an address key in tx through the engine when no user has the key, and says whether it did (id is then the new
// one, else the existing user's): the one create of the account's, sign-up's and the owner's resolve.
func createUser(tx z0.Tx, id, email, key string, verified bool) (gotID string, made bool, err error) {
	rec := map[string]any{"id": id, "email": email, "email_key": key}
	if verified {
		rec["email_verified_at"] = instant(tx)
	}
	return tx.CreateIfAbsentOn("user", "email_key", rec)
}

// account reads the user of a key and the stored hash ("" when there is none). ok is false for no user.
func (m *Module) account(ctx context.Context, key string) (a Account, hash string, ok bool, err error) {
	err = m.serializable(ctx, true, func(tx pgx.Tx) error {
		a, hash, ok = Account{}, "", false
		e := tx.QueryRow(ctx, `SELECT u.id, u.email, u.email_key, u.email_verified_at, u.disabled_at, coalesce(p.hash, '')
			FROM users u LEFT JOIN identity.password p ON p.user_id = u.id
			WHERE u.email_key = $1 AND u.deleted_at IS NULL`, key).
			Scan(&a.ID, &a.Email, &a.EmailKey, &a.EmailVerifiedAt, &a.DisabledAt, &hash)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		ok = e == nil
		return e
	})
	return a, hash, ok, err
}

// conflict says a unique or an exclusion constraint refused the write, still there after the one run again that z0.Serializable makes.
func conflict(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23P01")
}

// markVerified, in the module's Do for the person userID (the action proof), sets email_verified_at of a user whose address is not verified yet (the
// caller read it so). A password that was set before the address was verified may be a stranger's (an account pre-hijack: signing up with
// another person's address), so it is deleted and every token of the user revoked in the same transaction, and the user is patched ONCE with the
// address verified and the instant of the credential change (credentials_changed_at), and the keys, grants and links of the user are deleted in the same
// transaction ([Module.endCredentialsOf]): the owner who proved the address sets a password of their own. The one exception is
// signup: the proof made through the challenge the sign-up answered comes from the one who holds that challenge, who set the password, so only
// the address is verified. The open challenges of the user go too, as for a reset.
func (m *Module) markVerified(ctx context.Context, dtx z0.Tx, userID string, signup bool) error {
	at := instant(dtx)
	if signup {
		return actUser(dtx, userID, "proof", map[string]any{"email_verified_at": at})
	}
	if _, err := dtx.SQL().Exec(ctx, `DELETE FROM identity.password WHERE user_id = $1`, userID); err != nil {
		return err
	}
	return m.endCredentialsOf(dtx, userID, "proof", map[string]any{"email_verified_at": at})
}

// deleteOpenCodes deletes the open challenges of a user, in tx: a reset, a change of password or of address, and the proof of an address
// that was not verified, each end what a code of before could still do. A transaction that calls it locks the user's row (FOR NO KEY
// UPDATE) before anything else, so two of one user go one after the other: without it a proof holds its own code while the other
// writer, who holds what the proof writes next, deletes that code: a deadlock, found only after deadlock_timeout, which spends half
// the retry budget (409 contention under load).
func deleteOpenCodes(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM identity.otp WHERE user_id = $1 AND used_at IS NULL`, userID)
	return err
}

func alnum(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }
