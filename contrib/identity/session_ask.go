// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// Session is the resource of a login: the record of the family of tokens one login made (the API's access and refresh tokens, or the
// browser's cookie), the table sessions. Every path that issues a token or a browser session first asks the table of session, in the
// transaction that issues, with a create whose New is {user_id, client_id}; a refusal issues nothing. Then, in the same transaction, the module
// makes the record (id = the family). The record is immutable: made by a login, listed and read by its user, and deleted, which revokes the
// family in the same transaction (the trigger identity.session_deleted); [Identity.Verify] never reads it. The table in force says who may get a
// login: the shipped seed allows every create (a login of a user is the module's own business), lets a person read and delete their own, and
// an app adds the rows that tighten it ("every person needs MFA": deny kind person and amr lacks mfa). With no table in force the resource is
// closed, so nobody logs in. A client's tokens (a code grant, client_credentials) make no record.
type Session struct{ z0.Schema }

// Immutable: a session is made, read and deleted, never written, and never restored (an Immutable resource has no restore: the family stays
// ended).
func (Session) Immutable() bool { return true }

// Session kinds.
const (
	sessionLogin   = "login"   // an API login: access and refresh tokens
	sessionBrowser = "browser" // the cookie of the provider's pages
)

// Fields of the session. amr, last_used_at and expires_at are the database's (the triggers of migrations/20261231000002_identity_sessions.sql).
// A question has the user and the client only, so the other members are set by the record's create.
func (Session) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("kind").Values(sessionLogin, sessionBrowser).Default(sessionLogin).Comment("login: access and refresh tokens; browser: the cookie of the pages."),
		z0.Time("auth_time").Optional().Label("Signed in at").Comment("When the user signed in."),
		z0.String("client_id").MaxLen(255).Optional().NotEdge().Comment("Asked only: the OAuth client the login is made for, by its public identifier; empty for a login of the user's own. A client's tokens make no record. Not an edge: a Client Identifier URL names no record."),
		z0.String("amr").MaxLen(100).Generated().Label("Signed in with").Comment("The methods of the login, separated by spaces (RFC 8176), as the newest token of the family says."), //mutant:equivalent const-swap a trigger of the database writes it (Generated), no body does: nothing is held to the bound
		z0.Time("last_used_at").Generated().Comment("Of a login, when it was made (a use does not move it); of a browser session, its last use."),
		z0.Time("expires_at").Generated().Comment("When the family's tokens end: the longest of them at the login, raised by each refresh to the end of its new token, lowered to the instant the last live token is revoked."),
		z0.String("client_ids").MaxLen(maxClientsList).Generated().Comment("Of a browser session: the OAuth clients given an ID token whose sid is this session, by their client_id, separated by spaces, each once. Each of them that has a backchannel_logout_uri is told when the session ends (OpenID Connect Back-Channel Logout)."),
	}
}

// maxClientsList is the stated bound of a session's client_ids: the list grows only by a code the person redeems for a client they consented to.
const maxClientsList = 16000

// Edges: user is the account the login is for (the column user_id). A delete of the user deletes its records, each judged by the rows of
// session (the rule ends-with-user of the seed): the cascade of a user's delete ends the family of every login of the user.
// Law: SessionRecord.user_delete_ends_records
func (Session) Edges() []z0.Edge {
	return []z0.Edge{z0.To("user", User{}).Immutable().Cascade()}
}

// Hook keeps the record to the module's logins: a create made by any other handler (a person, a key, another module) is refused, and the delete of a family that is not the caller's own current one of a live user needs a fresh login (a
// 401 step-up that comes after the rows: a family the caller cannot get stays a 404, a delete the rows refuse a 403). A record whose user is
// gone asks none: the user's delete is stored before its cascade runs, every verifier refuses the tokens of a deleted user, so the family is
// dead already and the step-up would guard nothing (the rows of user, which may ask auth_age, judged the deleter). The module's own page,
// which checks its browser session's login time in code, passes.
//
// Law: SessionRecord.record_only_by_issue
func (Session) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, _ map[string]any) error {
		switch {
		case req.Op == z0.OpCreate && req.Handler != handlerName:
			return errors.New("a session is made by a login of the module, not here")
		case req.Op == z0.OpDelete && req.Handler != handlerName && !endsFresh(ctx, req):
			// Law: SessionRecord.delete_stepup_after_scope
			uid, ok := req.Old["user_id"].(string)
			if !ok || uid == "" {
				return z0.StepUp(int(reauthWindow.Seconds())) // a record that names no user is no record of a deleted one: fail closed
			}
			_, live, err := z0.ReaderFrom(ctx).Get("user", uid) // raw and live: the user's own delete is stored when its cascade runs
			if err != nil {
				return err
			}
			if live {
				return z0.StepUp(int(reauthWindow.Seconds()))
			}
		}
		return nil
	}
}

// endsFresh says the request may end the family req.Old["id"] with no new login: it is the caller's own current family (the claim sid), or the
// caller is a person's own login ([freshLogin]) of at most reauthWindow. A key and a connector's token are never fresh.
func endsFresh(ctx context.Context, req z0.Request) bool {
	p, ok := z0.PrincipalFrom(ctx)
	if !ok {
		return false
	}
	own, _ := req.Old["id"].(string) // req.ID is the request's, not the record's
	if sid, _ := p.Claims["sid"].(string); sid != "" && strings.EqualFold(sid, own) {
		return true
	}
	return freshLogin(p, req.At)
}

// freshLogin says p is a person's own login (an access token or the browser session of a page, no client, no agent behind it) of at most reauthWindow at
// the instant at: the one rule of a fresh login, which a session's end and a key's mint both ask. A key and a connector's token are never fresh.
func freshLogin(p z0.Principal, at time.Time) bool {
	authTime, _ := p.Claims["auth_time"].(int64)
	return ownLogin(p) && !fromClient(p) && p.Kind == z0.KindPerson && p.Via == "" &&
		!time.Unix(authTime, 0).Before(at.Add(-reauthWindow))
}

// sessionSeed is the first table of session: every create is allowed (the question of an issue, and the module's own record), a person reads
// their own sessions and deletes them.
const sessionSeed = `[{"name":"session","resource":"session","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"inputs":[` + userLiveInput + `],"rows":[` +
	`{"key":"issue","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}},` +
	`{"key":"identity-writes-session","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},` +
	`{"key":"module-ends-sessions","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":false},{"field":"$request.anonymous","eq":false}]},"then":{"effect":"allow"}},` +
	`{"key":"read-own","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"user_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` +
	`{"key":"end-own","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"user_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` +
	endsWithUserRow + `]}}]`

// userLiveInput and endsWithUserRow are the pair a record of a user's own (a session, a link) carries so that the delete of its user ends it: the
// input counts the live users the record names, and the row allows the delete of a record whose user is gone. Request.Outer is no atom of a
// condition, so the kid's own record says it; while the user lives the row opens nothing. Whoever the rows let delete the user ends what is theirs
// (data: no role is named, and an app may replace the table with a new version).
const (
	userLiveInput   = `{"name":"user_live","value":{"count":{"resource":"user","where":{"field":"id","eq":{"ref":"$record.user_id"}}}}}`
	endsWithUserRow = `{"key":"ends-with-user","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$input.user_live","eq":0}]},"then":{"effect":"allow"}}`
)

// errSessionRefused is the answer of the table of session to an issue: the rows say no, or no row decides (the error also matches
// [z0.ErrForbidden] and, when no row decided, [z0.ErrUndetermined]).
var errSessionRefused = errors.New("identity: the rows of session do not let this login be issued")

// sessionAsk is what an issue says of itself: who the tokens are for (actor; user is the user, "" for a client's own grant), the client, the
// kind, the methods of the login and its instant (nil: now, a login).
type sessionAsk struct {
	actor, user, client string
	kind                z0.Kind
	amr                 []string
	authTime            *time.Time
}

// askSession puts the question of an issue to the table of session, inside tx, the transaction that issues: it must be called from the
// callback of [Identity.serializable], so every run asks again and the table is read after the BEGIN. The reads of the question (the active
// version, its rows, the record, each Exists and $input count) are statements of tx itself ([z0.AllowedIn]): on its one connection, in its
// SERIALIZABLE snapshot with its SIRead locks, so a writer that takes the allowance away and ends the user's families (a sweep) conflicts
// with this issue, and no second connection is taken while tx is open. The instant of the question is the transaction's now(): the token
// rows of a login store it as their auth_time and count their expires_at from it, while their created_at (and the session record's auth_time) is
// z0.At, the request's clock (IdentityPredicates models that one). It answers nil (the rows allow), an error that matches errSessionRefused (they refuse or decide nothing),
// or the error of the question (never a yes).
// Law: SessionAsk.asked_keeps_cut
func (m *Identity) askSession(ctx context.Context, tx pgx.Tx, a sessionAsk) error {
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	auth := now
	if a.authTime != nil && a.authTime.Before(now) { // a login of the future has the age 0, never a negative one
		auth = *a.authTime
	}
	amr := a.amr
	if amr == nil {
		amr = []string{} // the known empty set, never NULL
	}
	rec := map[string]any{}
	if a.user != "" {
		rec["user_id"] = a.user
	}
	if a.client != "" {
		rec["client_id"] = a.client
	}
	req := z0.Request{Resource: "session", Op: z0.OpCreate, New: rec, At: now}
	who := z0.Principal{Actor: a.actor, Kind: a.kind, Claims: map[string]any{"amr": amr, "auth_time": auth.Unix()}}
	if f := m.spy.Load(); f != nil {
		(*f)(req, who)
	}
	switch err := m.askIn(ctx, tx, req, who); {
	case err == nil:
		return nil
	case errors.Is(err, z0.ErrForbidden):
		return fmt.Errorf("%w: %w", errSessionRefused, err)
	default:
		return err
	}
}

// issueVerdict is what the rows of session say of a code about to be made from a browser session.
type issueVerdict int

const (
	issueAllowed issueVerdict = iota
	issueStepUp               // refused, and a second step and a fresh login would make the rows allow it
	issueDenied               // refused (or decided by no row), and nothing the user can do lifts it
)

// askCode puts the question of a code of client c made from the browser session bs, in a transaction of its own: the verdict that
// routes the user before the consent page. It is the one asker that is not an issue: its transaction is
// REPEATABLE READ READ ONLY and writes nothing, so no family is issued on its answer, and the authoritative question is asked again by
// issueCode, in the SERIALIZABLE transaction that issues. It still asks through its own transaction ([z0.AllowedIn]): one connection. A refusal
// is lifted by a second step only when the rows refused (never when none decided), the
// session was a password login (a mail code never makes mfa) and the same question with the methods `pwd otp mfa` at age 0 is allowed.
// Law: StepUp.undetermined_never_challenges
func (m *Identity) askCode(ctx context.Context, c client, bs bsession) (v issueVerdict, err error) {
	a := browserAsk(c, bs, consentKind(c, bs.kind))
	err = m.serializable(ctx, true, func(tx pgx.Tx) error {
		v = issueAllowed
		e := m.askSession(ctx, tx, a)
		if e == nil || !errors.Is(e, errSessionRefused) {
			return e
		}
		if v = issueDenied; errors.Is(e, z0.ErrUndetermined) || !slices.Contains(bs.amr, amrPassword) {
			return nil
		}
		up := a
		up.amr, up.authTime = joinedAMR([]string{amrPassword}), nil
		switch e = m.askSession(ctx, tx, up); {
		case e == nil:
			v = issueStepUp
		case errors.Is(e, errSessionRefused):
			return nil
		}
		return e
	})
	return v, err
}

// browserAsk is the ask of a code made for client c from the session bs: the session's own methods and login time.
func browserAsk(c client, bs bsession, kind z0.Kind) sessionAsk {
	return sessionAsk{actor: bs.actor, user: bs.actor, client: c.id, kind: kind, amr: bs.amr, authTime: &bs.authTime}
}

// personAsk is the ask of a login of a user.
func personAsk(user string, amr []string) sessionAsk {
	return sessionAsk{actor: user, user: user, kind: z0.KindPerson, amr: amr}
}
