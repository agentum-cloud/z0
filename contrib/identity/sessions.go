// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// maxSessions is how many sessions GET {Prefix}/sessions lists.
// ponytail: no paging; a person with 100 live sessions is the case to page.
const maxSessions = 100

// uuidShape is the text PostgreSQL prints for a uuid; any other id is the same 404 as an unknown one.
var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// A session is the family of tokens of one login (an API login: access and refresh tokens) or one browser session (kind browser), read from
// identity.token: nothing is stored about the client (no address, no user agent). One liveness for the list and for DELETE: a family is live
// while any of its tokens is neither revoked nor expired, and a browser session is also dead after its idle time ($3 seconds).
const (
	liveToken = `revoked_at IS NULL AND expires_at > now() AND (kind <> 'browser' OR coalesce(used_at, created_at) > now() - $3::float8 * interval '1 second')` // #nosec G101 -- a SQL condition, not a credential
	// one row for each family: a step-up inside a family gives its later tokens other methods (amr), which would make a row for each set; the
	// row says the methods of the newest token
	sessionsSQL = `SELECT t.family::text, min(created_at), coalesce(max(used_at), min(created_at)), min(auth_time),
		(SELECT n.amr FROM identity.token n WHERE n.family = t.family AND n.client_id IS NULL AND n.kind IN ('access', 'refresh', 'browser') ORDER BY n.created_at DESC LIMIT 1),
		max(expires_at) FILTER (WHERE ` + liveToken + `), CASE WHEN bool_or(kind = 'browser') THEN 'browser' ELSE 'login' END
	FROM identity.token t WHERE actor = $1 AND client_id IS NULL AND kind IN ('access', 'refresh', 'browser')
	GROUP BY t.family
	HAVING bool_or(` + liveToken + `)
	ORDER BY min(created_at) DESC LIMIT $2`
	// endOthersSQL ends, in ONE statement, every live session of $1 but the family $2 (the ones sessionsSQL lists), and counts the families.
	endOthersSQL = `WITH e AS (UPDATE identity.token SET revoked_at = now()
		WHERE actor = $1 AND client_id IS NULL AND kind IN ('access', 'refresh', 'browser') AND revoked_at IS NULL
		  AND family IN (SELECT family FROM identity.token WHERE actor = $1 AND client_id IS NULL AND kind IN ('access', 'refresh', 'browser') AND family::text <> $2 AND ` + liveToken + `)
		RETURNING family) SELECT count(DISTINCT family) FROM e`
	liveBrowser     = `SELECT EXISTS (SELECT 1 FROM identity.token WHERE actor = $1 AND client_id IS NULL AND kind = 'browser' AND family::text <> $2 AND ` + liveToken + `)`
	ownsLiveSession = `SELECT EXISTS (SELECT 1 FROM identity.token WHERE family = $1 AND actor = $2 AND client_id IS NULL AND kind IN ('access', 'refresh', 'browser') AND ` + liveToken + `)`
)

type session struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	AuthTime   time.Time `json:"auth_time"`
	AMR        []string  `json:"amr"`
	ExpiresAt  time.Time `json:"expires_at"`
	Type       string    `json:"type"` // "login" (an API login) or "browser" (the cookie of the pages)
	Current    bool      `json:"current"`
}

// sessionsOf reads, in tx, the live sessions of actor, newest first, and marks the one whose id is current; idle is the idle time of a browser session.
func sessionsOf(ctx context.Context, tx pgx.Tx, actor, current string, idle time.Duration) ([]session, error) {
	rows, e := tx.Query(ctx, sessionsSQL, actor, maxSessions, idle.Seconds())
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []session{}
	for rows.Next() {
		var s session
		if e = rows.Scan(&s.ID, &s.CreatedAt, &s.LastUsedAt, &s.AuthTime, &s.AMR, &s.ExpiresAt, &s.Type); e != nil {
			return nil, e
		}
		s.Current = s.ID == current
		out = append(out, s)
	}
	return out, rows.Err()
}

// sessionRoute serves GET {Prefix}/sessions and DELETE {Prefix}/sessions/{id}; it reports whether path is one of them.
func (m *Module) sessionRoute(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, m.cfg.Prefix+"/sessions")
	switch {
	case !ok:
		return false
	case rest == "":
		switch r.Method {
		case http.MethodGet:
			m.listSessions(w, r)
		case http.MethodDelete:
			m.endOtherSessions(w, r)
		default:
			w.Header().Set("Allow", "GET, DELETE")
			problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes GET or DELETE", 0)
		}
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

// appCaller reads the caller of the connected-applications routes: the access token of a login, never one issued to a client (bearer refuses it).
// What the person may do with their own grants is the rows of the policy, asked by the route, so no kind is refused here.
func appCaller(w http.ResponseWriter, r *http.Request) (p z0.Principal, tokenID string, ok bool) {
	return bearer(w, r)
}

// personCaller reads the caller of the sessions and second-factor routes: the access token of a person's login. A key, a token issued to
// an application and an agent are 403 (as in mint), the message naming what only a person has. The token itself is checked in the
// transaction of the route with callerToken, so one revoked or expired in the database is a 401 there.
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

// listSessions is GET {Prefix}/sessions: the live sessions of the caller, newest first. The caller is the access token of a login (a key is 403).
func (m *Module) listSessions(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personCaller(w, r, "sessions")
	if !ok {
		return
	}
	ctx := r.Context()
	out := []session{}
	var current string
	found := false
	idle := m.prov.browserIdle.Get(ctx)
	err := m.serializable(ctx, true, func(tx pgx.Tx) (e error) {
		out, found = nil, false
		if current, _, found, e = callerToken(ctx, tx, tokenID, p.Actor); e != nil || !found {
			return e
		}
		out, e = sessionsOf(ctx, tx, p.Actor, current, idle)
		return e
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
// an unknown one, one already ended or expired and one that is no uuid are the same 404. Ending any session but the caller's own current
// one (a logout) needs a login within reauthWindow (ASVS V7.5.2), asked before the id is looked up.
func (m *Module) endSession(w http.ResponseWriter, r *http.Request, id string) {
	p, tokenID, ok := personCaller(w, r, "sessions")
	if !ok {
		return
	}
	if !uuidShape.MatchString(id) {
		problem(w, http.StatusNotFound, "not_found", "no such session", 0)
		return
	}
	ctx := r.Context()
	owned, found, stale := false, false, false
	idle := m.prov.browserIdle.Get(ctx)
	if m.provider() { // the cookie of the pages is the provider's: ending one is asked of the rows, as ending a grant is
		var browser bool
		if err := m.pool.QueryRow(ctx, `SELECT coalesce(bool_or(kind = 'browser'), false) FROM identity.token WHERE family = $1 AND actor = $2 AND client_id IS NULL`, id, p.Actor).Scan(&browser); err != nil {
			busy(w, "the session could not be ended", err)
			return
		}
		if browser && !m.mayEnd(ctx, p) {
			problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let you end a browser session", 0)
			return
		}
	}
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		owned, found, stale = false, false, false
		current, fresh, ok, e := callerToken(ctx, tx, tokenID, p.Actor)
		if found = ok; e != nil || !found {
			return e
		}
		if stale = !fresh && id != current; stale {
			return nil
		}
		if e = tx.QueryRow(ctx, ownsLiveSession, id, p.Actor, idle.Seconds()).Scan(&owned); e != nil || !owned {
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
	case stale:
		staleLogin(w, r)
	case !owned:
		problem(w, http.StatusNotFound, "not_found", "no such session", 0)
	default:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}

// endOtherSessions is DELETE {Prefix}/sessions: it ends every live session of the caller but their own (the family of the access token, the one
// the list marks current) in ONE statement, and answers {"ended": n}, the number of sessions. It ends sessions only, as the list counts them:
// the pending steps of a login or an enrolment are no session, and neither are keys and consents. It needs a login within reauthWindow (ASVS
// V7.5.2), as ending one other session does; where the pages' browser sessions exist, ending them is asked of the rows as ending one is.
func (m *Module) endOtherSessions(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personCaller(w, r, "sessions")
	if !ok {
		return
	}
	ctx := r.Context()
	idle := m.prov.browserIdle.Get(ctx)
	// the rows answer for the person alone, so they are asked before the transaction; a refusal counts only when a browser session is live in
	// the snapshot of the UPDATE (a browser session is never the family of an access token, so every one is an other)
	mayEndBrowser := !m.provider() || m.mayEnd(ctx, p)
	ended, found, stale, refused := 0, false, false, false
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		ended, found, stale, refused = 0, false, false, false
		current, fresh, ok, e := callerToken(ctx, tx, tokenID, p.Actor)
		if found = ok; e != nil || !found {
			return e
		}
		if stale = !fresh; stale {
			return nil
		}
		if !mayEndBrowser {
			if e = tx.QueryRow(ctx, liveBrowser, p.Actor, current, idle.Seconds()).Scan(&refused); e != nil || refused {
				return e
			}
		}
		return tx.QueryRow(ctx, endOthersSQL, p.Actor, current, idle.Seconds()).Scan(&ended)
	})
	switch {
	case err != nil:
		busy(w, "the sessions could not be ended", err)
	case !found:
		tokenGone(w)
	case stale:
		staleLogin(w, r)
	case refused:
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let you end a browser session", 0)
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"ended": ended})
	}
}

// ErrNoUser is what [EndSessions] returns when no live user has the address.
var ErrNoUser = errors.New("identity: no user of this address")

// EndSessions ends every session of the user of an address: each login, each browser session and each token an application holds for them,
// with the codes and half-done logins not yet redeemed. API keys are no session and stay, and so do consents (a grant is withdrawn by its
// own revoke). It returns the user's id. It writes through pool, as [AddUser] does: whoever holds the database credentials may call it (the
// command z0identity session end, which logs who did). No route of the API does this.
func EndSessions(ctx context.Context, pool *pgxpool.Pool, email string) (userID string, err error) {
	key, err := EmailKey(email)
	if err != nil {
		return "", err
	}
	m := &Module{pool: pool}
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		userID = ""
		e := tx.QueryRow(ctx, `WITH u AS (SELECT id FROM users WHERE email_key = $1 AND deleted_at IS NULL),
			ended AS (UPDATE identity.token t SET revoked_at = now() FROM u WHERE t.actor = u.id AND t.revoked_at IS NULL)
			SELECT id::text FROM u`, key).Scan(&userID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNoUser
		}
		return e
	})
	return userID, err
}
