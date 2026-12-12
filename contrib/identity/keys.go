// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// APIKey is the resource of the keys (z0k_...) a user minted: the table api_keys. A user lists, reads, renames and deletes their own
// keys through the API; nobody creates one there (only POST {Prefix}/keys does, which shows the key once), changes its scopes or
// audiences, or restores a deleted one: a deleted key stays revoked. The key is a Digest field of core: z0 draws it, answers it once and
// keeps only its SHA-256 in the column digest (the verifier looks a presented key up by it); `prefix` is its hint, the first ten characters,
// made by core with the key. A key a person makes is `active` at once; one made for an agent or a service by no person is `pending`, with no
// key, until a person runs the action `activate` (POST /api_keys/{id}/activate) and is shown the key then, within 24 hours. scopes and
// audience are lists separated by spaces, as OAuth writes scope.
type APIKey struct{ z0.Schema }

// Scopes declares identity:keys, the scope that mints keys, which no operation of the resource names.
func (APIKey) Scopes() []string { return []string{keysScope} }

// Actor: the id of a key is the Via of an agent's token, so a create names none.
func (APIKey) Actor() bool { return true }

// Fields: the member `actor` is the id of the user the key acts as.
func (APIKey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100).Comment("What the key is for."),
		z0.String("actor").MaxLen(255).Filter().Immutable().Comment("The id of the user the key acts as."),
		z0.String("prefix").HintOf("digest", 10).Comment("The first characters of the key, to tell keys apart; none while the key is pending."),
		z0.String("scopes").MaxLen(2000).Immutable().Comment("The scopes of the key, separated by spaces."),
		z0.String("audience").MaxLen(2000).Immutable().Comment("The addresses the key is for, separated by spaces."),
		z0.Time("expires_at").Optional().Immutable().Comment("When the key stops working; none: it does not expire."),
		z0.Time("last_used_at").Generated().Comment("The last use, to the minute: usage tracking written by the verifier, so a use changes no version and no ETag."),
		z0.String("minted_by_family").MaxLen(36).Optional().Immutable().Comment("The family of tokens the key was made from; informational, revoking the family does not revoke the key."),
		z0.String("kind").MaxLen(10).Optional().Immutable().Comment("What the key was declared at its mint: agent or service; none for a key made before the kind existed."),
		z0.Enum("status").Values(statusPending, statusActive).Default(statusPending).Strict().Comment("pending: made, not yet activated by a person, no key exists; active: the key works. Moves by activate alone."),
		z0.String("digest").Digest(prefixKey).Comment("The SHA-256 of the key, in hex: the key itself is shown once and kept nowhere."),
		z0.String("minted_by_token").Secret().HookSet().Comment("The minter's access token at the mint, which a trigger finds live or refuses the key: always empty here."),
	}
}

// The status of a key.
const (
	statusPending = "pending"
	statusActive  = "active"
)

// moveActivate is the one action of a key.
const moveActivate = "activate"

// Actions: the one step of a key's life, the person's activate of a pending key. A person's own create does it in the same write.
func (APIKey) Actions() []z0.Action {
	return []z0.Action{z0.Act(moveActivate).Sets("status", statusActive).From(statusPending)}
}

// minting marks a write only this module makes (a client cannot set it): the mint's create, and the activate route of a pending key. It holds
// what the gate of the mint read in code: the id of the minter's access token (the trigger reads it again in the write's transaction) and its
// scopes and audiences as the minter read them.
type minting struct {
	token          string
	held, audience []string
}

// mintingKey is the context key of a minting.
type mintingKey struct{}

// missingScope is the first scope a key needs that held lacks: identity:keys and the key's own, "" when none.
func missingScope(held []string, scopes string) string {
	for _, s := range append([]string{keysScope}, strings.Fields(scopes)...) {
		if !slices.Contains(held, s) {
			return s
		}
	}
	return ""
}

// within says every audience of want is one of held's.
func within(held, want []string) bool {
	return !slices.ContainsFunc(want, func(a string) bool { return !slices.Contains(held, a) })
}

// activateGate is the gate of the mint for the action activate, which a person's create that ends active is too, asked in code whatever the
// rows of the table say: the write is one the module gated (a person's access token of a login, fresh: see activate and mint; core makes the
// activate for a direct person alone), the caller is the key's actor, the token holds identity:keys and the key's scopes and audiences. A refusal is the
// rule's answer (ErrAsRule: 403, 404 for a key the caller cannot get, so no key is told of), and a missing scope is the scope challenge.
func activateGate(ctx context.Context, req z0.Request) error {
	mk, ok := ctx.Value(mintingKey{}).(minting)
	if !ok {
		return errors.New("a key is activated at POST /api_keys/{id}/activate")
	}
	actor, _ := req.Old["actor"].(string)
	if actor == "" || actor != req.Actor {
		return z0.ErrAsRule
	}
	scopes, _ := req.Old["scopes"].(string)
	if s := missingScope(mk.held, scopes); s != "" {
		return z0.InsufficientScope(s)
	}
	audience, _ := req.Old["audience"].(string)
	if !within(mk.audience, strings.Fields(audience)) {
		return z0.ErrAsRule
	}
	return nil
}

// Hook refuses every create of a key made through the API but the mint's (POST {Prefix}/keys), whose key's scopes it keeps within the
// minter's (the engine answers insufficient_scope with its challenge) and whose minter's token it names. It never sees the key: core makes
// it after the Hook. It refuses the activate (the route's, or the person's create that ends active) unless it passes activateGate. The members
// the verifier reads are Immutable, so no rule may widen a key or give it to another user.
// It refuses a restore whoever rules the keys: a deleted key stays revoked (a restore would skip the checks of the mint).
func (APIKey) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpRestore {
			return errors.New("a key that was deleted is not restored")
		}
		if req.Action == moveActivate {
			if err := activateGate(ctx, req); err != nil {
				return err
			}
			mk, _ := ctx.Value(mintingKey{}).(minting) // the gate found it
			rec["minted_by_token"] = mk.token          // the trigger api_keys_activator_check finds the token live in this write, as the mint's
		}
		if req.Op != z0.OpCreate {
			return nil
		}
		mk, ok := ctx.Value(mintingKey{}).(minting)
		if !ok {
			return errors.New("a key is made at POST /keys, not here")
		}
		scopes, _ := rec["scopes"].(string)
		if s := missingScope(mk.held, scopes); s != "" {
			return z0.InsufficientScope(s)
		}
		rec["minted_by_token"] = mk.token
		return nil
	}
}

const (
	kindAgent   = "agent" // the kinds a key may have: a person logs in and does not hold a key
	kindService = "service"
)

// bearerRoutes serves the routes that need a token (POST {Prefix}/keys, /password and /email, GET /sessions, DELETE /sessions/{id}, the routes of /mfa) behind
// WithAuth: they cannot be public.
func (m *Module) bearerRoutes(next http.Handler) http.Handler {
	p := m.cfg.Prefix
	mux := http.NewServeMux() // no "/" pattern: a path it does not know is next's, never the mux's redirect or 404
	taken := map[string][]string{}
	for _, rt := range []struct {
		pattern string
		h       http.HandlerFunc
	}{
		{"POST " + p + "/keys", func(w http.ResponseWriter, r *http.Request) { m.mint(w, r, next) }},
		{"POST " + p + "/password", m.changePassword},
		{"POST " + p + "/email", m.changeEmail},
		{"GET " + p + "/sessions", m.listSessions},
		{"DELETE " + p + "/sessions", m.endOtherSessions},
		{"DELETE " + p + "/sessions/{id}", m.deleteSession},
		{"GET " + p + "/mfa", m.mfaState},
		{"DELETE " + p + "/mfa", m.mfaRemove},
		{"POST " + p + "/mfa/totp", m.mfaEnroll},
		{"POST " + p + "/mfa/totp/confirm", m.mfaConfirm},
		{"POST " + p + "/mfa/recovery", m.mfaRegenerate},
	} {
		mux.HandleFunc(rt.pattern, rt.h)
		method, path, _ := strings.Cut(rt.pattern, " ")
		taken[path] = append(taken[path], method)
	}
	for path, methods := range taken { // any other method of a path: 405 with the methods it takes, in the order declared
		allow := strings.Join(methods, ", ")
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Allow", allow)
			problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes "+strings.Join(methods, " or "), 0)
		})
	}
	// the method pattern only: any other method of an activate path is core's
	mux.HandleFunc("POST /api_keys/{id}/"+moveActivate, func(w http.ResponseWriter, r *http.Request) { m.activate(w, r, next) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.provider() && r.URL.Path == userinfoPath { // GET and POST, behind WithAuth: z0 reads the Authorization header on this route only
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				preflight("GET, POST", "Authorization, *")(w, r)
				return
			}
			m.userinfo(w, r)
			return
		}
		if _, pat := mux.Handler(r); pat != "" { // Handler sets no path values: ServeHTTP matches again
			mux.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type mintBody struct {
	Name      string     `json:"name"`
	Scopes    []string   `json:"scopes"`
	Audience  []string   `json:"audience"`
	ExpiresAt *time.Time `json:"expires_at"`
	Kind      string     `json:"kind"` // "agent" or "service", required: the person who mints says what holds the key
}

// mint makes a key for the caller: an ACCESS token with the scope identity:keys, and the api_key table in force says who may, in the
// transaction of the create (a key never mints a key until the chain of a key's minter is recorded, whatever the rows). The key has the kind
// the body says, agent or service. The actor
// is the caller's: the body has no owner, and a member the route does not know is refused. The key's scopes and audiences are
// within the caller's (403 for more, 400 `invalid_record` for a scope the module does not have). The key is in the answer once.
func (m *Module) mint(w http.ResponseWriter, r *http.Request, next http.Handler) {
	// bearer refuses a key (a key never makes a key, whoever the policy would let: its minter's chain is not recorded yet) and a client
	// grant's token (a key made by it would outlive the consent: the keys scope is never given to a client, and its token makes none)
	p, tokenID, ok := bearer(w, r)
	if !ok {
		return
	}
	var b mintBody
	if !decode(w, r, &b, "name, kind, scopes, audience and expires_at") {
		return
	}
	if msg := m.checkMint(r.Context(), b); msg != "" {
		problem(w, http.StatusBadRequest, "invalid_record", msg, 0)
		return
	}
	if longest := m.acct.maxKeyTTL.Get(r.Context()); longest > 0 && b.ExpiresAt == nil { // identity.api_key.max_ttl: a key with no end gets the longest one, before the rows judge it
		end := z0.At(r.Context()).Add(longest)
		b.ExpiresAt = &end
	}
	if p.Via != "" || p.Kind != z0.KindPerson && b.Kind != string(p.Kind) {
		// the attenuation is code, whoever the rows allow: no minter reached through an agent (the chain is not recorded on the key) and no
		// minter that is not a person makes a key of another kind than its own
		problem(w, http.StatusForbidden, "forbidden", "only a person's access token makes a key", 0)
		return
	}
	tok, ref, err := m.minter(r.Context(), tokenID, p.Actor, b.Audience)
	if answered(w, r, ref, err, "a key could not be made") {
		return
	}
	rec := map[string]any{"name": b.Name, "actor": p.Actor, "scopes": strings.Join(b.Scopes, " "),
		"audience": strings.Join(b.Audience, " "), "kind": b.Kind, "minted_by_family": tok.family}
	if b.ExpiresAt != nil {
		rec["expires_at"] = b.ExpiresAt
	}
	if f := m.spy.Load(); f != nil {
		(*f)(z0.Request{Resource: "api_key", Op: z0.OpCreate, New: rec, Actor: p.Actor, Kind: p.Kind, Via: p.Via}, p)
	}
	rr := create(r, next, rec, minting{token: tokenID, held: tok.scopes, audience: tok.audience})
	var refused struct{ Detail string }
	if rr.Code == http.StatusUnprocessableEntity && json.Unmarshal(rr.Body.Bytes(), &refused) == nil && refused.Detail == minterGone {
		tokenGone(w) // the trigger found the minter's token changed since minter read it: as minter answers a token that is not there
		return
	}
	if rr.Code != http.StatusCreated { // the engine's answer: the row that refused, the scope challenge, the 401
		maps.Copy(w.Header(), rr.Header())
		w.Header().Del("Location")
		w.WriteHeader(rr.Code)
		_, _ = w.Write(rr.Body.Bytes())
		return
	}
	var res struct {
		ID        string `json:"id"`
		CreatedAt string `json:"created_at"`
		Status    string `json:"status"`
		Digest    string `json:"digest"` // the key, shown once by core's answer to the person's create
		Prefix    string `json:"prefix"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil || res.ID == "" {
		busy(w, "a key could not be made", errors.Join(errors.New("identity: the answer of the create"), err))
		return
	}
	// A reference relative to the request URL, with as many "../" as the Prefix has segments: right behind a proxy that removes a
	// base path (WithBasePath) or under http.StripPrefix, which the module cannot see.
	w.Header().Set("Location", strings.Repeat("../", strings.Count(m.cfg.Prefix, "/"))+"api_keys/"+res.ID)
	out := map[string]any{"id": res.ID, "status": res.Status, "name": b.Name, "kind": b.Kind, "scopes": b.Scopes, "audience": b.Audience,
		"expires_at": b.ExpiresAt, "created_at": res.CreatedAt}
	if res.Digest != "" { // a table that does not let the person activate leaves the key pending: no key, the person activates it later
		out["key"], out["prefix"] = res.Digest, res.Prefix
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache") // RFC 6749 5.1, as the token answers
	writeJSON(w, http.StatusCreated, out)
}

// create sends rec as a create of api_keys through the API with the caller's own credentials, so the table sees the caller's kind, token
// and agent chain as for any request and judges it in the transaction of the write; mk lets the Hook through.
// ponytail: the mint stays an in-process API create while a Do's authority drops the verifier's login ($request.auth_age is NULL, so the
// login-required row would refuse every mint) and z0 has no public writer of a *Refusal (row, step-up, scopes); a Do mint needs both (RT90, deferred).
func create(r *http.Request, next http.Handler, rec map[string]any, mk minting) *httptest.ResponseRecorder {
	body, _ := json.Marshal(rec)
	q := r.Clone(context.WithValue(r.Context(), mintingKey{}, mk))
	q.Method, q.URL.Path, q.URL.RawPath, q.URL.RawQuery, q.RequestURI = http.MethodPost, "/api_keys", "", "", ""
	q.Body, q.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	q.Header.Set("Content-Type", "application/json")
	for _, h := range []string{"Idempotency-Key", "If-Match", "Content-Encoding"} {
		q.Header.Del(h)
	}
	rr := httptest.NewRecorder()
	next.ServeHTTP(rr, q)
	return rr
}

// minterGone is the refusal of the trigger api_keys_minter_check (migration 20261220000000) when the minter's token is no longer live.
const minterGone = "identity: the minter's token is no longer valid"

// staleLoginMark marks the refusal of a login older than reauthWindow, which the mint answers with the 401 step-up.
const staleLoginMark = "login_required"

// refusal is an answer that is not an error of the server.
type refusal struct {
	status       int
	code, detail string
}

// minter reads, in one transaction, the minter (the access token with id tokenID, which must be the caller's own: a claim of a Principal
// another verifier made is trusted only when the row it names has the same actor). The create that follows is another transaction: the
// table's rows judge it there (the key limit is a row of api_key; the fresh login is checked here, a row may only tighten it).
func (m *Module) minter(ctx context.Context, tokenID, caller string, audience []string) (tok tokenRow, ref *refusal, err error) {
	err = m.serializable(ctx, true, func(tx pgx.Tx) error {
		ref = nil
		var found bool
		var e error
		tok, found, e = tokenOf(ctx, tx, tokenID, caller)
		if e != nil {
			return e
		}
		if !found {
			ref = &refusal{status: http.StatusUnauthorized, code: "invalid_token", detail: "the token is no longer valid"}
			return nil
		}
		if !tok.fresh { // a refresh copies auth_time and never makes it fresh: a stolen session cannot mint a key that outlives it; a row may be stricter, none looser
			ref = &refusal{code: staleLoginMark}
			return nil
		}
		if !within(tok.audience, audience) {
			ref = &refusal{status: http.StatusForbidden, code: "forbidden", detail: "the key would be for an audience the token is not for"}
		}
		return nil
	})
	return tok, ref, err
}

// answered writes what minter found (its error, or its refusal: the 401 step-up for a stale login) and says it did.
func answered(w http.ResponseWriter, r *http.Request, ref *refusal, err error, what string) bool {
	switch {
	case err != nil:
		busy(w, what, err)
	case ref != nil && ref.code == staleLoginMark:
		staleLogin(w, r)
	case ref != nil:
		problem(w, ref.status, ref.code, ref.detail, 0)
	default:
		return false
	}
	return true
}

// activate is the gate of the mint for the route of the activate, read before the engine sees the request and kept in code whatever the
// rows say: only an access token of a login (a key and a client's token are refused by bearer; core activates for a direct person alone, so an
// agent and a delegated token are 403), still live and fresh (the 401 step-up past reauthWindow), judged by minter as for a mint. The rest of
// the gate needs the key (its actor, scopes and audiences) and is activateGate's, inside the write: this route reads no key, so a caller who
// may not get one learns nothing of it.
func (m *Module) activate(w http.ResponseWriter, r *http.Request, next http.Handler) {
	p, tokenID, ok := bearer(w, r)
	if !ok {
		return
	}
	tok, ref, err := m.minter(r.Context(), tokenID, p.Actor, nil)
	if answered(w, r, ref, err, "a key could not be activated") {
		return
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mintingKey{}, minting{token: tokenID, held: tok.scopes, audience: tok.audience})))
}

// checkMint returns what is wrong with the body, "" when nothing.
func (m *Module) checkMint(ctx context.Context, b mintBody) string {
	longest, now := m.acct.maxKeyTTL.Get(ctx), z0.At(ctx)
	switch {
	case b.Kind != kindAgent && b.Kind != kindService:
		return "kind (at /kind) is required: agent or service, never person"
	case b.Name == "" || utf8.RuneCountInString(b.Name) > 100 || strings.IndexFunc(b.Name, unicode.IsControl) >= 0:
		return "name must be 1 to 100 characters, with no control character"
	case len(b.Scopes) == 0 || len(b.Scopes) > 32 || len(b.Audience) == 0 || len(b.Audience) > 8:
		return "scopes (1 to 32) and audience (1 to 8) are required"
	case b.ExpiresAt != nil && !b.ExpiresAt.After(now):
		return "expires_at must be in the future"
	case b.ExpiresAt != nil && longest > 0 && b.ExpiresAt.After(now.Add(longest)):
		return "expires_at is later than the longest life of a key (" + longest.String() + ")"
	}
	for _, s := range b.Scopes {
		if !validScope(s) || !slices.Contains(m.opt.scopes, s) {
			return "unknown scope"
		}
	}
	for _, a := range b.Audience {
		if !validScope(a) { // an address: the same characters as a scope, no space
			return "audience holds an address that is not valid"
		}
	}
	return ""
}
