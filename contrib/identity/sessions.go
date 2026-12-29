// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// maxSessions is how many sessions the account page lists.
// ponytail: no paging; a person with 100 live sessions is the case to page.
const maxSessions = 100

// endOtherSessions is the override of the action end_other_sessions of the user, POST /users/{id}/end_other_sessions: it ends every other login of
// the caller (every family of their tokens but the one of the access token, the pending steps of a login included, the keys and the consents of
// the applications not) in the one transaction of the Do that makes the action, and answers {"ended": n}, the number of live sessions it ended.
// The rows of the app judge the action ($request.handler = identity, the caller's own record): they stop it, never a brake. It asks no row of
// `session`, as no brake does. An id that is not the caller's is 404, a key or a token issued to an application 403
// ([callerWithAccessToken]), a login older than reauthWindow the 401 step-up (ASVS V7.5.2), checked in the Do's transaction, after the rows.
func (m *Identity) endOtherSessions(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := callerOnSelf(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	ended := 0
	if done, _ := m.callerTx(w, r, caller{id: p.Actor, tokenID: tokenID}, true, "the sessions could not be ended", z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		var err error
		if ended, err = revokeOthers(ctx, platform.SQL(dtx), p.Actor, t.family, m.idle(ctx)); err != nil {
			return nil, err
		}
		return nil, actUser(dtx, p.Actor, userActionEndOtherSessions, nil)
	}); !done {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ended": ended})
}
