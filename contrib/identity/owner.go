// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// ownerKey is the key an owner of the declaration (the OwnerKey of [z0.Plugin]: Z0_OWNER, `<app> init --owner`) is stored and compared by: an address
// (it holds an "@") by its match key ([EmailKey]), a UUID by its canonical lower-case form, anything else as given (the actor id of another
// verifier). So the set is keyed by the addresses, never by the ids they resolve to: a recreated account does not make an old set new.
func ownerKey(owner string) (string, error) {
	switch {
	case strings.Contains(owner, "@"):
		return EmailKey(owner)
	case uuidShaped(owner):
		return strings.ToLower(owner), nil
	}
	return owner, nil
}

// uuidShaped says s is a UUID in its 8-4-4-4-12 text form, in either case.
func uuidShaped(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case !strings.ContainsRune("0123456789abcdefABCDEF", c):
			return false
		}
	}
	return true
}

// ownerQuery is the user a key names (the condition is appended: by its address $1, or by its id), read in the declaration's transaction: its
// id, and whether it cannot act (disabled), is no person, is unverified, and holds a credential (identity.holds_credential, $2 the browser's idle
// limit: a password, a second factor that is on, a live session row, a live key, a live link to another provider's sign-in).
// Law: IdentityPredicates.owner_old_covers
const ownerQuery = `
SELECT u.id::text, NOT identity.can_act(u.id), NOT u.person, u.email_verified_at IS NULL, identity.holds_credential(u.id, $2)
FROM users u WHERE u.deleted_at IS NULL AND `

// resolveOwner is the OwnerResolve of [z0.Plugin]: the id of the user key names, in the declaration's transaction, run only for a set
// never declared. An address no user has makes the user, unverified and with no password, through the engine as the module's handler (its
// create is the module's alone, judged by the rows in force and leaving its event): the person proves the address with an email code. A
// disabled user is refused, so is a user who is not a person (G-O5: an owner signs in), and so is one whose address is unverified while it holds a credential (a stranger who signed up with the
// address first keeps it once the person verifies: a pre-hijack). An id no user has, and a key that is neither, are kept as given, with a
// warning: an actor of another verifier, or a typo. No user can later take such an id (every create mints its own).
func (m *Identity) resolveOwner(tx z0.Tx, key string) (string, error) {
	address := strings.Contains(key, "@")
	cond := "u.email = $1"
	switch {
	case address:
	case uuidShaped(key): // by the primary key: no scan of users, no relation-wide SIREAD lock
		cond = "u.id = $1::uuid"
	default:
		return keptOwner(key), nil
	}
	id, err := scanOwner(platform.SQL(tx).QueryRow(tx.Context(), ownerQuery+cond, key, m.idle(tx.Context())))
	switch {
	case errors.Is(err, pgx.ErrNoRows) && address:
		id, made, err := createUser(tx, newUUID(), key, false, true, "")
		if err == nil && !made {
			err = ErrEmailTaken
		}
		return id, err
	case errors.Is(err, pgx.ErrNoRows):
		return keptOwner(key), nil
	}
	return id, err
}

func scanOwner(row pgx.Row) (string, error) {
	var id string
	var disabled, machine, unverified, held bool
	err := row.Scan(&id, &disabled, &machine, &unverified, &held)
	switch {
	case err != nil:
		return "", err
	case disabled:
		return "", fmt.Errorf("user %s is disabled", id)
	case machine:
		// Law: Accounts.nonperson_owner_strands
		return "", fmt.Errorf("user %s is not a person (a client's actor): an owner signs in", id)
	case unverified && held:
		return "", fmt.Errorf("user %s holds a credential while its address is not verified (a pre-hijacked address?): verify the address, or name another owner", id)
	}
	return id, nil
}

// noLiveOwner says the owner set in force (the newest declaration's ids, z0_owner) names no user who can log in: its keys were all kept as given
// (an outside verifier's actors, a typo, a deleted id). A store where no set was ever declared answers false.
const noLiveOwner = `SELECT coalesce((SELECT NOT EXISTS (SELECT 1 FROM json_array_elements_text(o.ids::json) i(id) JOIN users u ON u.id::text = i.id WHERE identity.can_login(u.id))
	FROM "z0_owner" o ORDER BY o."at" DESC, o.id DESC LIMIT 1), false)`

// unprovedOwners is how many live persons of the owner set in force have not proved their address: an owner the declaration made, who has never
// signed in, say.
const unprovedOwners = `SELECT count(*) FROM (SELECT ids FROM "z0_owner" ORDER BY "at" DESC, id DESC LIMIT 1) o, json_array_elements_text(o.ids::json) i(id)
	JOIN users u ON u.id::text = i.id WHERE u.email_verified_at IS NULL AND identity.can_login(u.id)`

// warnNoOwner is the first step of the start: a warning when the owner set in force leaves no live person owner (no person of the set can sign
// in, so no disable or delete is ever refused as the last owner's, and nobody holds the owner's tables), and one while an owner has not proved their
// address, with the way in. The start goes on: an owner of another verifier is a choice, and a mail that does not arrive is mended while the app
// runs. A set never declared says nothing. No line names a person.
// Law: Accounts.kept_only_owners
func (m *Identity) warnNoOwner(ctx context.Context) error {
	var none bool
	if err := m.pool.QueryRow(ctx, noLiveOwner).Scan(&none); err != nil {
		return err
	}
	if none {
		slog.WarnContext(ctx, "identity: the owners declared (Z0_OWNER) name no live person: no owner of this app can sign in here")
	}
	var unproved int
	if err := m.pool.QueryRow(ctx, unprovedOwners).Scan(&unproved); err != nil {
		return err
	}
	if unproved > 0 {
		way := "POST " + m.cfg.Prefix + "/otp with the purpose reset, then " + m.cfg.Prefix + "/otp/verify with the code and a password"
		if m.provider() {
			way = "\"Forgot your password?\" on the sign-in page"
		}
		slog.WarnContext(ctx, "identity: an owner declared (Z0_OWNER) has not proved their email address yet. The way in is a code by mail and a password of their choice: "+way+
			". If no mail arrives, look at the mail plugin and its transport first", "owners", unproved)
	}
	return nil
}

// keptOwner is an owner key that names no user, kept as given (the actor id of another verifier, which z0 cannot see), and said on the log.
func keptOwner(key string) string {
	slog.Warn("identity: an owner names no user: kept as given (an actor of another verifier, or a typo?)", "owner", key)
	return key
}

// checkOwners runs after the ordered row locks and again before declaration commits.
// Law: Kinds.checked_twice
func (m *Identity) checkOwners(ctx context.Context, tx pgx.Tx, people map[string]string) error {
	for key, id := range people {
		if !uuidShaped(id) {
			continue
		}
		_, err := scanOwner(tx.QueryRow(ctx, ownerQuery+"u.id=$1::uuid AND ($3::text IS NULL OR u.email=$3)", id, m.idle(ctx), ownerAddress(key)))
		if errors.Is(err, pgx.ErrNoRows) && !strings.Contains(key, "@") {
			continue
		}
		if err != nil {
			return fmt.Errorf("owner %s changed during start: %w", id, err)
		}

	}
	return nil
}

func ownerAddress(key string) any {
	if strings.Contains(key, "@") {
		return key
	}
	return nil
}
