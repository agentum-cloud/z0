// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/jackc/pgx/v5"
)

// ErrForbidden matches the error of a question [Allowed] answers no to: errors.Is(err, z0.ErrForbidden) (Experimental).
var ErrForbidden = model.ErrForbidden

// ErrUndetermined matches the error of a question [Allowed] answers no to because no row of the table in force decided it (the rows say
// nothing of the request, or one could not be computed), or because the resource has no table in force: errors.Is(err, z0.ErrUndetermined).
// Such an error matches [ErrForbidden] too; one that a deny row caused matches [ErrForbidden] only (Experimental).
var ErrUndetermined = model.ErrUndetermined

// Allowed asks whether the rules of the app allow req by p, as they would judge a real request of p, and answers only that: nil for yes,
// an error that matches [ErrForbidden] for no, and any other error (the database's, a context of a hook that has returned) for "could not
// ask", which is never a yes (Experimental). It executes nothing and returns no context, so p never becomes the actor
// of anything the caller does: it is for a module that has authenticated a person by a channel z0 does not see (a cookie page), or that
// must judge an authority it stored (a step of a flow), and not a way to act as p. A rule cannot ask (a question inside a question is refused).
// A question whose answer decides a write of a transaction of the module's own is asked with [AllowedIn] on that transaction, so that the
// write and the question are serialized together (its contract is in its doc and in docs/stability.md).
// A Hook may ask from several goroutines: its questions and its own reads go one at a time over the one connection of the transaction. A rule
// that asks reads through the transaction it is asked in (it takes no second connection); a handler or a public page, which holds none,
// reads in a snapshot of its own. A rule must ask from the goroutine it is called on: the Reader a rule is given, which its question reads
// through, is the one connection of the transaction and is not safe for several goroutines (only a Hook's reads and questions share a lock).
//
// The request is built as the API builds one for p: its Actor, Via, Kind (lowered as a token's is, so a kind a token cannot have is
// unknown), Scopes, Audience and Claims are p's ([PrincipalFrom] in a rule), the check of scopes is the request's (p's CheckScopes, or a scope of the catalogue of the app in p's Scopes), and At and ID are req's
// when set, else those of the context (the instant and the id of the request a Hook is running in, else the time of the question and none);
// the chain of writes of that request is not inherited: the rule meets no Outer, as p's own request would not have one.
// The audience of p is not checked, as with [As]: the question never left the process, so there is no token of another service
// to refuse; the caller vouches for p. Resource, Op, Action, Old, New and Writers say what is asked, in the
// shape a real request of that operation has: a get, a delete and a restore name the stored record (Old), an update and a patch carry Old
// and New, a create New only, a list neither; any other shape, and an Outer, are refused. A deleted record is asked about by a restore and
// by a get that sets IncludeDeleted only; a stored record is judged as stored, its writers included, and what the caller says of it (Old,
// Writers) is not tested; an id that is not stored at all is judged on the record given. The zero Principal asks as a
// visitor: no actor, no token, the kind unknown and $request.anonymous true (a module's public page, such as dynamic client registration,
// asks so; only an allow row marked "anonymous": true admits it). An empty Actor with anything else set, an invalid Actor, a resource that does not exist or has no rule, a context that is not one of an app, and a rule that fails all refuse:
// the answer is never yes by default: the errors are an error that matches [ErrForbidden] (the rules say no, or the question cannot be asked
// as a real request), the database's error (the transaction may be run again by the Store) and the error of a Hook's context that has
// returned; only nil is a yes, and the caller treats every other error as "not allowed", ErrForbidden being the only one that says the rules refused ([ErrUndetermined] says, besides, that no row decided: a deny row's refusal does not match it). The rule meets p in a context made for the question: marked, so that no request, handler api or
// mcp command runs from it as p, and with no Reader and no Writer of a hook; req's Handler and the handler mark of ctx (a question asked inside a
// [Do] of [AsHandler]) are dropped, so the question is never a handler's own. A refusal holds no rule text and no row: only the code, the
// scopes a token lacks and the login a step-up asks for ([WriteInsufficientScope] answers the last two). Inside a [Hook] it reads through the transaction of the
// write (a rule's Exists sees the rows the write sees) and writes nothing; anywhere else it reads in a snapshot of its own.
//
// An entry of [Handler.Only] is refused to every question, as to every request that is not its owner's, with one exception: the owner judging
// its caller. Asked with the context of the owner's own Do ([Tx.Context] of a [Do] of [AsHandlerFor]) for the principal that Do acts for (the same
// Actor, Kind and Via) the question passes the claim, and the rows judge it unmarked, as if the action were not claimed: the override of an action
// asks so before it writes. When that Do started from a request, p must also be the principal the request's verifier gave (the same Actor, Kind
// and Via, and each of the claims token_kind, auth_time and amr p carries the verified one: pass [PrincipalFrom] of the request), and the rows
// judge THAT principal with its login, never the claims p carries; a Do off a request (a job) is judged as p without those claims, so a row that
// reads the login refuses. Outside that Do (a Hook, a question, any other context) or for any other principal it stays refused.
//
//	if err := z0.Allowed(ctx, z0.Request{Resource: "order", Op: z0.OpCreate, New: rec}, who); err != nil {
//		return err // who may not create it
//	}
func Allowed(ctx context.Context, req Request, p Principal) error {
	req.Handler = "" // a caller's question is never marked: only z0's own (allowedAs) carries the mark of the write it asks for
	if h, judged := ownerAsking(ctx, p); h != "" {
		ctx, p = engine.AsOnlyOwner(ctx, h), judged
	}
	return allowedAs(ctx, req, p)
}

// AllowedIn is [Allowed] that reads through tx, a transaction the caller opened with [Serializable] (or a [Do]'s [Tx.SQL]) instead of in a
// snapshot of its own (Experimental): the active version, its rows, the record and every read a rule makes (an Exists, a count) are
// statements of tx, on its one connection, at its snapshot, and a run of tx again asks again. A module whose write is decided by the answer asks
// so, because a question read in another snapshot can be stale when the write commits, and because a transaction that holds a connection and
// waits for a second one blocks a pool smaller than the writers that wait (n concurrent callers on a pool of n deadlock). The question, the
// context, the principal and every answer are those of [Allowed]. The context must be one of an app.
//
// The contract (Experimental, docs/stability.md, "AllowedIn"): tx is a transaction of the app's own pool (the one [Serializable] or a
// [Do] opened: a transaction of another pool or database reads another database's rows); it is SERIALIZABLE when the answer decides a write
// of the same transaction (at REPEATABLE READ the question and the write can both commit next to a writer that takes the allowance away: write
// skew), and REPEATABLE READ READ ONLY when it decides only what a read shows; and it is used from one goroutine, as the pgx transaction is. A nil tx,
// and a transaction that runs at any other level (asked of the database, once: one begun with [ReadCommittedTx], a savepoint of one, an app's own
// pgx transaction at READ COMMITTED or REPEATABLE READ that writes) are a refusal (an error that matches [ErrForbidden]), never a panic.
// Law: SessionAsk.asked_keeps_cut
func AllowedIn(ctx context.Context, tx pgx.Tx, req Request, p Principal) error {
	a, _ := ctx.Value(appKey{}).(*App)
	var st *postgres.Store
	if a != nil {
		st, _ = a.store.(*postgres.Store) // the store New made: a test may wrap it, and then asks no AllowedIn
	}
	if st == nil || tx == nil {
		return &model.Refusal{Resource: req.Resource}
	}
	// the judge's read at READ COMMITTED (or in a REPEATABLE READ write): a writer that takes the allowance away commits beside it unseen. The level
	// is the database's answer, never the Go type of tx: a savepoint, a wrapper and an app's own transaction are judged by what they run at
	switch ok, err := postgres.HoldsAQuestion(ctx, tx); {
	case err != nil:
		return err
	case !ok:
		return fmt.Errorf("%w: z0.AllowedIn: the transaction is neither SERIALIZABLE nor REPEATABLE READ READ ONLY, so it cannot hold the question (ask in a Serializable one, or a ReadOnlyTx one for a read)", model.ErrForbidden)
	}
	reads := st.On(ctx, tx)
	return Allowed(model.WithAsker(ctx, func(c context.Context, q Request) error { return engine.AllowedIn(c, reads, a.peers, q) }), req, p)
}

// ownerAsking is the handler of the Do whose own context ctx is when that Do acts for who ([AsHandlerFor]: its actor has who's Actor, Kind and
// Via) and who is the principal the Do recorded from its request's verifier (the same Actor, Kind and Via, and each login claim who carries the
// recorded one), with the principal the rows then judge: the recorded one, or who without its login claims when the Do recorded none. "" for any
// other context (no Do, a Hook, a question, a Do of [AsHandler] or [As]) and any other who.
// Law: ModuleWrite.only_owner_asks
func ownerAsking(ctx context.Context, who Principal) (string, Principal) {
	a := model.ActorFrom(ctx)
	if _, inDo := ctx.Value(doKey{}).(*doState); !inDo || model.InHook(ctx) || model.IsQuestion(ctx) || a.Handler == "" || a.ID == "" ||
		a.ID != who.Actor || a.Via != who.Via || a.Kind != who.Kind {
		return "", who
	}
	rec, _ := ctx.Value(recordedKey{}).(*Principal)
	if rec == nil {
		return a.Handler, withoutLogin(who)
	}
	if rec.Actor != who.Actor || rec.Via != who.Via || rec.Kind != who.Kind {
		return "", who
	}
	for _, k := range verifierClaims {
		if v, ok := who.Claims[k]; ok && !reflect.DeepEqual(v, rec.Claims[k]) {
			return "", who
		}
	}
	return a.Handler, *rec
}

// allowedAs is Allowed with req's handler mark kept: the create question of a version life (versionlife.MayCreate), whose req is the
// engine's own Request of a write, so a handler's create is asked with its mark, as its write is judged (D209).
func allowedAs(ctx context.Context, req Request, p Principal) error {
	ask := model.AskerFrom(ctx)
	qctx, ok := questionAs(ctx, p)
	if ask == nil || !ok {
		return &model.Refusal{Resource: req.Resource}
	}
	return ask(qctx, req)
}

// questionAs is the context a rule meets p in (and the one a masked read of p is made in: [readAsRun]): marked, so no request runs from it as
// p, and with no Reader and no Writer of a hook. A visitor (the zero Principal) is no actor, no token, $request.anonymous true. It is false when
// the question cannot be asked: one inside a question, an empty Actor with anything else set, an Actor or Via that is not text.
// The actor keeps ctx's handler mark ([asPrincipal]'s into serves AsHandlerFor too); the engine clears it where every question and masked
// read enters (withoutChain).
func questionAs(ctx context.Context, p Principal) (context.Context, bool) {
	if model.IsQuestion(ctx) {
		return nil, false
	}
	ctx, ok := asPrincipal(ctx, p)
	if !ok {
		return nil, false
	}
	return markQuestion(ctx), true
}

// markQuestion is ctx as a rule meets it in a question: marked, with none of the services of a hook (Reader, Writer, Getter, step).
func markQuestion(ctx context.Context) context.Context {
	return model.WithHooked(model.WithQuestion(ctx), nil)
}

// allowedOwn is allowedAs for the write's own authority: the question is asked in ctx's Actor as it is, so it carries what the write
// carries (an AsHandler write has the handler's mark and no id, and is no visitor), never an Actor rebuilt from a Principal.
func allowedOwn(ctx context.Context, req Request) error {
	ask := model.AskerFrom(ctx)
	if ask == nil || model.IsQuestion(ctx) {
		return &model.Refusal{Resource: req.Resource}
	}
	return ask(markQuestion(ctx), req)
}

// asPrincipal is ctx as the API builds it for a request of p (actor, via, kind, scopes, token): what a question and [As] share. A visitor
// (the zero Principal) is no actor, no token, $request.anonymous true. It is false for an empty Actor with anything else set, and for an
// Actor or Via that is not text.
func asPrincipal(ctx context.Context, p Principal) (context.Context, bool) {
	visitor := p.Actor == "" && p.Via == "" && p.Kind == "" && p.Scopes == nil && p.Audience == nil && p.Claims == nil && !p.CheckScopes
	if p.Actor == "" && !visitor || !utf8.ValidString(p.Actor) || strings.ContainsRune(p.Actor, 0) ||
		!utf8.ValidString(p.Via) || strings.ContainsRune(p.Via, 0) || strings.Contains(p.Actor, model.ViaSep) {
		return nil, false
	}
	if visitor {
		return model.WithActor(ctx, model.Actor{Anonymous: true, Handler: model.InternalFrom(ctx)}), true
	}
	cfg := authConfig{}
	if a, _ := ctx.Value(appKey{}).(*App); a != nil { // the catalogue of the app, so the scope check is the real request's
		cfg.names = a.scopeNames
	}
	return cfg.into(ctx, p), true
}

// withoutLogin is p without the claims only a verifier may set: token_kind, auth_time and amr (the login of a person, the documented direct row and the
// age of the login). A module's code names a Principal, so it cannot say "this is a login". The map stays non-nil when p had one, or a
// Principal with only a token_kind and no actor would turn into a visitor.
func withoutLogin(p Principal) Principal {
	if p.Claims != nil {
		p.Claims = maps.Clone(p.Claims)
		for _, k := range verifierClaims {
			delete(p.Claims, k)
		}
	}
	return p
}

// verifierClaims are the claims only a verifier may set: the kind of the token and how and when its login was proven.
var verifierClaims = [...]string{"token_kind", "auth_time", "amr"}

// WriteInsufficientScope answers r when err, an error of [Allowed], refuses for scopes the token lacks: the 403 insufficient_scope the
// API gives, with the scope member and, under WithAuth, the WWW-Authenticate challenge; and when it refuses for a login the rows would
// allow if it were stronger (newer, or of other methods): the 401 of RFC 9470 [WriteStepUp] writes, with the acr_values and max_age the
// rows ask for, as the API answers. r is the request being served. It writes nothing and says false for any other error. For a route a
// module serves itself (Experimental).
func WriteInsufficientScope(w http.ResponseWriter, r *http.Request, err error) bool {
	ref, ok := errors.AsType[*model.Refusal](err)
	switch {
	case !ok:
		return false
	case len(ref.Scopes) > 0:
		rest.InsufficientScope(w, r, ref.Scopes)
	case ref.Why != nil && ref.Why.StepUp:
		rest.StepUp(w, r, ref.Why.AcrValues, ref.Why.MaxAge)
	default:
		return false
	}
	return true
}

// WriteStepUp answers r with the 401 insufficient_user_authentication of RFC 9470: the WWW-Authenticate challenge asks for a login of
// acrValues ("" for none) at most maxAge seconds old (negative for none), naming the metadata document under WithAuth, with
// Cache-Control: no-store and a problem that carries acr_values and max_age. r is the request being served. For a route a module
// serves itself (Experimental).
func WriteStepUp(w http.ResponseWriter, r *http.Request, acrValues string, maxAge int) {
	rest.StepUp(w, r, acrValues, maxAge)
}

// ask is the Asker of the app outside a hook: the rules are asked in a read-only snapshot of the store.
func (a *App) ask(ctx context.Context, req Request) error {
	return a.store.View(ctx, func(tx model.Tx) error { return engine.AllowedIn(ctx, tx, a.peers, req) })
}
