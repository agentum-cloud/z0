// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
)

// User is the resource of the people who log in: the table public.users. The module writes it through its own pool (see
// [Module.CreateUser]); the policy lets a user read their own record and nothing else, and refuses every write, so the API
// cannot make, change or list users. The password hash is not a column of it: it lives in identity.password.
//
// To add fields, embed it in a type of your own named User (the table is users): the type holds z0.Schema and identity.User,
// and its Fields method returns the fields of identity.User{} and yours. A type that embeds only identity.User is not found by
// "z0 generate", which looks for z0.Schema in the struct, and is left out of schema.All without a word.
type User struct{ z0.Schema }

// Fields: email is what the user typed; email_key is the match key (see [EmailKey]), the only column a lookup uses.
func (User) Fields() []z0.Field {
	return []z0.Field{
		z0.String("email").MaxLen(254).Filter().Comment("The address as the user typed it."),
		z0.String("email_key").MaxLen(254).Unique().Comment("The address in lower case: what a login matches."),
		z0.Time("email_verified_at").Optional(),
		z0.Time("disabled_at").Optional().Comment("Set: the user cannot log in."),
		z0.String("external_id").MaxLen(255).Unique().Optional().Comment("The id of this user in another system: set by the application's own SQL, read-only to the API."),
		z0.Time("mfa_confirmed_at").Optional().Comment("Set when a second factor is confirmed, empty when it is removed or reset: the module's, read-only. A row of session reads it with count(user ...)."),
		z0.Time("credentials_changed_at").Optional().Comment("The instant of the last change that ends the user's keys (a password reset, the proof of an address that had a password): the module's, read-only. A key made before it does not authenticate."),
	}
}

// userWriteKey is the context key of the module's writes of a user as the person: its value is a [userWrite]. Only the module sets it, around
// the Do of a sign-up or a CreateUser, so a request of the API never carries it, whatever rows the application wrote for the person.
type userWriteKey struct{}

// userPurpose is what a person's write of a user is for: the Hook admits the members of that purpose and no others.
type userPurpose string

const (
	writeSignup userPurpose = "signup" // the new user makes itself: no verification
	writeCreate userPurpose = "create" // CreateUser: the application makes a user, verified or not
	writeProof  userPurpose = "proof"  // a code proved (verify, reset): the address verified and the instant of a credential change
	writeChange userPurpose = "change" // the address swapped for the one a code proved
	writeFactor userPurpose = "factor" // a second factor confirmed or removed
	writeReset  userPurpose = "reset"  // the operator removes the second factor of any user ([ResetSecondFactor]): the one purpose of another user's record
)

// members are the members of a user a patch of the purpose may change (the Hook keeps every other frozen).
var members = map[userPurpose][]string{
	writeProof:  {"email_verified_at", "credentials_changed_at"},
	writeChange: {"email", "email_key", "email_verified_at"},
	writeFactor: {"mfa_confirmed_at"},
	writeReset:  {"mfa_confirmed_at"},
}

// userWrite is the value of [userWriteKey]: the purpose and the actor the write is for (the Hook refuses a request of another actor, and a
// patch of another user's record).
type userWrite struct {
	purpose userPurpose
	actor   string
}

// asPerson runs fn in one [z0.Do] as the person id (the user the write is for), under the Hook's key of purpose: the rows of the application judge
// every write of fn as that person's own, and the Hook admits the members of the purpose and no others.
func (m *Module) asPerson(ctx context.Context, purpose userPurpose, id string, fn func(tx z0.Tx) error) error {
	return z0.Do(withUserWrite(ctx, purpose, id), z0.As(z0.Principal{Actor: id, Kind: z0.KindPerson}), fn)
}

// patchUser patches the user id as the person of the Do: the members named (a time as the instant of the Do).
func patchUser(tx z0.Tx, id string, set map[string]any) error {
	_, err := tx.Patch("user", id, set)
	return err
}

// instant is the instant of the Do as a member of a record.
func instant(tx z0.Tx) string { return z0.At(tx.Context()).UTC().Format(time.RFC3339Nano) }

// credentialsStamp is the instant a change of credentials stamps on the user (credentials_changed_at), in the Do of the change: after the instant of the
// Do and after the creation instant of every live key of the user, so that the verifier of a key (which refuses a key made at or before the stamp) stops
// every key of the user that the commit has, whatever the clock of the replica that made it. The keys are read through the Do's own transaction: a mint
// that commits in between makes a cycle of SERIALIZABLE and one of the two aborts and runs again.
func credentialsStamp(dtx z0.Tx, userID string) (string, error) {
	var at time.Time
	err := dtx.SQL().QueryRow(dtx.Context(), `SELECT greatest($2::timestamptz, coalesce(max(created_at), $2::timestamptz)) + interval '1 microsecond'
		FROM api_keys WHERE actor = $1 AND deleted_at IS NULL`, userID, z0.At(dtx.Context())).Scan(&at)
	return at.UTC().Format(time.RFC3339Nano), err
}

// withUserWrite is ctx marked for the Do of a person's write of a user of purpose, for actor.
func withUserWrite(ctx context.Context, purpose userPurpose, actor string) context.Context {
	return context.WithValue(ctx, userWriteKey{}, userWrite{purpose, actor})
}

// Hook keeps the members of an account to the module: no write through the API changes email, email_key, email_verified_at, disabled_at,
// external_id, mfa_confirmed_at or credentials_changed_at (the address changes at POST {Prefix}/email, an address is verified by a code, a second
// factor is confirmed and removed at {Prefix}/mfa, and the instant of a credential change is stamped by a password reset and by the proof of an
// address that was not verified, each as the person of the record under the module's key; an account is disabled and an external id is set by the
// application's own SQL, no purpose frees them), and none restores a deleted user, whoever rules the users. The module's own writes of the person
// (a sign-up, CreateUser, a code proved, a factor) pass the rows of the person and then this Hook only under the context key it sets around its Do,
// for the actor of the request, for that person's own record and for the purpose of the write: a person's direct POST or PATCH of a user is refused
// whatever the rows say, and so is the same write of an agent that acts for the person or of a flow step, which are requests of the API. The key's
// type is unexported: no code outside this package makes one. A create must carry the key of its address, no second factor, credential change or
// external id, and no verification unless it is CreateUser's. Members an application adds are open to the rows. An application that wraps this
// Hook must call it and keep its refusal: a Hook that does not call it drops the guard, and the start of the app refuses it (it patches a probe
// user, in a transaction that is rolled back, with each member above and no key, naming the member the Hook admits).
func (User) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if err := notTheOperator(ctx, req); err != nil {
			return err
		}
		w, keyed := ctx.Value(userWriteKey{}).(userWrite)
		keyed = keyed && w.actor != "" && req.Actor == w.actor
		switch req.Op {
		case z0.OpCreate:
			email, _ := rec["email"].(string)
			key, err := EmailKey(email)
			if err != nil || rec["email_key"] != key || rec["mfa_confirmed_at"] != nil || rec["credentials_changed_at"] != nil || rec["external_id"] != nil || !keyed ||
				(w.purpose != writeSignup && w.purpose != writeCreate) || (rec["email_verified_at"] != nil && w.purpose != writeCreate) {
				return errors.New("a user is made by the identity module")
			}
		case z0.OpRestore:
			return errors.New("a user that was deleted is not restored")
		case z0.OpUpdate, z0.OpPatch:
			var free []string                                               // the members this write is for: the module's key, for the person's own record only
			if keyed && (rec["id"] == w.actor || w.purpose == writeReset) { // the operator's reset is for the record of another
				free = members[w.purpose]
			}
			if slices.Contains(free, "email_key") {
				if k, err := EmailKey(asString(rec["email"])); err != nil || rec["email_key"] != k {
					return errors.New("the address of a user is changed to one that is not its key")
				}
			}
			for _, f := range frozenMembers {
				if !slices.Contains(free, f) && !same(req.Old[f], rec[f]) {
					return errors.New("the member " + f + " of a user does not change")
				}
			}
		}
		return nil
	}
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
// printable ASCII only, one @, a dot-atom local part of at most 64 characters and a domain of letters, digits and hyphens with at
// least two labels, at most 254 characters in all; the key is that address in ASCII lower case. So an address with a bidirectional
// control, a default-ignorable, zero-width or fullwidth character, a lookalike letter or any other non-ASCII rune is refused
// by construction, and two spellings of one key can differ in ASCII case only. Addresses with non-ASCII characters (internationalized
// email) are refused.
// ponytail: accept them when an application asks, with NFC and the classes above refused by the unicode tables.
func EmailKey(email string) (string, error) {
	if len(email) > 254 {
		return "", ErrInvalidEmail
	}
	at := strings.LastIndexByte(email, '@')
	if at < 1 || at > 64 || strings.Count(email, "@") != 1 {
		return "", ErrInvalidEmail
	}
	local, domain := email[:at], email[at+1:]
	if local[0] == '.' || local[len(local)-1] == '.' || strings.Contains(local, "..") {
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

// insertUser is the bootstrap's one statement (`init --owner`: the first owner, made before any table of rows is in force, so no row can judge
// the create, and no app runs, so no engine): it makes the user only while the users table has no row at all (WHERE NOT EXISTS, in the one
// transaction of [Module.insertUser], which is SERIALIZABLE), and for a taken key nothing (ON CONFLICT DO NOTHING). $3 says the address is
// already verified. The user has no creator and leaves no outbox row. It reports whether a user was made. Every other write of a user the
// command line makes goes through the engine as the operator ([AddUser]).
const insertUser = `
INSERT INTO users (id, version, created_at, updated_at, email, email_key, email_verified_at)
SELECT gen_random_uuid(), 1, now(), now(), $1, $2, CASE WHEN $3 THEN now() END
WHERE NOT EXISTS (SELECT 1 FROM users)
ON CONFLICT DO NOTHING
RETURNING id`

// errOwnerNotFirst is what `init --owner` returns for an address no user has when users exist already: the first owner is the one user the
// command makes with no row to judge it, so it makes none after the first; name a user that exists (their address or id). The loser of two
// `init --owner` runs at once gets it too (the winner's user exists when it asks again), so it says another owner was created first.
var errOwnerNotFirst = errors.New("identity: init --owner makes a user only while there are no users at all (another owner was created first, or users exist already); name an existing user by address or id (users are made with z0identity user add, which the rows of the application judge)")

// CreateUser makes a user with no password and returns it. verified true makes the user with a verified address: for an application
// that already knows it belongs to them (it sent the invitation, an administrator typed it). With false the user is unverified and
// cannot log in with a password (see [Config.AllowUnverifiedLogin]) until the address is verified. A user the application
// makes has no way to log in with a password until the reset flow sets one, which also verifies the address. It fills the system columns of the resource itself (a
// UUID v4 id, version 1, created_at and updated_at): the API reads such a row like any other. The write leaves the outbox rows of a create of
// the resource user, in one [z0.Do] as the principal of ctx (the new user itself when ctx has none): the rows of the application for that
// principal judge the create (an application that does not let it create a user gets [z0.ErrForbidden]), the Hook of User admits it under the
// module's key, and the outbox rows of the create carry that actor. ctx must be the context of a request of the app (a handler's, a route's, a
// public path's, [z0.App.Context]), else the user is not made; never a Hook's (a [z0.Do] inside a Hook is refused: use a handler, a route or the
// context of the app). A script with no app makes users with [AddUser], which writes as the operator
// through the engine, and `init --owner`, which makes the first user only and leaves no event.
// ErrInvalidEmail is returned for an address [EmailKey] refuses, ErrEmailTaken for one a live user has.
func (m *Module) CreateUser(ctx context.Context, email string, verified bool) (Account, error) {
	return m.createUser(ctx, email, verified, true)
}

// createUser is CreateUser; event false is the script's statement (`init --owner`: the first owner is made before any handler can match, and
// there is no app in its context).
func (m *Module) createUser(ctx context.Context, email string, verified, event bool) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	var id string
	var made bool
	if !event {
		id, made, err = m.insertUser(ctx, email, key, verified)
		if err == nil && !made {
			return Account{}, errOwnerNotFirst
		}
	} else {
		id, made, err = m.engineUser(ctx, email, key, verified)
	}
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
	err = z0.Do(withUserWrite(ctx, writeCreate, p.Actor), z0.As(p), func(tx z0.Tx) error {
		rec := map[string]any{"id": newID, "email": email, "email_key": key}
		if verified {
			rec["email_verified_at"] = z0.At(tx.Context()).UTC().Format(time.RFC3339Nano)
		}
		var e error
		id, made, e = tx.CreateIfAbsentOn("user", "email_key", rec)
		return e
	})
	return id, made, err
}

// insertUser makes the first user by the bootstrap's statement, with no engine: `init --owner`, the one named exception of the analyzer
// that finds a write of a resource that goes round the engine (internal/z0vet/wrote), for the reason on [insertUser].
func (m *Module) insertUser(ctx context.Context, email, key string, verified bool) (id string, made bool, err error) {
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		id, made = "", false
		e := tx.QueryRow(ctx, insertUser, email, key, verified).Scan(&id)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		made = e == nil
		return e
	})
	return id, made, err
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

// markVerified, in the Do of the person userID (key [writeProof]), sets email_verified_at of a user whose address is not verified yet (the
// caller read it so). A password that was set before the address was verified may be a stranger's (an account pre-hijack: signing up with
// another person's address), so it is deleted and every token of the user revoked in the same transaction, and the user is patched ONCE with the
// address verified and the instant of the credential change (credentials_changed_at: every key made before it stops authenticating at the commit; the
// keys are deleted after it, see [Module.endLeftKeys]): the owner who proved the address sets a password of their own. The one exception is
// signup: the proof made through the challenge the sign-up answered comes from the one who holds that challenge, who set the password, so only
// the address is verified. The open challenges of the user go too, as for a reset.
func (m *Module) markVerified(ctx context.Context, dtx z0.Tx, userID string, signup bool) error {
	at := instant(dtx)
	if signup {
		return patchUser(dtx, userID, map[string]any{"email_verified_at": at})
	}
	stamp, err := credentialsStamp(dtx, userID)
	if err != nil {
		return err
	}
	if err := patchUser(dtx, userID, map[string]any{"email_verified_at": at, "credentials_changed_at": stamp}); err != nil {
		return err
	}
	tx := dtx.SQL()
	if _, err := tx.Exec(ctx, `DELETE FROM identity.password WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if err := revokeTokensOf(ctx, tx, userID); err != nil {
		return err
	}
	return deleteOpenCodes(ctx, tx, userID)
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
