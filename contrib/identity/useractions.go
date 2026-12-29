// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// collectedActions are the actions of an administrator the module's handler collects after: enable ends nothing, so it has no garbage.
var collectedActions = []string{userActionDisable, userActionEndSessions, userActionResetFactors}

// matchOffboard is the Match of the module's handler: a write of the resource user that is one of the actions it collects after, and a person's
// own delete of a passkey (no handler's: a cut's delete is told by the cut), which the person is told of; and the create of an invitation, whoever
// makes it, which is mailed (sendInvitation).
func matchOffboard(_ context.Context, r z0.Request) []string {
	switch {
	case r.Resource == "user" && slices.Contains(collectedActions, r.Action):
		return []string{r.Action}
	case r.Resource == "passkey" && r.Op == z0.OpDelete && r.Handler == "":
		return []string{"passkey_removed"}
	case r.Resource == "invitation" && r.Op == z0.OpCreate:
		return []string{"invited"}
	}
	return nil
}

// collect is the Func of the module's handler: the delivery of a back-channel logout (deliverLogout), the notice of a removed passkey, the mail of a new
// invitation, and for an
// action of an administrator on a user (disable, end_sessions or reset_factors), run after its commit
// (at least once). The action ended its credentials AT the commit, by the marks every verifier reads (sessions_valid_after, factors_reset_at), and the
// trigger users_cut_tokens revoked the tokens (and so ended the records of their sessions) in the same transaction; a factor reset deleted the factors,
// the recovery codes, the keys, the grants and the links in it too ([Identity.resetFactorsOf]). This only deletes the open codes under the marks, read now, never
// from the event's action, so a repeated, late or reordered delivery removes only what is dead at that moment and a newer code stays.
func (m *Identity) collect(ctx context.Context, _ http.Handler, e z0.Event) error {
	switch {
	case e.Resource == "passkey":
		return m.passkeyRemoved(ctx, e)
	case e.Resource == "invitation":
		return m.sendInvitation(ctx, e.RecordID)
	case e.Resource == "session" && e.Action == logoutAction: // a row identity.session_ended wrote: no engine write of session comes here
		return m.deliverLogout(ctx, e)
	}
	return z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
		_, err := platform.SQL(dtx).Exec(ctx, `DELETE FROM otp WHERE user_id = $1 AND used_at IS NULL AND created_at <= identity.cut('S', $1::uuid)`, e.RecordID)
		return err
	})
}

// resetFactors is the override of the action reset_factors of the user, POST /users/{id}/reset_factors: an administrator's (the request's principal, its
// login claims included). Core has asked the rows this action as the administrator before it calls this (z0.Route.AsksRows): an unknown user, and one
// the rows let them neither reset nor get, was its 404, and a no its 403 or the 401 of a step-up. One SERIALIZABLE Do of the module acting for the administrator (so the event and updated_by name them) asks the rows
// the same first (z0.Allowed in the module's own Do passes the claim: the rows judge the action as if no module
// claimed it, as the principal the request's verifier gave, with its login: ModuleWrite.only_owner_asks), for what changed in between.
// Allowed, the If-Match of the request must name the version of the record that this transaction reads ([versionFault]), as the control and the OpenAPI
// operation say: a press on an old page, or a second one after an answer that was lost, does not remove what the person has set up since. It takes no
// body: one that names a member is 400.
// Then [Identity.resetFactorsOf] makes the whole reset in
// that transaction; any refusal of its writes (a row of the app that refuses or hides from the module the delete of a key, a grant or a link) fails
// it whole, the mark included, answers 403 and is logged as an error (a setup fault). The person is told by a mail row of the same transaction,
// and a refused notice never rolls the reset back ([Identity.tellDo]). 204.
func (m *Identity) resetFactors(w http.ResponseWriter, r *http.Request) {
	p, ok := z0.PrincipalFrom(r.Context())
	if !ok {
		problem(w, http.StatusUnauthorized, "unauthorized", "a token is needed", 0)
		return
	}
	if _, ok := (z0.Body{}).Read(w, r); !ok { // nothing, or an empty object, as for an action of core's with no Input
		return
	}
	ctx := r.Context()
	var refused error
	var found bool
	var stale int // the status of an If-Match that does not name the version
	err := m.tellDo(ctx, z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, tell func(Message) error) error {
		refused, found, stale = nil, false, 0
		rec, live, err := dtx.Get("user", r.PathValue("id"))
		if err != nil || !live {
			return err
		}
		found = true
		switch refused = m.allowed(dtx.Context(), z0.Request{Resource: "user", Op: z0.OpPatch, Action: userActionResetFactors, Old: rec, New: map[string]any{}}, p); {
		case refused == nil:
			if stale = versionFault(r, rec); stale != 0 { // after the rows, as the engine orders them: a request that is refused learns no version
				return nil
			}
		case !errors.Is(refused, z0.ErrForbidden):
			return refused
		default: // refused since core asked, nothing written
			return nil
		}
		had, err := m.resetFactorsOf(dtx, asString(rec["id"]))
		if err != nil || !had {
			return err
		}
		return tell(Message{To: asString(rec["email"]), Purpose: PurposeFactorReset}) // in the reset's transaction; a refused notice runs it again without (tellDo)
	})
	switch {
	case errors.Is(err, z0.ErrForbidden), errors.Is(err, z0.ErrNotFound), z0.Code(err) != "": // the rows refused or hid a write of the module's own
		slog.Error("identity: the rows refused a write of the factor reset, so nothing was reset (a setup fault: the module's Needs give it these writes)", "user", r.PathValue("id"), "error", err)
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let the module reset the factor", 0)
	case err != nil:
		busy(w, "the factor could not be reset", err)
	case !found:
		problem(w, http.StatusNotFound, "not_found", "no such user", 0)
	case refused != nil:
		if !z0.WriteInsufficientScope(w, r, refused) {
			problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let you do this", 0)
		}
	case stale == http.StatusPreconditionRequired:
		problem(w, stale, "precondition_required", "a write names the version it read, and no option turns this off: read the record, send its ETag as If-Match (* is not accepted)", 0)
	case stale != 0:
		problem(w, stale, "precondition_failed", "the record changed since the If-Match version; fetch it again", 0)
	default:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}

// versionFault is the status that refuses the If-Match of r on the record rec: 428 for none and for *, 412 for anything that is not one entity-tag of
// the version of rec (`"7"`, or `"7.z0"` of a hypermedia document), and 0 for one that is.
func versionFault(r *http.Request, rec map[string]any) int {
	version := fmt.Sprint(rec["version"])
	switch strings.TrimSpace(strings.Join(r.Header.Values("If-Match"), ",")) {
	case "", "*":
		return http.StatusPreconditionRequired
	case `"` + version + `"`, `"` + version + `.z0"`:
		return 0
	}
	return http.StatusPreconditionFailed
}

// resetFactorsOf is the whole factor reset of the user id in dtx, the transaction of the action: the action (the Hook raises factors_reset_at above
// every row of the user), then the authenticator deleted, then the user's keys, grants and links ([Identity.cutRows]); the recovery codes go
// with the last factor (identity.mfa_summary). The user row is
// written first: the triggers of mfa and recovery write it too, so every writer of a user's factor takes it first (lockUser). It
// says whether the user had a factor (an enrolment of the authenticator, or a factor on: the authenticator or a passkey): the person is told then.
// The passkeys go with the keys, the grants and the links (cutRows), each below the cut by its floor.
// Law: Offboard.cut_is_set_delete
func (m *Identity) resetFactorsOf(dtx z0.Tx, id string) (had bool, err error) {
	if err = platform.SQL(dtx).QueryRow(dtx.Context(), `SELECT identity.factor_on($1) OR EXISTS (SELECT 1 FROM mfa WHERE user_id = $1)`, id).Scan(&had); err != nil {
		return false, err
	}
	if err = actUser(dtx, id, userActionResetFactors, nil); err != nil {
		return false, err
	}
	if _, err = platform.SQL(dtx).Exec(dtx.Context(), `DELETE FROM mfa WHERE user_id = $1`, id); err != nil {
		return false, err
	}
	// Law: Offboard.cut_all_or_nothing
	return had, m.cutRows(dtx, id, true)
}
