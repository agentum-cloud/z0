// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// maxSessions is how many sessions GET {Prefix}/sessions lists.
// ponytail: no paging; a person with 100 live sessions is the case to page.
const maxSessions = 100

// uuidShape is the text PostgreSQL prints for a uuid; any other id is the same 404 as an unknown one.
var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// A session is the family of tokens of one login, read from identity.token: nothing is stored about the client (no address, no user agent).
// One liveness for the list and for DELETE: a family is live while any of its tokens, access or refresh, is neither revoked nor expired.
const (
	liveToken   = `revoked_at IS NULL AND expires_at > now()` // #nosec G101 -- a SQL condition, not a credential
	sessionsSQL = `SELECT family::text, min(created_at), coalesce(max(used_at), min(created_at)), min(auth_time), amr,
		max(expires_at) FILTER (WHERE ` + liveToken + `)
	FROM identity.token WHERE actor = $1 AND client_id IS NULL AND kind IN ('access', 'refresh')
	GROUP BY family, amr
	HAVING bool_or(` + liveToken + `)
	ORDER BY min(created_at) DESC LIMIT $2`
	ownsLiveSession = `SELECT EXISTS (SELECT 1 FROM identity.token WHERE family = $1 AND actor = $2 AND client_id IS NULL AND kind IN ('access', 'refresh') AND ` + liveToken + `)`
)

type session struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	AuthTime   time.Time `json:"auth_time"`
	AMR        []string  `json:"amr"`
	ExpiresAt  time.Time `json:"expires_at"`
	Current    bool      `json:"current"`
}

// sessionRoute serves GET {Prefix}/sessions and DELETE {Prefix}/sessions/{id}; it reports whether path is one of them.
func (m *Module) sessionRoute(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, m.cfg.Prefix+"/sessions")
	switch {
	case !ok:
		return false
	case rest == "":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes GET", 0)
			return true
		}
		m.listSessions(w, r)
	case rest[0] == '/' && !strings.Contains(rest[1:], "/"):
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes DELETE", 0)
			return true
		}
		m.endSession(w, r, rest[1:])
	default:
		return false
	}
	return true
}

// sessionCaller reads the caller of both routes: the access token of a person's login (a key is 403, as in mint). The token itself is
// checked in the transaction of the route with callerToken, so one revoked or expired in the database is a 401 there.
func sessionCaller(w http.ResponseWriter, r *http.Request) (p z0.Principal, tokenID string, ok bool) {
	if p, tokenID, ok = bearer(w, r); !ok {
		return p, "", false
	}
	if p.Kind != z0.KindPerson {
		problem(w, http.StatusForbidden, "forbidden", "only a person's login has sessions", 0)
		return p, "", false
	}
	return p, tokenID, true
}

// listSessions is GET {Prefix}/sessions: the live sessions of the caller, newest first. The caller is the access token of a login (a key is 403).
func (m *Module) listSessions(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	out := []session{}
	var current string
	found := false
	err := m.serializable(ctx, true, func(tx pgx.Tx) error {
		out, found = out[:0], false
		var e error
		if current, _, found, e = callerToken(ctx, tx, tokenID, p.Actor); e != nil || !found {
			return e
		}
		rows, e := tx.Query(ctx, sessionsSQL, p.Actor, maxSessions)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var s session
			if e = rows.Scan(&s.ID, &s.CreatedAt, &s.LastUsedAt, &s.AuthTime, &s.AMR, &s.ExpiresAt); e != nil {
				return e
			}
			s.Current = s.ID == current
			out = append(out, s)
		}
		return rows.Err()
	})
	switch {
	case err != nil:
		busy(w, "the sessions could not be read", err)
	case !found:
		tokenGone(w)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
	}
}

// endSession is DELETE {Prefix}/sessions/{id}: it revokes the caller's own live family (live as the list says) with the statement /revoke uses. Another user's id,
// an unknown one, one already ended or expired and one that is no uuid are the same 404.
func (m *Module) endSession(w http.ResponseWriter, r *http.Request, id string) {
	p, tokenID, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	if !uuidShape.MatchString(id) {
		problem(w, http.StatusNotFound, "not_found", "no such session", 0)
		return
	}
	ctx := r.Context()
	owned, found := false, false
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		owned, found = false, false
		var e error
		if _, _, found, e = callerToken(ctx, tx, tokenID, p.Actor); e != nil || !found {
			return e
		}
		if e = tx.QueryRow(ctx, ownsLiveSession, id, p.Actor).Scan(&owned); e != nil || !owned {
			return e
		}
		_, e = tx.Exec(ctx, revokeFamily, id)
		return e
	})
	switch {
	case err != nil:
		busy(w, "the session could not be ended", err)
	case !found:
		tokenGone(w)
	case !owned:
		problem(w, http.StatusNotFound, "not_found", "no such session", 0)
	default:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}
