// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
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

// A session is the family of tokens of one login (an API login: access and refresh tokens) or one browser session (kind browser), read from
// identity.token: nothing is stored about the client (no address, no user agent). One liveness for the list and for DELETE: a family is live
// while any of its tokens is neither revoked nor expired, and a browser session is also dead after its idle time ($3 seconds).
var (
	// a family is live while a row of it is made after the last mark of the user (cutS): a dead session is not listed
	liveToken = `revoked_at IS NULL AND expires_at > now() AND (kind <> 'browser' OR coalesce(used_at, created_at) > now() - $3::float8 * interval '1 second') AND created_at > ` + cutS("actor") // #nosec G101 -- a SQL condition, not a credential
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

// The refusals of the routes that end sessions, as callerTx answers them.
const browserKeptDetail = "the rules of this application do not let you end a browser session"

var (
	noSuchSession = &factorNo{http.StatusNotFound, "not_found", "no such session", ""}
	browserKept   = &factorNo{http.StatusForbidden, "forbidden", browserKeptDetail, ""}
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
		m.deleteSession(w, r, rest[1:])
	default:
		return false
	}
	return true
}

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
		var t tokenRow
		if t, found, e = tokenOf(ctx, tx, tokenID, p.Actor); e != nil || !found {
			return e
		}
		current = t.family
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

// deleteSession is DELETE {Prefix}/sessions/{id}: it ends the caller's own live session with endSession, in the one Do of callerTx. The step-up (a login
// within reauthWindow) depends on the id, so endSession asks for it, not callerTx.
func (m *Module) deleteSession(w http.ResponseWriter, r *http.Request, id string) {
	p, tokenID, ok := personCaller(w, r, "sessions")
	if !ok {
		return
	}
	if !m.callerTx(w, r, caller{id: p.Actor, tokenID: tokenID}, false, "the session could not be ended", z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		return m.endSession(dtx, p, id, t.family, t.fresh)
	}) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// endSession is the one rule of ending a session, for the API and for the page, in the transaction of tx: it revokes the live family id of who (live as the
// list says) with the statement /revoke uses. Another person's id, an unknown one, one already ended or expired and one that is no uuid are the same
// noSuchSession (404), whatever the freshness, so an id tells nothing (Law: OwnLists.end_other_notFound). A browser session (the cookie of the pages is
// the provider's) is ended only when the rows let who end one (mayEnd: browserKept). Ending any family but current (a logout) needs a fresh login, within
// reauthWindow (ASVS V7.5.2): callerStale, before anything is written (OwnLists.end_stale_refused). The scope of the person's own, `actor = $2`, is the
// one predicate of the list and of the end (the module's own SQL: a session is a family of tokens, no resource of the engine). The answer is nil for
// ended; the caller chooses how to show the others.
func (m *Module) endSession(dtx z0.Tx, who z0.Principal, id, current string, fresh bool) (*factorNo, error) {
	ctx, tx := dtx.Context(), dtx.SQL()
	if !uuidShape.MatchString(id) {
		return noSuchSession, nil
	}
	var browser, owned bool
	if err := tx.QueryRow(ctx, `SELECT coalesce(bool_or(kind = 'browser'), false) FROM identity.token WHERE family = $1 AND actor = $2 AND client_id IS NULL`, id, who.Actor).Scan(&browser); err != nil {
		return nil, err
	}
	if browser && m.provider() && !m.mayEnd(ctx, who) {
		return browserKept, nil
	}
	if err := tx.QueryRow(ctx, ownsLiveSession, id, who.Actor, m.prov.browserIdle.Get(ctx).Seconds()).Scan(&owned); err != nil || !owned {
		return noSuchSession, err
	}
	if !fresh && id != current {
		return callerStale, nil
	}
	_, err := tx.Exec(ctx, revokeFamily, id)
	return nil, err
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
	ended := 0
	if !m.callerTx(w, r, caller{id: p.Actor, tokenID: tokenID}, true, "the sessions could not be ended", z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		ended = 0
		tx := dtx.SQL()
		if !mayEndBrowser {
			var live bool
			if e := tx.QueryRow(ctx, liveBrowser, p.Actor, t.family, idle.Seconds()).Scan(&live); e != nil || live {
				return browserKept, e
			}
		}
		return nil, tx.QueryRow(ctx, endOthersSQL, p.Actor, t.family, idle.Seconds()).Scan(&ended)
	}) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ended": ended})
}
