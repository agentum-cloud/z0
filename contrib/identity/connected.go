// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The connected applications and the sessions of the signed-in person: JSON at {Prefix}/apps and {Prefix}/apps/{id} (a login's access token),
// and the pages at /account, /account/revoke and /account/end (the browser session). Both take the person's own sign-in and nothing else: a token
// issued to a client never reaches them. What a person may do with their own grants is a row of the policy (for oauth_grant), asked as every action is.
const (
	appsPath      = "/apps"
	accountPath   = "/account"
	accountRevoke = "/account/revoke"
	accountEnd    = "/account/end"
	maxApps       = 100                                                                                                                                                                  // ponytail: no paging; a person with 100 connected applications is the case to page
	liveGrantsSQL = `SELECT id::text FROM oauth_grants WHERE actor = $1 AND revoked_at IS NULL AND deleted_at IS NULL AND client_id = COALESCE(NULLIF($2::text, ''), client_id) AND id = COALESCE(NULLIF($3::text, '')::uuid, id) ORDER BY created_at, id`
)

// freshBrowser reads whether a browser session is a login of the last $2 seconds and not cut by a mark of its user (cutS).
var freshBrowser = `SELECT EXISTS (SELECT 1 FROM identity.token WHERE digest = $1 AND kind = 'browser' AND revoked_at IS NULL AND auth_time > now() - $2::float8 * interval '1 second' AND created_at > ` + cutS("actor") + `)` // #nosec G101 -- a SQL query

// app is one connected application of a person: their grant to a client, as a row of the list.
type app struct {
	ID          string     `json:"id"` // the id of the grant
	ClientID    string     `json:"client_id"`
	Resource    string     `json:"resource"` // what the grant is for: a person consents to a client for one resource at a time
	Name        string     `json:"name"`     // what the client calls itself: anyone who registered it chose it
	Host        string     `json:"host"`     // where it is: the host of its identifier when that is an address, else of its first redirect address
	Source      string     `json:"source"`   // static (the operator's), api, dynamic or cimd: who made the client
	Scopes      []string   `json:"scopes"`
	ConsentKind string     `json:"consent_kind"`
	GrantedAt   time.Time  `json:"granted_at"`
	FirstUsedAt *time.Time `json:"first_used_at"` // of the oldest token still kept: the tokens are pruned after their expiry
	LastUsedAt  *time.Time `json:"last_used_at"`  // the last time a token was issued or refreshed
}

const appsSQL = `SELECT g.id::text, g.client_id, g.audience, coalesce(c.name, ''), coalesce(c.source, ''), coalesce(c.redirect_uris, '[]'::jsonb), g.scopes, g.consent_kind, g.created_at,
		min(t.created_at), max(greatest(t.created_at, t.used_at))
	FROM oauth_grants g LEFT JOIN oauth_clients c ON c.client_id = g.client_id AND c.deleted_at IS NULL
	LEFT JOIN identity.token t ON t.grant_id = g.id AND t.kind IN ('access', 'refresh')
	WHERE g.actor = $1 AND g.revoked_at IS NULL AND g.deleted_at IS NULL
	GROUP BY g.id, c.name, c.source, c.redirect_uris ORDER BY g.created_at DESC LIMIT $2`

// appsOf reads, in tx, the live grants of actor, newest first, one row for each client and resource (a unique index allows one live grant
// for each pair).
func appsOf(ctx context.Context, tx pgx.Tx, actor string) ([]app, error) {
	rows, err := tx.Query(ctx, appsSQL, actor, maxApps)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []app{}
	for rows.Next() {
		var a app
		var redirects []string
		var scopes string
		if err = rows.Scan(&a.ID, &a.ClientID, &a.Resource, &a.Name, &a.Source, &redirects, &scopes, &a.ConsentKind, &a.GrantedAt, &a.FirstUsedAt, &a.LastUsedAt); err != nil {
			return nil, err
		}
		a.Scopes = strings.Fields(scopes)
		c := client{id: a.ClientID, source: a.Source, redirects: redirects}
		if a.Host = clientHost(c); a.Host == "" && len(redirects) > 0 {
			a.Host = redirectHost(redirects[0])
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// liveGrants reads, in tx, the ids of the live grants of actor that the keys match: the client (clientID) or the grant (grantID); with neither it
// matches every grant of the person, so a caller takes care of that (withdrawIf does). It only reads: the ending is the engine's delete.
func liveGrants(ctx context.Context, tx pgx.Tx, actor, clientID, grantID string) ([]string, error) {
	rows, err := tx.Query(ctx, liveGrantsSQL, actor, clientID, grantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// errTokenGone is the answer of a gate that found the caller's own token ended.
var errTokenGone = errors.New("identity: the caller's token has ended")

// withdrawIf ends the grants of a person, found by their client (clientID) or by the id (grantID: the connected applications), with every token
// hanging on them, in ONE transaction (a redemption or a refresh racing it conflicts and runs again), by the handler for the person who
// (z0.AsHandlerFor): their kind and scopes are what the rows of oauth_grant are asked with, together with the mark of the handler identity. The login
// claims are not: a code-set principal is never $actor.direct, so the row that admits the person's own delete is the one on that mark (own-grants-end's
// sibling, `handler eq identity`, the actor's own grant); the callers took the person from a verified login (appCaller, the browser session). found is false for a grant that is another person's, unknown or
// already ended, and for a call that names neither key (it would end them all: no caller means that). A gate runs first in the same transaction
// (the connected applications check there that the caller's token is still live, so a logout that commits before this one stops it): a gate that
// says no is errTokenGone and ends nothing. A refusal of the rows matches z0.ErrForbidden, ends nothing and is logged; so is a row that hides
// the grant from the person (found is false: the 404 of an unknown id, a person is not told of a grant they may not see). This is the person's
// own path: a revocation no end user acts in is revokeAs the module.
func (m *Module) withdrawIf(ctx context.Context, who z0.Principal, clientID, grantID string, gate func(context.Context, pgx.Tx) (bool, error)) (found bool, err error) {
	found, err = endGrants(ctx, z0.AsHandlerFor(m.self, who), who.Actor, clientID, grantID, gate)
	switch {
	case errors.Is(err, z0.ErrForbidden):
		slog.Warn("identity: the rows of oauth_grant refused a person to end a grant of theirs", "resource", "oauth_grant", "op", z0.OpDelete)
	case errors.Is(err, z0.ErrNotFound): // a grant the rows do not let the person read is not theirs to see: the same answer as an unknown id
		slog.Warn("identity: the rows of oauth_grant hide a grant of a person from them, so it was not ended", "resource", "oauth_grant", "op", z0.OpDelete)
		return false, nil
	}
	return found, err
}

// revokeAs ends the grants of actor for a client as the module itself (z0.AsHandler): no end user acts, so no person's rows decide, and the
// module's own row for oauth_grant does. A refusal or a grant the rows hide is an error to the caller, never found false: the grant and its
// tokens are still live and the caller must know. The error matches z0.ErrForbidden or z0.ErrNotFound and is logged (the refusal by z0 itself,
// naming the module).
func (m *Module) revokeAs(ctx context.Context, actor, clientID string) (found bool, err error) {
	found, err = endGrants(ctx, z0.AsHandler(m.self), actor, clientID, "", nil)
	if err != nil {
		if errors.Is(err, z0.ErrNotFound) { // z0 logs a refusal; a row that hides the grant from the module is told here
			slog.Error("identity: the rows of oauth_grant hide a grant from the module, so it was not ended", "module", moduleName, "resource", "oauth_grant", "op", z0.OpDelete)
		}
		return false, fmt.Errorf("identity: the grants for the client were NOT ended, they and their tokens are still live: %w", err)
	}
	return found, nil
}

// endGrants is the ending itself, ONE z0.Do as auth: each live grant of actor the keys match is deleted by the engine (its Hook, the rows of
// oauth_grant, the outbox row of the delete), and the trigger identity.grant_ended revokes every token hanging on it in the same statement (the
// codes included: a code in flight is refused at its redemption by the grant it reads), the one place that does. With neither key it ends
// nothing. The engine's answers come back as they are (z0.ErrForbidden, z0.ErrNotFound): what each caller makes of them is its own.
func endGrants(ctx context.Context, auth z0.Authority, actor, clientID, grantID string, gate func(context.Context, pgx.Tx) (bool, error)) (found bool, err error) {
	if clientID == "" && grantID == "" {
		return false, nil
	}
	err = z0.Do(ctx, auth, func(tx z0.Tx) error {
		found = false
		if gate != nil {
			if ok, e := gate(ctx, tx.SQL()); e != nil || !ok {
				return cmp.Or(e, errTokenGone)
			}
		}
		ids, e := liveGrants(ctx, tx.SQL(), actor, clientID, grantID)
		for _, id := range ids {
			if _, e = tx.Delete("oauth_grant", id); e != nil {
				break
			}
		}
		found = e == nil && len(ids) > 0
		return e
	})
	return found, err
}

// mayManage is the question about the person's own grants with the closed reading: a refusal and an error both answer no.
func (m *Module) mayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) bool {
	ok, err := m.consent.MayManage(ctx, who, op, grant)
	if err != nil {
		return false
	}
	return ok
}

// mayEnd is the question about ending a session of the person: a delete of `session` (the rows of that resource, which also say who may log
// in) with the person's own methods and login time in who, so a row may judge by the kind, the methods or the age of this sign-in; no for a
// refusal and for an error. The record is {user}: it has no id, because the id is the caller's pick and a rule that judges a record by an id
// says whether it exists (z0.Allowed), so the question is the same for every id. The 10-minute fresh login of another session is no row:
// it stays in the caller, as the key mint's does.
func (m *Module) mayEnd(ctx context.Context, who z0.Principal) bool {
	err := m.allowed(ctx, z0.Request{Resource: "session", Op: z0.OpDelete, Old: map[string]any{"user": who.Actor}}, who)
	if err != nil && !errors.Is(err, z0.ErrForbidden) {
		slog.Warn("identity: the question about ending a session failed, so the answer is no", "error", err)
	}
	return err == nil
}

// appRoute serves GET {Prefix}/apps and DELETE {Prefix}/apps/{id}; it reports whether path is one of them.
func (m *Module) appRoute(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, m.cfg.Prefix+appsPath)
	switch {
	case !m.provider() || !ok:
		return false
	case rest == "":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes GET", 0)
			return true
		}
		m.listApps(w, r)
	case rest[0] == '/' && !strings.Contains(rest[1:], "/"):
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes DELETE", 0)
			return true
		}
		m.revokeApp(w, r, rest[1:])
	default:
		return false
	}
	return true
}

// listApps is GET {Prefix}/apps: the applications the caller consented to, newest first. The caller is a person's login (sessionCaller), and the
// rows of the policy let them read their own grants.
func (m *Module) listApps(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := appCaller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if !m.mayManage(ctx, p, z0.OpList, nil) {
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let you list your connected applications", 0)
		return
	}
	var out []app
	found := false
	err := m.serializable(ctx, true, func(tx pgx.Tx) (e error) {
		out, found = nil, false
		if _, _, found, e = callerToken(ctx, tx, tokenID, p.Actor); e != nil || !found {
			return e
		}
		out, e = appsOf(ctx, tx, p.Actor)
		return e
	})
	switch {
	case err != nil:
		busy(w, "the connected applications could not be read", err)
	case !found:
		tokenGone(w)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"apps": out})
	}
}

// revokeApp is DELETE {Prefix}/apps/{id}: it withdraws the caller's own grant and revokes every token of it. Another person's id, an unknown one, one
// already ended and one that is no uuid are the same 404, so an id tells nothing; the rows of the policy say whether the caller may.
func (m *Module) revokeApp(w http.ResponseWriter, r *http.Request, id string) {
	p, tokenID, ok := appCaller(w, r)
	if !ok {
		return
	}
	if !uuidShape.MatchString(id) {
		problem(w, http.StatusNotFound, "not_found", "no such application", 0)
		return
	}
	ctx := r.Context()
	gate := func(ctx context.Context, tx pgx.Tx) (alive bool, e error) {
		_, _, alive, e = callerToken(ctx, tx, tokenID, p.Actor)
		return alive, e
	}
	switch found, err := m.withdrawIf(ctx, p, "", id, gate); {
	case errors.Is(err, errTokenGone):
		tokenGone(w)
	case errors.Is(err, z0.ErrForbidden):
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let you disconnect an application", 0)
	case err != nil:
		busy(w, "the application could not be disconnected", err)
	case !found:
		problem(w, http.StatusNotFound, "not_found", "no such application", 0)
	default:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---- the pages ----

// accountPage is what the account page shows.
type accountPage struct {
	CSRF     string
	Apps     []app
	Sessions []session
	Notice   string
}

// accountUser reads the browser session of the request and answers the page itself when there is none (a person signs in through an application,
// which makes the session).
func (m *Module) accountUser(w http.ResponseWriter, r *http.Request) (bs bsession, family string, ok bool) {
	bs, live, err := m.browser(r)
	switch {
	case err != nil:
		busyPage(w, err)
		return bs, "", false
	case !live:
		errorPage(w, http.StatusUnauthorized, "you are not signed in: sign in through an application first")
		return bs, "", false
	}
	if err = m.pool.QueryRow(r.Context(), `SELECT family::text FROM identity.token WHERE digest = $1 AND kind = 'browser'`, bs.digest).Scan(&family); err != nil {
		busyPage(w, err)
		return bs, "", false
	}
	return bs, family, true
}

func (m *Module) who(bs bsession) z0.Principal {
	return z0.Principal{Actor: bs.actor, Kind: bs.kind, Claims: bs.claims()}
}

// accountGet is GET /account: the connected applications and the sessions of the person of the browser session, with a button for each.
func (m *Module) accountGet(w http.ResponseWriter, r *http.Request) {
	m.accountShow(w, r, "")
}

func (m *Module) accountShow(w http.ResponseWriter, r *http.Request, notice string) {
	bs, family, ok := m.accountUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if !m.mayManage(ctx, m.who(bs), z0.OpList, nil) {
		errorPage(w, http.StatusForbidden, "the rules of this application do not let you see your connected applications")
		return
	}
	pg := accountPage{Notice: notice}
	idle := m.prov.browserIdle.Get(ctx)
	if err := m.serializable(ctx, true, func(tx pgx.Tx) (e error) {
		if pg.Apps, e = appsOf(ctx, tx, bs.actor); e != nil {
			return e
		}
		pg.Sessions, e = sessionsOf(ctx, tx, bs.actor, family, idle)
		return e
	}); err != nil {
		busyPage(w, err)
		return
	}
	pg.CSRF = csrf(w)
	render(w, http.StatusOK, "account", pg)
}

// accountPost is the part of a POST of the account page that is the same for both: the form, its token, the person. It answers and returns false
// when the request is not one.
func (m *Module) accountPost(w http.ResponseWriter, r *http.Request) (bs bsession, family, id string, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !csrfOK(r) {
		errorPage(w, http.StatusBadRequest, "the form is not valid: go back and try again")
		return bs, "", "", false
	}
	if bs, family, ok = m.accountUser(w, r); !ok {
		return bs, "", "", false
	}
	return bs, family, r.PostFormValue("id"), true
}

// accountRevokeApp is POST /account/revoke: withdraw the grant `id` of the person of the browser session.
func (m *Module) accountRevokeApp(w http.ResponseWriter, r *http.Request) {
	bs, _, id, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if !uuidShape.MatchString(id) {
		errorPage(w, http.StatusNotFound, "no such application")
		return
	}
	switch found, err := m.withdrawIf(ctx, m.who(bs), "", id, nil); {
	case errors.Is(err, z0.ErrForbidden):
		errorPage(w, http.StatusForbidden, "the rules of this application do not let you disconnect an application")
	case err != nil:
		busyPage(w, err)
	case !found:
		errorPage(w, http.StatusNotFound, "no such application")
	default:
		redirectSeeOther(w, accountPath)
	}
}

// accountEndSession is POST /account/end: end the session `id` of the person. The session of this browser ends the cookie too: it is a
// sign-out. Ending another one needs a sign-in of this browser within reauthWindow (ASVS V7.5.2), asked before the id is looked up.
func (m *Module) accountEndSession(w http.ResponseWriter, r *http.Request) {
	bs, family, id, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	idle := m.prov.browserIdle.Get(ctx)
	owned, stale := false, false
	if !uuidShape.MatchString(id) {
		errorPage(w, http.StatusNotFound, "no such session")
		return
	}
	if !m.mayEnd(ctx, m.who(bs)) { // asked before the id is read: the question is the same for every id
		errorPage(w, http.StatusForbidden, "the rules of this application do not let you end a session")
		return
	}
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		owned, stale = false, false
		if id != family {
			var fresh bool
			if e := tx.QueryRow(ctx, freshBrowser, bs.digest, reauthWindow.Seconds()).Scan(&fresh); e != nil {
				return e
			}
			if stale = !fresh; stale {
				return nil
			}
		}
		if e := tx.QueryRow(ctx, ownsLiveSession, id, bs.actor, idle.Seconds()).Scan(&owned); e != nil || !owned {
			return e
		}
		_, e := tx.Exec(ctx, revokeFamily, id)
		return e
	}); err != nil {
		busyPage(w, err)
		return
	}
	switch {
	case stale:
		errorPage(w, http.StatusForbidden, "ending another session needs a sign-in of the last 10 minutes: sign out here, sign in again through an application, then end it")
	case !owned:
		errorPage(w, http.StatusNotFound, "no such session")
	case id == family:
		http.SetCookie(w, &http.Cookie{Name: cookieSession, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
		render(w, http.StatusOK, "signedout", nil)
	default:
		redirectSeeOther(w, accountPath)
	}
}

func redirectSeeOther(w http.ResponseWriter, to string) {
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusSeeOther)
}
