// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"strings"

	"github.com/agentum-cloud/z0"
)

// maxSessions is how many sessions the account page lists.
// ponytail: no paging; a person with 100 live sessions is the case to page.
const maxSessions = 100

// personCaller reads the caller of the sessions and second-factor routes: the access token of a person's login. A key, a token issued to
// an application and an agent are 403 (as in mint), the message naming what only a person has. The token itself is checked in the
// transaction of the route with tokenOf, so one revoked or expired in the database is a 401 there.
func personCaller(w http.ResponseWriter, r *http.Request, what string) (p z0.Principal, tokenID string, ok bool) {
	if p, tokenID, ok = bearer(w, r); !ok {
		return p, "", false
	}
	if p.Kind != z0.KindPerson {
		problem(w, http.StatusForbidden, "forbidden", "only a person's login has "+what, 0)
		return p, "", false
	}
	return p, tokenID, true
}

// endOtherSessions is the override of the action end_other_sessions of the user, POST /users/{id}/end_other_sessions: it ends every other login of
// the caller (every family of their tokens but the one of the access token, the pending steps of a login included, the keys and the consents of
// the applications not) in the one transaction of the Do that makes the action, and answers {"ended": n}, the number of live sessions it ended.
// The rows of the app judge the action ($request.handler = identity, the caller's own record): they stop it, never a brake. It asks no row of
// `session`, as no brake does (G3 Go-must 7). An id that is not the caller's is 404, a key or a token issued to an application 403
// (bearer), a login older than reauthWindow the 401 step-up (ASVS V7.5.2), checked in the Do's transaction, after the rows.
func (m *Module) endOtherSessions(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := bearer(w, r)
	if !ok {
		return
	}
	if !strings.EqualFold(r.PathValue("id"), p.Actor) { // the same answer for another's id and an unknown one
		problem(w, http.StatusNotFound, "not_found", "no such user", 0)
		return
	}
	ctx := r.Context()
	ended := 0
	if !m.callerTx(w, r, caller{id: p.Actor, tokenID: tokenID}, true, "the sessions could not be ended", z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		var err error
		if ended, err = revokeOthers(ctx, dtx.SQL(), p.Actor, t.family, false); err != nil {
			return nil, err
		}
		return nil, actUser(dtx, p.Actor, "end_other_sessions", nil)
	}) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ended": ended})
}
