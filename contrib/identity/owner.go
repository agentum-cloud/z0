// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// ownerKey is the key an owner of the declaration ([z0.WithOwnerLookup]: Z0_OWNER, `<app> init --owner`) is stored and compared by: an address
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

// ownerQuery is the user a key names (the condition is appended: by its address, or by its id), read in the declaration's transaction: its
// id, and whether it is disabled, unverified, and holds any credential (a password, a live token or session, a live key, a live link to another
// provider's sign-in, a confirmed second factor).
const ownerQuery = `
SELECT u.id::text, u.disabled_at IS NOT NULL, u.email_verified_at IS NULL,
	u.mfa_confirmed_at IS NOT NULL
	OR EXISTS (SELECT 1 FROM login_identities l WHERE l.user_id = u.id AND l.deleted_at IS NULL AND l.created_at > ` + cutKHead + `u.id` + cutTail + `)
	OR EXISTS (SELECT 1 FROM identity.password p WHERE p.user_id = u.id)
	OR EXISTS (SELECT 1 FROM identity.mfa f WHERE f.user_id = u.id AND f.confirmed_at > coalesce(u.factors_reset_at, '-infinity'))
	OR EXISTS (SELECT 1 FROM identity.token t WHERE t.actor = u.id AND t.revoked_at IS NULL AND t.expires_at > now())
	OR EXISTS (SELECT 1 FROM api_keys k WHERE k.actor::text = u.id::text AND k.deleted_at IS NULL)
FROM users u WHERE u.deleted_at IS NULL AND `

// resolveOwner is the resolve of [z0.WithOwnerLookup]: the id of the user key names, in the declaration's transaction, run only for a set
// never declared. An address no user has makes the user, unverified and with no password, through the engine as the module's handler (its
// create is the module's alone, judged by the rows in force and leaving its event): the person proves the address with an email code. A
// disabled user is refused, and so is one whose address is unverified while it holds a credential (a stranger who signed up with the
// address first keeps it once the person verifies: a pre-hijack). An id no user has, and a key that is neither, are kept as given, with a
// warning: an actor of another verifier, or a typo. No user can later take such an id (every create mints its own).
func (m *Module) resolveOwner(tx z0.Tx, key string) (string, error) {
	address := strings.Contains(key, "@")
	cond := "u.email_key = $1"
	switch {
	case address:
	case uuidShaped(key): // by the primary key: no scan of users, no relation-wide SIREAD lock
		cond = "u.id = $1::uuid"
	default:
		return keptOwner(key), nil
	}
	var id string
	var disabled, unverified, held bool
	err := tx.SQL().QueryRow(tx.Context(), ownerQuery+cond, key).Scan(&id, &disabled, &unverified, &held)
	switch {
	case errors.Is(err, pgx.ErrNoRows) && address:
		id, made, err := createUser(tx, newUUID(), key, key, false)
		if err == nil && !made {
			err = ErrEmailTaken
		}
		return id, err
	case errors.Is(err, pgx.ErrNoRows):
		return keptOwner(key), nil
	case err != nil:
		return "", err
	case disabled:
		return "", fmt.Errorf("user %s is disabled", id)
	case unverified && held:
		return "", fmt.Errorf("user %s holds a credential while its address is not verified (a pre-hijacked address?): verify the address, or name another owner", id)
	}
	return id, nil
}

// keptOwner is an owner key that names no user, kept as given (the actor id of another verifier, which z0 cannot see), and said on the log.
func keptOwner(key string) string {
	slog.Warn("identity: an owner names no user: kept as given (an actor of another verifier, or a typo?)", "owner", key)
	return key
}
