// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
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

// The connected applications and the sessions of the signed-in person are the pages at /account, /account/revoke and /account/end (the browser session).
// The API has no route of its own for the grants: the person lists them at core's GET /oauth_grants (with ?expand=oauth_client for the name of the client)
// and ends one with DELETE /oauth_grants/{id}, as the rows of oauth_grant say. What a person may do with their own grants is a row of the policy, asked as
// every action is. The sessions are the records of `session`: the page lists them and ends one with the engine's delete.
const (
	accountPath   = "/account"
	accountRevoke = "/account/revoke"
	accountEnd    = "/account/end"
	maxApps       = 100 // ponytail: no paging; a person with 100 connected applications is the case to page
	liveGrantsSQL = `SELECT id::text FROM oauth_grants WHERE actor_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL AND client_id = $2 ORDER BY created_at, id`
)

// noSuchSession is the one 404 of ending a session.
var noSuchSession = &factorNo{http.StatusNotFound, "not_found", "no such session"}

// freshBrowser reads whether a browser session is a login of the last $2 seconds and not cut by a mark of its user (cutS).
var freshBrowser = `SELECT EXISTS (SELECT 1 FROM identity.token WHERE digest = $1 AND kind = 'browser' AND revoked_at IS NULL AND auth_time > now() - $2::float8 * interval '1 second' AND created_at > ` + cutS("actor") + `)` // #nosec G101 -- a SQL query

// app is one connected application of a person: their grant to a client, as a row of the account page.
type app struct {
	ID          string
	ClientID    string
	Resource    string // what the grant is for: a person consents to a client for one resource at a time
	Name        string // what the client calls itself: shown only when the rows let the person get the client (oauth_client_id)
	Source      string // static (the operator's), api, dynamic or cimd: who made the client; as the name is
	Scopes      []string
	ConsentKind string
	GrantedAt   time.Time
	LastUsedAt  *time.Time // the last time a token was issued or refreshed
}

// grantsSQL picks the candidates: the live grants of the person ($1), newest first, with the use of their tokens (identity.token is the module's table).
// A grant at or below the person's cut (cutK: a credential change or a factor reset) is dead though the hourly prune has not deleted it yet: not listed.
var grantsSQL = `SELECT g.id::text, g.client_id, coalesce(g.oauth_client_id::text, ''), g.audience, g.scopes, g.consent_kind, g.created_at,
		max(greatest(t.created_at, t.used_at))
	FROM oauth_grants g LEFT JOIN identity.token t ON t.grant_id = g.id AND t.kind IN ('access', 'refresh')
	WHERE g.actor_id = $1 AND g.revoked_at IS NULL AND g.deleted_at IS NULL AND g.updated_at > ` + cutK("g.actor_id") + `
	GROUP BY g.id ORDER BY g.created_at DESC LIMIT $2`

// grantsOf lists, in the Do of tx, the grants of who the rows let them get, newest first, one row for each client and resource (a unique index allows one
// live grant for each pair). The candidates are the person's own (a narrowing, never a grant of another), each kept when the get of that grant is allowed;
// the client's name and source are shown when the get of the client the edge names is allowed, read in the same transaction (Law: OwnLists.person_list_exact,
// OwnLists.join_iff). The mask `fields` of the rows is not applied: the page asks yes or no (z0.Allowed); a masked read as a person is deferred (RT91, D1).
func (m *Module) grantsOf(tx z0.Tx, who z0.Principal) ([]app, error) {
	ctx := tx.Context()
	rows, err := tx.SQL().Query(ctx, grantsSQL, who.Actor, maxApps)
	if err != nil {
		return nil, err
	}
	var apps []app
	var edges []string
	for rows.Next() {
		var a app
		var scopes, edge string
		if err = rows.Scan(&a.ID, &a.ClientID, &edge, &a.Resource, &scopes, &a.ConsentKind, &a.GrantedAt, &a.LastUsedAt); err != nil {
			return nil, err
		}
		a.Scopes = strings.Fields(scopes)
		apps, edges = append(apps, a), append(edges, edge)
	}
	if rows.Close(); rows.Err() != nil {
		return nil, rows.Err()
	}
	out := []app{}
	for i, a := range apps {
		if !m.mayManage(ctx, who, z0.OpGet, map[string]any{"id": a.ID}) {
			continue
		}
		if edges[i] != "" && m.allowed(ctx, z0.Request{Resource: "oauth_client", Op: z0.OpGet, Old: map[string]any{"id": edges[i]}}, who) == nil {
			if c, found, _ := tx.Get("oauth_client", edges[i]); found { // an error of the read fails the Do
				a.Name, _ = c["name"].(string)
				a.Source, _ = c["source"].(string)
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// liveGrants reads, in tx, the ids of the live grants of actor for the client (clientID). It only reads: the ending is the engine's delete.
func liveGrants(ctx context.Context, tx pgx.Tx, actor, clientID string) ([]string, error) {
	rows, err := tx.Query(ctx, liveGrantsSQL, actor, clientID)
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

// withdrawGrant ends the grant id of a person with every token hanging on it, in ONE transaction (a redemption or a refresh racing it conflicts and runs
// again): the engine's delete (tx.Delete) by the handler for the person who (z0.AsHandlerFor), so their kind and scopes are what the rows of oauth_grant
// are asked with. A refusal of the rows matches z0.ErrForbidden, ends nothing and is logged. found is false for a grant the rows hide from the person,
// which is another person's, unknown or already ended (z0.ErrNotFound: the 404 of an unknown id, a person is not told of a grant they may not see). This
// is the person's own path (the page): a revocation no end user acts in is revokeAs the module.
func (m *Module) withdrawGrant(ctx context.Context, who z0.Principal, id string) (found bool, err error) {
	err = z0.Do(ctx, z0.AsHandlerFor(m.self, who), func(tx z0.Tx) error {
		_, e := tx.Delete("oauth_grant", id)
		return e
	})
	switch {
	case errors.Is(err, z0.ErrForbidden):
		slog.Warn("identity: the rows of oauth_grant refused a person to end a grant of theirs", "resource", "oauth_grant", "op", z0.OpDelete)
	case errors.Is(err, z0.ErrNotFound):
		slog.Warn("identity: the rows of oauth_grant hide a grant of a person from them, so it was not ended", "resource", "oauth_grant", "op", z0.OpDelete)
		return false, nil
	}
	return err == nil, err
}

// revokeAs ends the grants of actor for a client as the module itself (z0.AsHandler): no end user acts, so no person's rows decide, and the
// module's own row for oauth_grant does. A refusal or a grant the rows hide is an error to the caller, never found false: the grant and its
// tokens are still live and the caller must know. The error matches z0.ErrForbidden or z0.ErrNotFound and is logged (the refusal by z0 itself,
// naming the module).
func (m *Module) revokeAs(ctx context.Context, actor, clientID string) (found bool, err error) {
	found, err = endGrants(ctx, z0.AsHandler(m.self), actor, clientID)
	if err != nil {
		if errors.Is(err, z0.ErrNotFound) { // z0 logs a refusal; a row that hides the grant from the module is told here
			slog.Error("identity: the rows of oauth_grant hide a grant from the module, so it was not ended", "module", moduleName, "resource", "oauth_grant", "op", z0.OpDelete)
		}
		return false, fmt.Errorf("identity: the grants for the client were NOT ended, they and their tokens are still live: %w", err)
	}
	return found, nil
}

// endGrants is the ending itself, ONE z0.Do as auth: each live grant of actor for the client is deleted by the engine (its Hook, the rows of
// oauth_grant, the outbox row of the delete), and the trigger identity.grant_ended revokes every token hanging on it in the same statement (the
// codes included: a code in flight is refused at its redemption by the grant it reads), the one place that does. With no client it ends
// nothing. The engine's answers come back as they are (z0.ErrForbidden, z0.ErrNotFound): what each caller makes of them is its own.
func endGrants(ctx context.Context, auth z0.Authority, actor, clientID string) (found bool, err error) {
	if clientID == "" {
		return false, nil
	}
	err = z0.Do(ctx, auth, func(tx z0.Tx) error {
		found = false
		ids, e := liveGrants(ctx, tx.SQL(), actor, clientID)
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

// mayManage is the question about the person's own grants (the connected applications): may who list them (op list, no grant) or end this one
// (op delete, the grant as stored)? The rows of oauth_grant answer, with the closed reading: a refusal and an error both answer no. An
// application with no rule for the grants is closed. It must be asked from the goroutine of the request, whose context is the application's.
func (m *Module) mayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) bool {
	return m.permits(ctx, z0.Request{Resource: "oauth_grant", Op: op, Old: grant}, who, "a person's grants")
}

// permits puts req to the rows (m.allowed): true for an allow, false for a refusal and for an error, which is logged.
func (m *Module) permits(ctx context.Context, req z0.Request, who z0.Principal, what string) bool {
	err := m.allowed(ctx, req, who)
	if err != nil && !errors.Is(err, z0.ErrForbidden) {
		slog.Warn("identity: the question about "+what+" failed, so the answer is no", "error", err)
	}
	return err == nil
}

// ---- the pages ----

// accountPage is what the account page shows.
type accountPage struct {
	CSRF     string
	Apps     []app
	Sessions []sessionView
	Notice   string
}

// sessionView is one row of the sessions the page lists: a record of `session` (a login of the person, newest first).
type sessionView struct {
	ID        string
	Type      string // the record's kind: login (an API login) or browser (the cookie of the pages)
	CreatedAt time.Time
	Current   bool // the session of this browser
}

// sessionViews lists, in the Do of tx, the live sessions of actor: the engine's list of `session` (raw, as the page's own questions are), newest
// first. A session is live while its record's expires_at is ahead; the record has no use time, so an idle browser session is listed until its tokens lapse.
func sessionViews(tx z0.Tx, actor, current string) ([]sessionView, error) {
	//z0vet:clock a page's list of sessions: a skew moves the edge of what is listed by the skew; a session's own check (ownsLiveSession) is the database's clock
	recs, err := tx.List("session", maxSessions, z0.Eq("user_id", actor), z0.Gt("expires_at", z0.At(tx.Context()).UTC().Format(time.RFC3339Nano)))
	if err != nil {
		return nil, err
	}
	out := make([]sessionView, 0, len(recs))
	for i := len(recs) - 1; i >= 0; i-- {
		id, _ := recs[i]["id"].(string)
		kind, _ := recs[i]["kind"].(string)
		at, _ := recs[i]["created_at"].(string)
		created, _ := time.Parse(time.RFC3339Nano, at)
		out = append(out, sessionView{ID: id, Type: kind, CreatedAt: created, Current: strings.EqualFold(id, current)})
	}
	return out, nil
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
	who := m.who(bs)
	if !m.mayManage(ctx, who, z0.OpList, nil) {
		errorPage(w, http.StatusForbidden, "the rules of this application do not let you see your connected applications")
		return
	}
	pg := accountPage{Notice: notice}
	if err := z0.Do(ctx, z0.As(who), func(tx z0.Tx) (e error) { // As, not the handler: a Do of the module's own carries its mark, and the questions below are the person's (H1)
		if pg.Apps, e = m.grantsOf(tx, who); e != nil {
			return e
		}
		pg.Sessions, e = sessionViews(tx, bs.actor, family)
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
	if !uuidShaped(id) {
		errorPage(w, http.StatusNotFound, "no such application")
		return
	}
	switch found, err := m.withdrawGrant(r.Context(), m.who(bs), id); {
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

// ownsLiveSession reads whether the session id (its record, which is the family) is a live one of actor: the one scope of the page's own end, so
// an id that is another person's, unknown, ended or no uuid tells nothing (404, Law: OwnLists.end_other_notFound).
const ownsLiveSession = `SELECT EXISTS (SELECT 1 FROM sessions WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL AND expires_at > now())`

// accountEndSession is POST /account/end: end the session `id` of the person, the engine's delete of `session` by the handler for the person
// (z0.AsHandlerFor, as withdrawGrant does): its rows judge it by the kind, the user, the scopes and the handler, and the record's delete ends the
// family in the same transaction. In code, before the Do: the ownership read (an id that is not a live session of the person is a 404) and, for
// any session but this browser's own (a sign-out, which also ends the cookie), a sign-in of this browser within reauthWindow (ASVS V7.5.2), which
// the Hook of `session` waives for the handler.
func (m *Module) accountEndSession(w http.ResponseWriter, r *http.Request) {
	bs, family, id, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var no *factorNo
	err := z0.Do(ctx, z0.AsHandlerFor(m.self, m.who(bs)), func(tx z0.Tx) error {
		no = nil
		if !uuidShaped(id) {
			no = noSuchSession
			return nil
		}
		id = strings.ToLower(id) // PostgreSQL reads an upper-case uuid as the same one
		var owned, fresh bool
		if e := tx.SQL().QueryRow(ctx, ownsLiveSession, id, bs.actor).Scan(&owned); e != nil || !owned {
			if e == nil {
				no = noSuchSession
			}
			return e
		}
		if e := tx.SQL().QueryRow(ctx, freshBrowser, bs.digest, reauthWindow.Seconds()).Scan(&fresh); e != nil {
			return e
		}
		if !fresh && !strings.EqualFold(id, family) {
			no = callerStale
			return nil
		}
		_, e := tx.Delete("session", id)
		return e
	})
	switch {
	case errors.Is(err, z0.ErrForbidden):
		errorPage(w, http.StatusForbidden, "the rules of this application do not let you end a session")
		return
	case errors.Is(err, z0.ErrNotFound):
		errorPage(w, http.StatusNotFound, noSuchSession.detail)
		return
	case err != nil:
		busyPage(w, err)
		return
	}
	switch {
	case no == callerStale:
		errorPage(w, http.StatusForbidden, "ending another session needs a sign-in of the last 10 minutes: sign out here, sign in again through an application, then end it")
	case no != nil:
		errorPage(w, no.status, no.detail)
	case strings.EqualFold(id, family):
		http.SetCookie(w, sessionCookie("", -1))
		render(w, http.StatusOK, "signedout", nil)
	default:
		redirectSeeOther(w, accountPath)
	}
}

func redirectSeeOther(w http.ResponseWriter, to string) {
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusSeeOther)
}
