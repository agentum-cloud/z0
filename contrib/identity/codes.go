// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// The SQLSTATEs of the RAISEs of identity.sql, one each: the class Z0 of a plugin's rule, which core answers as a refusal
// of the database (422 database_refused, the message as the rule wrote it, no value of the row) and the module reads by its code, never by its text.
// They are SQLSTATEs of the module, not problem codes of the API (the client's stable code is database_refused, the one internal/rest lists), so
// none is named code*: internal/rest's TestTheCodesAreOneList walks the constants of that name.
const (
	ruleMinterGone               = "Z0I01" // key_minter_check: the minting token is ended, expired, another user's or no login's
	ruleKeyAtCut                 = "Z0I02" // key_minter_check: the key is stamped at or below its user's cut K
	ruleLastSignIn               = "Z0I03" // passkey_keeps_signin: the delete of a live passkey leaves its user no way to sign in
	ruleSessionKept              = "Z0I04" // session_kept: a session record that has not ended is removed
	ruleSigningKeyDeleted        = "Z0S01" // signing_key_life: a key row is deleted
	ruleSigningKeySoftDelete     = "Z0S02" // signing_key_life: a key row is soft-deleted
	ruleSigningKeyShape          = "Z0S03" // signing_key_life: an algorithm, a status or a published_until that is not one
	ruleSigningKeyFixed          = "Z0S04" // signing_key_life: the id, the algorithm, the public key or not_before changes
	ruleSigningKeyPublishedUntil = "Z0S05" // signing_key_life: a published_until that was set changes
	ruleSigningKeyBack           = "Z0S06" // signing_key_life: a status goes back
	ruleSigningKeyNotPublished   = "Z0S07" // signing_key_life: a next key becomes active before it was published for the JWKS max-age
)

// ruleCodes are the SQLSTATEs above: the one list a test of each walks.
var ruleCodes = []string{ruleMinterGone, ruleKeyAtCut, ruleLastSignIn, ruleSessionKept, ruleSigningKeyDeleted, ruleSigningKeySoftDelete, ruleSigningKeyShape, ruleSigningKeyFixed, ruleSigningKeyPublishedUntil, ruleSigningKeyBack, ruleSigningKeyNotPublished}

// ruleCode is the SQLSTATE of the rule of identity.sql that refused err, and its message; "" when no rule of the module did.
func ruleCode(err error) (code, msg string) {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && strings.HasPrefix(pe.Code, "Z0") {
		return pe.Code, pe.Message
	}
	return "", ""
}
