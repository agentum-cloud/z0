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
	"github.com/agentum-cloud/z0/internal/platform"
)

// The connected applications and the sessions of the signed-in person are the pages at /account, /account/revoke and /account/end (the browser session).
// The API has no route of its own for the grants: the person lists them at core's GET /oauth_grants (with ?expand=oauth_client for the name of the client)
// and ends one with DELETE /oauth_grants/{id}, as the rows of oauth_grant say. What a person may do with their own grants is a row of the policy, asked as
// every action is. The sessions are the records of `session`: the page lists them and ends one with the engine's delete.
const (
	accountPath   = "/account"
	accountRevoke = "/account/revoke"
	accountEnd    = "/account/end"
	maxApps       = 100 // visible grants on the account page
)

// signInFirst is what a page of the account says to a browser with no session. Its login leads back to the page that was asked, or, after a form that
// has no page of its own, to the account.
func (m *Identity) signInFirst(w http.ResponseWriter, r *http.Request) {
	m.errorPageOf(w, http.StatusUnauthorized, "you are not signed in, or your sign-in has ended. Sign in to see this page.", backTo(r))
}

// backTo is where a sign-in asked for by r leads back to: the page of the account r is for, with the passkey it names, else the account.
func backTo(r *http.Request) string {
	switch p := r.URL.Path; p {
	case accountPassword, accountPasskey, accountCodes:
		return p
	case passkeyRename, passkeyRemove:
		if id := r.FormValue("id"); uuidShaped(id) {
			return p + "?id=" + id
		}
	}
	return accountPath
}

// noSuchSession is the one 404 of ending a session.
var noSuchSession = &factorNo{http.StatusNotFound, "not_found", "no such session"}

// app is one connected application of a person: their grant to a client, as a row of the account page.
type app struct {
	ID          string
	CanEnd      bool
	ClientID    string
	Resource    string // what the grant is for: a person consents to a client for one resource at a time
	Name        string // what the client calls itself: shown only when the rows let the person get the client (oauth_client_id)
	Unknown     bool   // warn beside a visible name unless the operator or a current owner vouches for it
	Scopes      []string
	May         string // what they let, in words
	ConsentKind string
	GrantedAt   time.Time
	LastUsedAt  *time.Time // the last time a token was issued or refreshed
}

// grantsSQL picks the candidates: the live grants of the person ($1), newest first, with the use of their tokens (token is the module's Private table).
// No grant at or below the person's cut is live: every cut deletes the person's grants in its own transaction ([Identity.cutRows]); a grant at or
// below its client's mark is left out (grantStale) while the pass that ends it has not reached it.
// Law: ClientMark.marked_unlisted
const grantsSQL = `SELECT oauth_grants.id::text, oauth_grants.client_id, coalesce(oauth_grants.oauth_client_id::text, ''), oauth_grants.audience,
		oauth_grants.scopes, oauth_grants.consent_kind, oauth_grants.created_at, max(greatest(t.created_at, t.used_at))
	FROM oauth_grants LEFT JOIN token t ON t.grant_id = oauth_grants.id AND t.kind IN ('access', 'refresh')
	WHERE oauth_grants.actor_id = $1 AND oauth_grants.revoked_at IS NULL AND oauth_grants.deleted_at IS NULL AND NOT ` + grantStale + `
	  AND ($3::timestamptz IS NULL OR (oauth_grants.created_at, oauth_grants.id) < ($3, $4::uuid))
	GROUP BY oauth_grants.id ORDER BY oauth_grants.created_at DESC, oauth_grants.id DESC LIMIT $2`

// clientNameSQL is the name and warning of a live client, read raw.
const clientNameSQL = `SELECT coalesce(name, ''), NOT coalesce((source='static' OR (source='api' AND created_kind='person' AND created_via IS NULL AND ` + ownerIs + `c.created_by))),false) FROM oauth_clients c WHERE id = $1 AND deleted_at IS NULL`

type grantCandidate struct {
	app
	edge string
}

// Read the batch before asking about its rows. The questions need the same connection and snapshot.
func grantBatch(ctx context.Context, tx pgx.Tx, actor string, after *grantCandidate) ([]grantCandidate, error) {
	var at *time.Time
	var id *string
	if after != nil {
		at, id = &after.GrantedAt, &after.ID
	}
	rows, err := tx.Query(ctx, grantsSQL, actor, maxApps, at, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []grantCandidate
	for rows.Next() {
		var a grantCandidate
		var scopes string
		if err = rows.Scan(&a.ID, &a.ClientID, &a.edge, &a.Resource, &scopes, &a.ConsentKind, &a.GrantedAt, &a.LastUsedAt); err != nil {
			return nil, err
		}
		a.Scopes = strings.Fields(scopes)
		batch = append(batch, a)
	}
	return batch, rows.Err()
}

// grantsOf lists, in tx (a read-only transaction: the page writes nothing), the grants of who the rows let them get, newest first, one row for each client
// and resource (a unique index allows one live grant for each pair). The candidates are the person's own (a narrowing, never a grant of another), each kept
// when the get of that grant is allowed; the client's name and warning are shown when the get of the client the edge names is allowed, every question and read
// on tx, at its one snapshot (Law: OwnLists.person_list_exact, OwnLists.join_iff). The get must show the fields the page uses.
// Count only visible grants toward maxApps. A further visible grant is the only evidence the page may give of more.
func (m *Identity) grantsOf(ctx context.Context, tx pgx.Tx, who z0.Principal) ([]app, bool, error) {
	out := []app{}
	var after *grantCandidate
	for {
		batch, err := grantBatch(ctx, tx, who.Actor, after)
		if err != nil {
			return nil, false, err
		}
		for _, candidate := range batch {
			a := candidate.app
			get := z0.Request{Resource: "oauth_grant", Op: z0.OpGet, Old: map[string]any{"id": a.ID},
				RequireFields: []string{"client_id", "audience", "scopes", "consent_kind", "created_at", "oauth_client_id"}}
			if err := m.askIn(ctx, tx, get, who); err != nil {
				if errors.Is(err, z0.ErrForbidden) {
					continue
				}
				return nil, false, err // an incomplete read must never look like an empty list
			}
			if len(out) == maxApps {
				return out, true, nil
			}
			if candidate.edge != "" && m.shows(ctx, tx, who, "oauth_client", candidate.edge, "name") {
				if e := tx.QueryRow(ctx, clientNameSQL, candidate.edge).Scan(&a.Name, &a.Unknown); e != nil && !errors.Is(e, pgx.ErrNoRows) { // an error of the read fails the page
					return nil, false, e
				}
			}
			a.CanEnd = m.shows(ctx, tx, who, "oauth_grant", a.ID, "actor_id") && m.askIn(ctx, tx, z0.Request{Resource: "oauth_grant", Op: z0.OpDelete, Old: map[string]any{"id": a.ID}}, who) == nil
			out = append(out, a)
		}
		if len(batch) < maxApps {
			return out, false, nil
		}
		after = &batch[len(batch)-1]
	}
}

// withdrawGrant ends the grant id of a person with every token hanging on it, in ONE transaction (a redemption or a refresh racing it conflicts and runs
// again): the engine's delete (tx.Delete) by the handler for the person who (z0.AsHandlerFor), so their kind and scopes are what the rows of oauth_grant
// are asked with. A refusal of the rows matches z0.ErrForbidden, ends nothing and is logged. found is false for a grant the rows hide from the person,
// which is another person's, unknown or already ended (z0.ErrNotFound: the 404 of an unknown id, a person is not told of a grant they may not see). This
// is the person's own path (the page): a revocation no end user acts in is revokeAs the module.
func (m *Identity) withdrawGrant(ctx context.Context, who z0.Principal, id string) (found bool, err error) {
	err = z0.Do(ctx, z0.AsHandlerFor(m.self, who), func(tx z0.Tx) error {
		g, ok, e := tx.Get("oauth_grant", id)
		if e != nil {
			return e
		}
		if !ok || g["actor_id"] != who.Actor {
			return z0.ErrNotFound
		}
		_, e = tx.Delete("oauth_grant", id)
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

// revokeAs ends the grants of actor for a client as the handler itself (z0.AsHandler): no end user acts, so no person's rows decide, and the
// module's own row for oauth_grant does. A refusal or a grant the rows hide is an error to the caller, never found false: the grant and its
// tokens are still live and the caller must know. The error matches z0.ErrForbidden or z0.ErrNotFound and is logged (the refusal by z0 itself,
// naming the module).
func (m *Identity) revokeAs(ctx context.Context, actor, clientID string) (found bool, err error) {
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		n, e := endGrants(tx, z0.Eq("actor_id", actor), z0.Eq("client_id", clientID))
		found = n > 0
		return e
	})
	if err != nil {
		if errors.Is(err, z0.ErrNotFound) { // z0 logs a refusal; a row that hides the grant from the module is told here
			slog.Error("identity: the rows of oauth_grant hide a grant from the module, so it was not ended", "module", handlerName, "resource", "oauth_grant", "op", z0.OpDelete)
		}
		return false, fmt.Errorf("identity: the grants for the client were NOT ended, they and their tokens are still live: %w", err)
	}
	return found, nil
}

// endGrants is the ONE ending of grants of the module that is whole (a person's grants for a client, and, through [Identity.cutRows], every
// grant of a user at a cut; the grants of a client whose document changed are ended a chunk at a time, [Identity.endMarked]): in tx, the engine's set delete of the grants conds pick, each judged by the rows of
// oauth_grant as the authority of tx, with its Hook and its outbox row, all of them or none, whatever their number. The cascade of the edge token.grant
// ends every token hanging on each in the same transaction (the codes included: a code in flight is refused at its redemption by the grant it reads).
// With no filter it ends nothing. The engine's answers come back as they are (z0.ErrForbidden, z0.ErrNotFound): what each caller makes of them is its own.
// Law: SetWrite.set_is_each
func endGrants(tx z0.Tx, conds ...z0.Filter) (int, error) {
	if len(conds) == 0 {
		return 0, nil
	}
	return tx.DeleteWhere("oauth_grant", conds...)
}

// permits puts req to the rows (m.allowed): true for an allow, false for a refusal and for an error, which is logged.
func (m *Identity) permits(ctx context.Context, req z0.Request, who z0.Principal, what string) bool {
	return answered(m.allowed(ctx, req, who), what)
}

// permitsIn is permits read through tx (m.askIn: allowedIn), at tx's snapshot.
func (m *Identity) permitsIn(ctx context.Context, tx pgx.Tx, req z0.Request, who z0.Principal, what string) bool {
	return answered(m.askIn(ctx, tx, req, who), what)
}

// answered is true for an allow; a refusal and an error are false, and an error is logged.
func answered(err error, what string) bool {
	if err != nil && !errors.Is(err, z0.ErrForbidden) {
		slog.Warn("identity: the question about "+what+" failed, so the answer is no", "error", err)
	}
	return err == nil
}

// ---- the pages ----

// accountPage is what the account page shows. SetsUp says a second factor can be set up from here: not in an application with no pages, whose login
// takes no return, and the setting up ends on this page again.
type accountPage struct {
	connections
	CSRF, Email     string
	Factor          bool // a second factor is on: the person has recovery codes, or can make some
	Authenticator   bool // it is, or one of them is, the authenticator
	CodesLeft       int
	SetsUp          bool
	PasswordHref    string
	Apps            []app
	MoreApps        bool
	AppsShut        bool // the rows do not let the person see them
	AppsUnavailable bool // the question could not be answered
	Sessions        []sessionView
	MoreSessions    bool
	Notice          string
	Passkeys        []passkeyView
	PasskeysShut    bool   // as AppsShut
	Makes           bool   // a passkey can be made at these pages ([Identity.passkeysHere])
	Accepted        string // what the browser may tell the password manager ([acceptedPasskeys]), "" for nothing
}

// accountNotices are what the account says of what was just done, by the parameter notice.
var accountNotices = map[string]string{
	"password": "Your password is changed, and you are signed out everywhere else.",
	"passkey":  "Your passkey is ready. The next time, press “Sign in with a passkey”.",
	"removed":  "The passkey is removed. If your password manager or your device still offers it, delete it there too.",
}

// Lone says the person's one second factor is one passkey: without it only a recovery code lets them in, or an administrator.
func (p accountPage) Lone() bool { return len(p.Passkeys) == 1 && !p.Authenticator }

// Assistant says the application acts as an agent and not as the person themselves.
func (a app) Assistant() bool { return a.ConsentKind == string(z0.KindAgent) }

// sessionView is one row of the sessions the page lists: a record of `session` (a login of the person, newest first).
type sessionView struct {
	ID        string
	Type      string // the record's kind: login (an API login) or browser (the cookie of the pages)
	CreatedAt time.Time
	LastUsed  time.Time
	Current   bool // the session of this browser
}

// Browser says the session is of a browser at these pages, and not of a login by the API.
func (v sessionView) Browser() bool { return v.Type == sessionBrowser }

// sessionViews lists, in tx, the live sessions of actor, this browser first, then newest first, with one extra to detect truncation: the records of `session` the page's one filter keeps
// (identity.session_listed: not ended, not expired, and a browser session used within the idle limit in seconds, read now), raw, as the page's own
// questions are.
// Law: IdentityPredicates.live_family_listed
func sessionViews(ctx context.Context, tx pgx.Tx, actor, current string, idle float64) ([]sessionView, error) {
	rows, err := tx.Query(ctx, `SELECT s.id::text, s.kind, coalesce(s.auth_time, s.created_at), s.last_used_at FROM sessions s WHERE s.user_id = $1 AND identity.session_listed(s, $2)
		ORDER BY s.id::text = $4 DESC, s.created_at DESC, s.id LIMIT $3`, actor, idle, maxSessions+1, current)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (sessionView, error) {
		var v sessionView
		err := row.Scan(&v.ID, &v.Type, &v.CreatedAt, &v.LastUsed)
		v.Current = strings.EqualFold(v.ID, current)
		return v, err
	})
}

// accountUser reads the browser session of the request and answers the page itself when there is none (a person signs in through an application,
// which makes the session).
func (m *Identity) accountUser(w http.ResponseWriter, r *http.Request) (bs bsession, family string, ok bool) {
	bs, live, err := m.browser(r)
	switch {
	case err != nil:
		m.busyPage(w, err)
		return bs, "", false
	case !live:
		m.signInFirst(w, r)
		return bs, "", false
	}
	if err = m.pool.QueryRow(r.Context(), `SELECT family FROM token WHERE digest = $1 AND kind = 'browser'`, bs.digest).Scan(&family); err != nil {
		m.busyPage(w, err)
		return bs, "", false
	}
	return bs, family, true
}

func (m *Identity) who(bs bsession) z0.Principal {
	return z0.Principal{Actor: bs.actor, Kind: bs.kind, Claims: bs.claims()}
}

// accountGet is GET /account: the password, the second factor and the passkeys of the person of the browser session, their connected applications and their
// sessions, with a button for each.
func (m *Identity) accountGet(w http.ResponseWriter, r *http.Request) {
	bs, family, ok := m.accountUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	who := m.who(bs)
	// the rows of oauth_grant say who sees the apps. A person they refuse still has a password and a second factor to look after (the row may be the one
	// that asks for the factor), so the page leaves the apps out; to another kind it stays closed whole
	list := z0.Request{Resource: "oauth_grant", Op: z0.OpList}
	listErr := m.allowed(ctx, list, who)
	shut := !answered(listErr, "a person's grants")
	if shut && who.Kind != z0.KindPerson {
		m.errorPage(w, http.StatusForbidden, "the rules of this application do not let you see your connected applications")
		return
	}
	pg := accountPage{Email: bs.email, PasswordHref: accountPassword, AppsShut: shut, SetsUp: m.paged.Load(), Makes: m.passkeysHere(),
		Notice: accountNotices[r.URL.Query().Get("notice")]}
	ready, err := m.credentialReady(ctx, bs)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	// The page writes nothing: one REPEATABLE READ READ ONLY transaction (one snapshot, no predicate locks, it cannot abort), not a SERIALIZABLE one, so
	// that a GET anyone with a session can repeat adds no committer to the SSI pool. The questions are the person's, asked through tx (askIn), never
	// as the handler: a question of the module's own would carry its mark.
	if err := m.serializable(ctx, true, func(tx pgx.Tx) (e error) {
		pg.Apps, pg.Sessions = nil, nil
		if pg.connections, e = m.connectionsOf(ctx, tx, who); e != nil {
			return e
		}
		check := listErr
		if !shut {
			check = m.askIn(ctx, tx, list, who)
			pg.AppsShut = !answered(check, "a person's grants")
		}
		pg.AppsUnavailable = check != nil && !errors.Is(check, z0.ErrForbidden)
		if !pg.AppsShut {
			if pg.Apps, pg.MoreApps, e = m.grantsOf(ctx, tx, who); e != nil {
				return e
			}
		}
		if pg.Sessions, e = sessionViews(ctx, tx, bs.actor, family, m.idle(ctx)); e != nil {
			return e
		}
		if pg.MoreSessions = len(pg.Sessions) > maxSessions; pg.MoreSessions {
			pg.Sessions = pg.Sessions[:maxSessions]
		}
		if pg.Passkeys, pg.PasskeysShut, e = m.passkeysOf(ctx, tx, who); e != nil {
			return e
		}
		if pg.Accepted = ""; ready && pg.Makes && !pg.PasskeysShut { // (never a part of them: the password manager would forget the others)
			if pg.Accepted, e = m.acceptedPasskeys(ctx, tx, bs.actor); e != nil {
				return e
			}
		}
		return tx.QueryRow(ctx, factorStateSQL, bs.actor).Scan(&pg.Factor, &pg.Authenticator, &pg.CodesLeft)
	}); err != nil {
		m.busyPage(w, err)
		return
	}
	may := map[string]bool{}
	for i, a := range pg.Apps {
		pg.Apps[i].May = m.namedScopes(ctx, who, may, a.Scopes)
	}
	for i, k := range pg.Keys {
		pg.Keys[i].May = m.namedScopes(ctx, who, may, strings.Fields(k.Scopes))
	}
	pg.CSRF = csrf(w, r)
	w.Header().Set("Content-Security-Policy", accountCSP)
	m.render(w, http.StatusOK, "account", pg)
}

// accountPost is the part of a POST of the pages of the account that is the same for all: the form, its token, the person. It answers and returns false
// when the request is not one.
func (m *Identity) accountPost(w http.ResponseWriter, r *http.Request) (bs bsession, family, id string, ok bool) {
	if !m.posted(w, r) {
		return bs, "", "", false
	}
	if bs, family, ok = m.accountUser(w, r); !ok {
		return bs, "", "", false
	}
	return bs, family, r.PostFormValue("id"), true
}

// accountRevokeApp is POST /account/revoke: withdraw the grant `id` of the person of the browser session.
func (m *Identity) accountRevokeApp(w http.ResponseWriter, r *http.Request) {
	bs, _, id, ok := m.accountPost(w, r)
	if !ok {
		return
	}
	if !uuidShaped(id) {
		m.errorPage(w, http.StatusNotFound, "no such application")
		return
	}
	switch found, err := m.withdrawGrant(r.Context(), m.who(bs), id); {
	case errors.Is(err, z0.ErrForbidden):
		m.errorPage(w, http.StatusForbidden, "the rules of this application do not let you disconnect an application")
	case err != nil:
		m.busyPage(w, err)
	case !found:
		m.errorPage(w, http.StatusNotFound, "no such application")
	default:
		redirectSeeOther(w, accountPath)
	}
}

// ownsLiveSession reads whether the session id (its record, which is the family) is a live one of actor, by the page's one filter
// (identity.session_listed, $3 the idle limit): the one scope of the page's own end, so an id that is another person's, unknown, ended, timed out or no
// uuid tells nothing (404, Law: OwnLists.end_other_notFound).
const ownsLiveSession = `SELECT EXISTS (SELECT 1 FROM sessions s WHERE s.id = $1 AND s.user_id = $2 AND identity.session_listed(s, $3))`

// accountEndSession is POST /account/end: end the session `id` of the person, the engine's delete of `session` by the handler for the person
// (z0.AsHandlerFor, as withdrawGrant does): its rows judge it by the kind, the user, the scopes and the handler, and the record's delete ends the
// family in the same transaction. In code, before the Do: the ownership read (an id that is not a live session of the person is a 404) and, for
// any session but this browser's own (a sign-out, which also ends the cookie), a sign-in of this browser within reauthWindow (ASVS V7.5.2), which
// the Hook of `session` waives for the handler.
func (m *Identity) accountEndSession(w http.ResponseWriter, r *http.Request) {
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
		if e := platform.SQL(tx).QueryRow(ctx, ownsLiveSession, id, bs.actor, m.idle(ctx)).Scan(&owned); e != nil || !owned {
			if e == nil {
				no = noSuchSession
			}
			return e
		}
		if e := platform.SQL(tx).QueryRow(ctx, freshBrowser, bs.digest, m.idle(ctx), reauthWindow.Seconds()).Scan(&fresh); e != nil {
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
		m.errorPage(w, http.StatusForbidden, "the rules of this application do not let you end a session")
		return
	case errors.Is(err, z0.ErrNotFound):
		m.errorPage(w, http.StatusNotFound, noSuchSession.detail)
		return
	case err != nil:
		m.busyPage(w, err)
		return
	}
	switch {
	case no == callerStale:
		m.errorPageOf(w, http.StatusForbidden, "ending another session needs a sign-in of the last 10 minutes: sign in again, and then end it", accountPath)
	case no != nil:
		m.errorPage(w, no.status, no.detail)
	case strings.EqualFold(id, family):
		http.SetCookie(w, sessionCookie("", -1))
		m.render(w, http.StatusOK, "signedout", nil)
	default:
		redirectSeeOther(w, accountPath)
	}
}

func redirectSeeOther(w http.ResponseWriter, to string) {
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusSeeOther)
}
