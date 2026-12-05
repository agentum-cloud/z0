// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// APIKey is the resource of the keys (z0k_...) a user minted: the table api_keys. A user lists, reads, renames and deletes their own
// keys through the API; nobody creates one there (only POST {Prefix}/keys does, which shows the key once), changes its scopes or
// audiences, or restores a deleted one: a deleted key stays revoked. The key itself is in no column; its digest passes through the
// column digest (a Secret the Hook fills at the mint) and a trigger moves it into identity.key_digest before the row is written, so
// the column stays empty. scopes and audience are lists separated by spaces, as OAuth writes scope.
type APIKey struct{ z0.Schema }

// Fields: the member `actor` is the id of the user the key acts as.
func (APIKey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100).Comment("What the key is for."),
		z0.String("actor").MaxLen(255).Filter().Comment("The id of the user the key acts as."),
		z0.String("prefix").MaxLen(10).Comment("The first characters of the key, to tell keys apart."),
		z0.String("scopes").MaxLen(2000).Comment("The scopes of the key, separated by spaces."),
		z0.String("audience").MaxLen(2000).Comment("The addresses the key is for, separated by spaces."),
		z0.Time("expires_at").Optional().Comment("When the key stops working; none: it does not expire."),
		z0.Time("last_used_at").Optional().Comment("The last use, to the minute."),
		z0.String("minted_by_family").MaxLen(36).Optional().Comment("The family of tokens the key was made from; informational, revoking the family does not revoke the key."),
		z0.String("kind").MaxLen(10).Optional().Comment("What the key was declared at its mint: agent or service; none for a key made before the kind existed."),
		z0.String("digest").Secret().HookSet().Comment("The digest of the key at its mint, moved into identity.key_digest by a trigger: always empty here."),
		z0.String("minted_by_token").Secret().HookSet().Comment("The minter's access token at the mint, which a trigger finds live or refuses the key: always empty here."),
	}
}

// frozen are the members only the module writes.
var frozen = []string{"actor", "prefix", "scopes", "audience", "expires_at", "last_used_at", "minted_by_family", "kind"}

// minting marks the create of the mint (only this module sets it, a client cannot): the digest of the key, in hex, the id of the
// minter's access token (the trigger reads it again in the write's transaction) and its scopes as the mint read them.
type minting struct {
	digest, token string
	held          []string
}

// mintingKey is the context key of a minting.
type mintingKey struct{}

// Hook refuses every create of a key made through the API but the mint's (POST {Prefix}/keys), whose key's scopes it keeps within the
// minter's (the engine answers insufficient_scope with its challenge) and whose digest it fills. It refuses a change of a
// frozen member of an update or a patch whoever rules the keys: the verifier reads them, so no rule may widen a key or give it to another user.
// It refuses a restore whoever rules the keys: a deleted key stays revoked (a restore would skip the checks of the mint).
func (APIKey) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpRestore {
			return errors.New("a key that was deleted is not restored")
		}
		if req.Op == z0.OpUpdate || req.Op == z0.OpPatch {
			for _, f := range frozen {
				if !same(req.Old[f], rec[f]) {
					return errors.New("the member " + f + " of a key does not change")
				}
			}
			return nil
		}
		if req.Op != z0.OpCreate {
			return nil
		}
		mk, ok := ctx.Value(mintingKey{}).(minting)
		if !ok {
			return errors.New("a key is made at POST /keys, not here")
		}
		scopes, _ := rec["scopes"].(string)
		for _, s := range append([]string{keysScope}, strings.Fields(scopes)...) {
			if !slices.Contains(mk.held, s) {
				return z0.InsufficientScope(s)
			}
		}
		rec["digest"], rec["minted_by_token"] = mk.digest, mk.token
		return nil
	}
}

const (
	kindAgent   = "agent" // the kinds a key may have: a person logs in and does not hold a key
	kindService = "service"
	maxKeys     = 100              // live keys of one user
	keyLogin    = 10 * time.Minute // a key is minted only by a token whose login (auth_time) is this recent
)

// bearerRoutes serves the routes that need a token (POST {Prefix}/keys, /password and /email, GET /sessions, DELETE /sessions/{id}, and the routes of /mfa) behind
// WithAuth: they cannot be public.
func (m *Module) bearerRoutes(next http.Handler) http.Handler {
	routes := map[string]http.HandlerFunc{m.cfg.Prefix + "/keys": func(w http.ResponseWriter, r *http.Request) { m.mint(w, r, next) }, m.cfg.Prefix + "/password": m.changePassword, m.cfg.Prefix + "/email": m.changeEmail}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.provider() && r.URL.Path == userinfoPath { // GET and POST, behind WithAuth: z0 reads the Authorization header on this route only
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				preflight("GET, POST", "Authorization, *")(w, r)
				return
			}
			m.userinfo(w, r)
			return
		}
		h, ok := routes[r.URL.Path]
		switch {
		case !ok:
			if !m.sessionRoute(w, r) && !m.appRoute(w, r) && !m.mfaRoute(w, r) {
				next.ServeHTTP(w, r)
			}
		case r.Method != http.MethodPost:
			w.Header().Set("Allow", "POST")
			problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes POST", 0)
		default:
			h(w, r)
		}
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
		end := time.Now().Add(longest)
		b.ExpiresAt = &end
	}
	if p.Via != "" || p.Kind != z0.KindPerson && b.Kind != string(p.Kind) {
		// the attenuation is code, whoever the rows allow: no minter reached through an agent (the chain is not recorded on the key) and no
		// minter that is not a person makes a key of another kind than its own
		problem(w, http.StatusForbidden, "forbidden", "only a person's access token makes a key", 0)
		return
	}
	tok, ref, err := m.minter(r.Context(), tokenID, p.Actor, b)
	switch {
	case err != nil:
		busy(w, "a key could not be made", err)
		return
	case ref != nil:
		if ref.code == "login_required" {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_user_authentication", max_age="`+strconv.Itoa(int(keyLogin.Seconds()))+`"`)
		}
		problem(w, ref.status, ref.code, ref.detail, 0)
		return
	}
	key, digest := newToken(prefixKey)
	rec := map[string]any{"name": b.Name, "actor": p.Actor, "prefix": key[:10], "scopes": strings.Join(b.Scopes, " "),
		"audience": strings.Join(b.Audience, " "), "kind": b.Kind, "minted_by_family": tok.family}
	if b.ExpiresAt != nil {
		rec["expires_at"] = b.ExpiresAt
	}
	if f := m.spy.Load(); f != nil {
		(*f)(z0.Request{Resource: "api_key", Op: z0.OpCreate, New: rec, Actor: p.Actor, Kind: p.Kind, Via: p.Via}, p)
	}
	rr := create(r, next, rec, minting{digest: hex.EncodeToString(digest), token: tokenID, held: tok.scopes})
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
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil || res.ID == "" {
		busy(w, "a key could not be made", errors.Join(errors.New("identity: the answer of the create"), err))
		return
	}
	// A reference relative to the request URL, with as many "../" as the Prefix has segments: right behind a proxy that removes a
	// base path (WithBasePath) or under http.StripPrefix, which the module cannot see.
	w.Header().Set("Location", strings.Repeat("../", strings.Count(m.cfg.Prefix, "/"))+"api_keys/"+res.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"id": res.ID, "key": key, "prefix": key[:10], "name": b.Name,
		"kind": b.Kind, "scopes": b.Scopes, "audience": b.Audience, "expires_at": b.ExpiresAt, "created_at": res.CreatedAt})
}

// create sends rec as a create of api_keys through the API with the caller's own credentials, so the table sees the caller's kind, token
// and agent chain as for any request and judges it in the transaction of the write; mk lets the Hook through.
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

// minterGone is the refusal of the trigger api_keys_digest_move (migration 20261217000000) when the minter's token is no longer live.
const minterGone = "identity: the minter's token is no longer valid"

// refusal is an answer that is not an error of the server.
type refusal struct {
	status       int
	code, detail string
}

// minter reads, in one transaction, the minter (the access token with id tokenID, which must be the caller's own: a claim of a Principal
// another verifier made is trusted only when the row it names has the same actor) and the caller's live keys. The create that follows is
// another transaction: the table's rows judge it there.
func (m *Module) minter(ctx context.Context, tokenID, caller string, b mintBody) (tok tokenRow, ref *refusal, err error) {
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
		if !tok.fresh { // a refresh copies auth_time and never makes it fresh: a stolen session cannot mint a key that outlives it
			ref = &refusal{status: http.StatusForbidden, code: "login_required", detail: "a key needs a login within the last 10 minutes: log in again"}
			return nil
		}
		for _, a := range b.Audience {
			if !slices.Contains(tok.audience, a) {
				ref = &refusal{status: http.StatusForbidden, code: "forbidden", detail: "the key would be for an audience the token is not for"}
				return nil
			}
		}
		var n int
		if e = tx.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE actor = $1 AND deleted_at IS NULL`, caller).Scan(&n); e != nil {
			return e
		}
		if n >= maxKeys {
			ref = &refusal{status: http.StatusConflict, code: "key_limit", detail: "the user has too many keys: delete one"}
		}
		return nil
	})
	return tok, ref, err
}

// checkMint returns what is wrong with the body, "" when nothing.
func (m *Module) checkMint(ctx context.Context, b mintBody) string {
	longest := m.acct.maxKeyTTL.Get(ctx)
	switch {
	case b.Kind != kindAgent && b.Kind != kindService:
		return "kind (at /kind) is required: agent or service, never person"
	case b.Name == "" || utf8.RuneCountInString(b.Name) > 100 || strings.IndexFunc(b.Name, unicode.IsControl) >= 0:
		return "name must be 1 to 100 characters, with no control character"
	case len(b.Scopes) == 0 || len(b.Scopes) > 32 || len(b.Audience) == 0 || len(b.Audience) > 8:
		return "scopes (1 to 32) and audience (1 to 8) are required"
	case b.ExpiresAt != nil && !b.ExpiresAt.After(time.Now()):
		return "expires_at must be in the future"
	case b.ExpiresAt != nil && longest > 0 && b.ExpiresAt.After(time.Now().Add(longest)):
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
