// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The credential-write check. A write of a person's own credential (a passkey's create or delete,
// enrol_authenticator, confirm_authenticator, remove_authenticator, regenerate_recovery_codes, change_password) is held by ONE function, credCheck,
// whatever the rows of the app say, inside the write's own transaction and at its commit: a client's token, an agent's, a key or another module never writes a person's
// credential, and a login from before a factor does not add or remove one. Its conditions:
//  1. a person acts with their own login, an access token or the browser session of a page: no client's token, no Via, no key, no handler; the login row it presents is read in the write's
//     transaction, live and the actor's;
//  2. the user of the row the write names (read from that row: the passkey's user_id of a DELETE, the user row of an action) is the actor; an
//     administrator removes a person's credentials only through reset_factors or end_sessions, judged by the rows;
//  3. that login is fresh (reauthWindow, or the current password given), and, when a factor of the user's set is on (identity.factor_on: the
//     authenticator and the passkeys), it used one (its amr holds mfa, read from the same login row);
//  4. a delete never leaves the user without a way to sign in: the trigger passkeys_keep_signin, read after the delete in the same transaction
//     (the passkey's DELETE is the one credential delete that removes a way in; the authenticator is a second factor only);
//  5. the authenticator has no DELETE: remove_authenticator alone removes it, against its code or a recovery code;
//  6. a notice follows: the factor added or removed (PurposeFactorAdded in add_passkey's transaction, PurposeFactorRemoved after a passkey's
//     DELETE, [Identity.collect]), and each new set of recovery codes, whoever drew it ([newSet]).

// credWrite is one credential write as the check reads it.
type credWrite struct {
	p        z0.Principal // the request's principal
	owner    string       // the user of the row the write names, read from that row
	live     bool         // the login row the principal presents was read live in the write's transaction, and is the actor's
	fresh    bool         // that login is within reauthWindow (or the current password proved the caller)
	mfa      bool         // that login's methods hold mfa
	factorOn bool         // a factor of the owner's set is on, read in the write's transaction
}

// The refusals of the check.
var (
	errNotOwnLogin = errors.New("identity: only a person's own login writes their credentials")
	errNotOwner    = errors.New("identity: a person writes only their own credentials")
	errLoginGone   = errors.New("identity: the login that asks is no longer live")
	errStaleLogin  = errors.New("identity: the login that asks is too old")
	errNeedsMFA    = errors.New("identity: a factor is on: the login that asks must have used one")
)

// credCheck is conditions 1 to 3 of the check (4 is the trigger's, 5 the routes', 6 the writers'). nil passes.
// Law: Passkey.cred_write_check
func credCheck(c credWrite) error {
	switch {
	case c.p.Kind != z0.KindPerson || c.p.Via != "" || !ownLogin(c.p) || fromClient(c.p) || c.p.Actor == "":
		return errNotOwnLogin
	case !strings.EqualFold(c.owner, c.p.Actor):
		return errNotOwner
	case !c.live:
		return errLoginGone
	case !c.fresh:
		return errStaleLogin
	case c.factorOn && !c.mfa:
		return errNeedsMFA
	}
	return nil
}

var (
	credForbidden    = &factorNo{http.StatusForbidden, "forbidden", "only a person's own login changes their credentials"}
	mfaLoginRequired = &factorNo{http.StatusForbidden, "mfa_login_required", "a second factor is on: this change needs a login with one"}
)

// credentialOK is the check for a write made through one of the module's overrides (callerTx), in dtx, the write's transaction: the login row
// is the token callerTx read live in it (tokenOf: its freshness and methods), the owner the user row the route names (c.id, the caller's own,
// locked), factor_on read here. It answers the refusal callerTx writes: a login too old is the step-up (callerStale).
func credentialOK(dtx z0.Tx, c caller, p z0.Principal, t tokenRow) (*factorNo, error) {
	var on bool
	if err := platform.SQL(dtx).QueryRow(dtx.Context(), `SELECT identity.factor_on($1)`, c.id).Scan(&on); err != nil {
		return nil, err
	}
	switch err := credCheck(credWrite{p: p, owner: c.id, live: true, fresh: t.fresh || c.viaCurrent, mfa: slices.Contains(t.amr, amrMFA), factorOn: on}); {
	case err == nil:
		return nil, nil
	case errors.Is(err, errStaleLogin):
		return callerStale, nil
	case errors.Is(err, errNeedsMFA):
		return mfaLoginRequired, nil
	default:
		return credForbidden, nil
	}
}
