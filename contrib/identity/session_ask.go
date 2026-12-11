// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// Session is the resource of a login that is about to be issued. It has no table (it is Unstored): only [z0.Allowed] and its permission
// table see it. Every path that issues a token or a browser session asks the table of session, in the transaction that issues, with a
// create whose New is {user, client}; a refusal issues nothing. The table in force of the resource says who may get a login: the shipped
// seed allows every create (a login of a user is the module's own business) and lets a person delete their own, and an app adds the rows
// that tighten it ("every person needs MFA": deny kind person and amr lacks mfa). With no table in force the resource is closed, so nobody
// logs in.
type Session struct{ z0.Schema }

// Unstored: a session question has no row of its own.
func (Session) Unstored() bool { return true }

// Fields of the question.
func (Session) Fields() []z0.Field {
	return []z0.Field{
		z0.String("user").MaxLen(255).Optional().Comment("The id of the user the login is for; empty for a client_credentials grant."),
		z0.String("client").MaxLen(255).Optional().Comment("The OAuth client the login is made for; empty for a login of the user's own."),
	}
}

// sessionSeed is the first table of session: every create is allowed, and a delete of a session of one's own.
const sessionSeed = `[{"name":"session","resource":"session","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
	`{"key":"issue","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}},` +
	`{"key":"end-own","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"user","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}]}}]`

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
// callback of [Module.serializable], so every run asks again and the table is read after the BEGIN. The instant of the question is the
// transaction's now(), the instant the token rows are stamped with. It answers nil (the rows allow), an error that matches errSessionRefused
// (they refuse or decide nothing), or the error of the question (never a yes).
func (m *Module) askSession(ctx context.Context, tx pgx.Tx, a sessionAsk) error {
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
		rec["user"] = a.user
	}
	if a.client != "" {
		rec["client"] = a.client
	}
	req := z0.Request{Resource: "session", Op: z0.OpCreate, New: rec, At: now}
	who := z0.Principal{Actor: a.actor, Kind: a.kind, Claims: map[string]any{"amr": amr, "auth_time": auth.Unix()}}
	if f := m.spy.Load(); f != nil {
		(*f)(req, who)
	}
	switch err := m.allowed(ctx, req, who); {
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
// routes the user before the consent page. The authoritative question is asked again by issueCode in the transaction that issues. A refusal
// is lifted by a second step only when the rows refused (never when none decided: StepUp.lean undetermined_never_challenges), the
// session was a password login (a mail code never makes mfa) and the same question with the methods `pwd otp mfa` at age 0 is allowed.
func (m *Module) askCode(ctx context.Context, c client, bs bsession) (v issueVerdict, err error) {
	a := browserAsk(c, bs, z0.NarrowKind(z0.ParseKind(c.ceiling), bs.kind))
	err = m.serializable(ctx, true, func(tx pgx.Tx) error {
		v = issueAllowed
		e := m.askSession(ctx, tx, a)
		if e == nil || !errors.Is(e, errSessionRefused) {
			return e
		}
		if v = issueDenied; errors.Is(e, z0.ErrUndetermined) || !slices.Contains(bs.amr, "pwd") {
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
