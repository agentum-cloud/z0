// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// userActions are the actions of an administrator on a user (POST {Prefix}/users/{id}/{action}).
var userActions = []string{"end_sessions", "factor_reset", "disable", "enable"}

// userRoute serves POST {Prefix}/users/{id}/{action}; it reports whether the path is one of them. The caller is the
// access token of a login (as for the other routes of the module); what the administrator may do is the rows of the table of user, which judge
// the action as the module's own write for that principal (z0.AsHandlerFor): an app with no row for an action has it closed.
func (m *Module) userRoute(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, m.cfg.Prefix+"/users")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/") // "", the id, the action
	if len(parts) != 3 || parts[0] != "" || !slices.Contains(userActions, parts[2]) {
		return false
	}
	id, action := parts[1], parts[2]
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes POST", 0)
		return true
	}
	p, _, ok := bearer(w, r)
	if !ok {
		return true
	}
	if !uuidShape.MatchString(id) {
		problem(w, http.StatusNotFound, "not_found", "no such user", 0)
		return true
	}
	out, err := m.userAction(r.Context(), action, id)
	switch {
	case errors.Is(err, z0.ErrForbidden):
		m.event(r, "user_"+action, "denied", "admin", p.Actor, "user", id)
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let you do this to a user", 0)
	case errors.Is(err, z0.ErrNotFound):
		problem(w, http.StatusNotFound, "not_found", "no such user", 0)
	case err != nil:
		busy(w, "the action on the user could not be made", err)
	default:
		m.event(r, "user_"+action, "ok", "admin", p.Actor, "user", id)
		if action == "factor_reset" {
			m.tell(r, out, PurposeFactorReset)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
	return true
}

// userAction makes the action of the user id in ONE Do of the module for the principal of ctx, the administrator: the Only gate passes for the
// module, the rows judge the administrator, a refusal undoes everything, and the outbox rows carry the administrator as the actor. For
// factor_reset it returns the address of a user whose factor was removed (the one to tell; "" when there was none). A disable and a factor reset are credential changes (endCredentialsOf): the keys and grants
// that outlive the Do (more than keysPerDo) stopped authenticating at its commit and are deleted after it, as the module (endLeftKeys), whose own row
// judges those deletes, not the administrator's.
func (m *Module) userAction(ctx context.Context, action, id string) (out string, err error) {
	p, _ := z0.PrincipalFrom(ctx)
	err = z0.Do(ctx, z0.AsHandlerFor(m.self, p), func(tx z0.Tx) error {
		out = ""
		switch action {
		case "end_sessions":
			if e := actUser(tx, id, action, nil); e != nil {
				return e
			}
			return revokeTokensOf(tx.Context(), tx.SQL(), id)
		case "factor_reset":
			var address string
			switch e := tx.SQL().QueryRow(tx.Context(), `SELECT email FROM users WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&address); {
			case errors.Is(e, pgx.ErrNoRows):
				return z0.ErrNotFound
			case e != nil:
				return e
			}
			if _, e := tx.SQL().Exec(tx.Context(), `DELETE FROM identity.recovery WHERE user_id = $1`, id); e != nil {
				return e
			}
			tag, e := tx.SQL().Exec(tx.Context(), `DELETE FROM identity.mfa WHERE user_id = $1`, id)
			if e != nil {
				return e
			}
			if tag.RowsAffected() > 0 {
				out = address
			}
			return m.endCredentialsOf(tx, id, action, map[string]any{"mfa_confirmed_at": nil})
		case "disable":
			return m.endCredentialsOf(tx, id, action, map[string]any{"disabled_at": instant(tx)})
		default: // enable: nothing that ended comes back, the stamp stays
			return actUser(tx, id, action, map[string]any{"disabled_at": nil})
		}
	})
	if err == nil && (action == "disable" || action == "factor_reset") {
		m.endLeftKeys(ctx, id)
	}
	return out, err
}
