// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
// audiences, or restores a deleted one: a deleted key stays revoked. The key itself and its digest are in no column (the digest is in
// identity.key_digest). scopes and audience are lists separated by spaces, as OAuth writes scope.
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
	}
}

// frozen are the members only the module writes.
var frozen = []string{"actor", "prefix", "scopes", "audience", "expires_at", "last_used_at", "minted_by_family"}

// Policy lets an actor get and list their own keys, and (holding the scope identity:keys) rename or delete one of them; everything
// else is refused. A key that has only notes:read cannot change its owner's other keys.
func (APIKey) Policy() z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			return z0.Deny(), nil
		}
		own := z0.Eq("actor", req.Actor)
		switch req.Op {
		case z0.OpGet, z0.OpList:
			return z0.Allow(own), nil
		case z0.OpUpdate, z0.OpPatch, z0.OpDelete:
			if p, ok := z0.PrincipalFrom(ctx); !ok || !slices.Contains(p.Scopes, keysScope) {
				return z0.Decision{}, z0.InsufficientScope(keysScope)
			}
			if req.Op == z0.OpDelete {
				return z0.Allow(own), nil
			}
			for _, f := range frozen {
				if req.Old[f] != req.New[f] {
					return z0.Deny(), nil
				}
			}
			return z0.Allow(own), nil
		}
		return z0.Deny(), nil // create, restore
	}
}

const (
	kindAgent   = "agent" // the kinds a key may have: a person logs in and does not hold a key
	kindService = "service"
	maxKeys     = 100              // live keys of one user
	keyLogin    = 10 * time.Minute // a key is minted only by a token whose login (auth_time) is this recent
)

// bearerRoutes serves the routes that need a token (POST {Prefix}/keys, /password and /email, GET /sessions, DELETE /sessions/{id}) behind
// WithAuth: they cannot be public.
func (m *Module) bearerRoutes(next http.Handler) http.Handler {
	routes := map[string]http.HandlerFunc{m.cfg.Prefix + "/keys": m.mint, m.cfg.Prefix + "/password": m.changePassword, m.cfg.Prefix + "/email": m.changeEmail}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := routes[r.URL.Path]
		switch {
		case !ok:
			if !m.sessionRoute(w, r) {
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

func insufficient(w http.ResponseWriter, scope string) {
	w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="`+scope+`"`)
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": 403, "title": "Forbidden", "code": "insufficient_scope", "scope": scope,
		"detail": "the token lacks what the key would carry"})
}

// mint makes a key for the caller. The caller is a person's ACCESS token with the scope identity:keys: a key never mints a key (an agent that
// could would raise itself). The key has the kind the body says, agent or service. The actor
// is the caller's: the body has no owner, and a member the route does not know is refused. The key's scopes and audiences are
// within the caller's (403 for more, 400 `invalid_record` for a scope the module does not have). The key is in the answer once.
func (m *Module) mint(w http.ResponseWriter, r *http.Request) {
	p, ok := z0.PrincipalFrom(r.Context())
	tokenID, _ := p.Claims["token_id"].(string)
	switch {
	case !ok:
		problem(w, http.StatusUnauthorized, "unauthorized", "a token is needed", 0)
		return
	case p.Claims["token_kind"] != "access" || tokenID == "" || p.Kind != z0.KindPerson:
		problem(w, http.StatusForbidden, "forbidden", "only a person's access token makes a key", 0)
		return
	case !slices.Contains(p.Scopes, keysScope):
		insufficient(w, keysScope)
		return
	}
	var b mintBody
	if !decode(w, r, &b, "name, kind, scopes, audience and expires_at") {
		return
	}
	if msg := m.checkMint(b); msg != "" {
		problem(w, http.StatusBadRequest, "invalid_record", msg, 0)
		return
	}
	if m.opt.maxKey > 0 && b.ExpiresAt == nil { // WithMaxKeyTTL: a key with no end gets the longest one
		end := time.Now().Add(m.opt.maxKey)
		b.ExpiresAt = &end
	}
	res, ref, err := m.mintKey(r.Context(), tokenID, p.Actor, b)
	switch {
	case err != nil:
		busy(w, "a key could not be made", err)
	case ref != nil && ref.scope != "":
		insufficient(w, ref.scope)
	case ref != nil:
		if ref.code == "login_required" {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_user_authentication", max_age="`+strconv.Itoa(int(keyLogin.Seconds()))+`"`)
		}
		problem(w, ref.status, ref.code, ref.detail, 0)
	default:
		// A reference relative to the request URL, with as many "../" as the Prefix has segments: right behind a proxy that removes a
		// base path (WithBasePath) or under http.StripPrefix, which the module cannot see.
		w.Header().Set("Location", strings.Repeat("../", strings.Count(m.cfg.Prefix, "/"))+"api_keys/"+res.id)
		writeJSON(w, http.StatusCreated, map[string]any{"id": res.id, "key": res.key, "prefix": res.key[:10], "name": b.Name,
			"kind": b.Kind, "scopes": b.Scopes, "audience": b.Audience, "expires_at": b.ExpiresAt, "created_at": res.created})
	}
}

type minted struct {
	id, key string
	created time.Time
}

// refusal is an answer that is not an error of the server; scope is set for a 403 that names a scope.
type refusal struct {
	status       int
	code, detail string
	scope        string
}

// mintKey makes the key in ONE transaction that also reads the minter (the access token with id tokenID, which must be the caller's own:
// a claim of a Principal another verifier made is trusted only when the row it names has the same actor): a revoke, a reset or a
// disabling that commits first is seen, and one that commits after it makes this transaction run again and see it.
func (m *Module) mintKey(ctx context.Context, tokenID, caller string, b mintBody) (out minted, ref *refusal, err error) {
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		out, ref = minted{}, nil
		var actor, family string
		var fresh bool
		var scopes, aud []string
		e := tx.QueryRow(ctx, `SELECT t.actor::text, t.scopes, t.audience, t.family::text, t.auth_time > now() - $2::float8 * interval '1 second'
			FROM identity.token t JOIN users u ON u.id = t.actor
			WHERE t.id = $1 AND t.kind = 'access' AND t.actor::text = $3 AND t.revoked_at IS NULL AND t.expires_at > now() AND u.disabled_at IS NULL AND u.deleted_at IS NULL`,
			tokenID, keyLogin.Seconds(), caller).Scan(&actor, &scopes, &aud, &family, &fresh)
		if errors.Is(e, pgx.ErrNoRows) {
			ref = &refusal{status: http.StatusUnauthorized, code: "invalid_token", detail: "the token is no longer valid"}
			return nil
		}
		if e != nil {
			return e
		}
		if !slices.Contains(scopes, keysScope) {
			ref = &refusal{scope: keysScope}
			return nil
		}
		if !fresh { // a refresh copies auth_time and never makes it fresh: a stolen session cannot mint a key that outlives it
			ref = &refusal{status: http.StatusForbidden, code: "login_required", detail: "a key needs a login within the last 10 minutes: log in again"}
			return nil
		}
		for _, s := range b.Scopes {
			if !slices.Contains(scopes, s) {
				ref = &refusal{scope: s}
				return nil
			}
		}
		for _, a := range b.Audience {
			if !slices.Contains(aud, a) {
				ref = &refusal{status: http.StatusForbidden, code: "forbidden", detail: "the key would be for an audience the token is not for"}
				return nil
			}
		}
		var n int
		if e = tx.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE actor = $1 AND deleted_at IS NULL`, actor).Scan(&n); e != nil {
			return e
		}
		if n >= maxKeys {
			ref = &refusal{status: http.StatusConflict, code: "key_limit", detail: "the user has too many keys: delete one"}
			return nil
		}
		key, digest, e := newToken(prefixKey)
		if e != nil {
			return e
		}
		out.key = key
		return tx.QueryRow(ctx, `WITH k AS (
			INSERT INTO api_keys (id, version, created_at, updated_at, created_by, updated_by, name, actor, prefix, scopes, audience, expires_at, minted_by_family)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $1, $2, $1, $3, $4, $5, $6, $8) RETURNING id, created_at)
			, d AS (INSERT INTO identity.key_digest (digest, key_id, kind) SELECT $7, id, $9 FROM k)
			SELECT id::text, created_at FROM k`,
			actor, b.Name, key[:10], strings.Join(b.Scopes, " "), strings.Join(b.Audience, " "), b.ExpiresAt, digest, family, b.Kind).Scan(&out.id, &out.created)
	})
	return out, ref, err
}

// checkMint returns what is wrong with the body, "" when nothing.
func (m *Module) checkMint(b mintBody) string {
	switch {
	case b.Kind != kindAgent && b.Kind != kindService:
		return "kind (at /kind) is required: agent or service, never person"
	case b.Name == "" || utf8.RuneCountInString(b.Name) > 100 || strings.IndexFunc(b.Name, unicode.IsControl) >= 0:
		return "name must be 1 to 100 characters, with no control character"
	case len(b.Scopes) == 0 || len(b.Scopes) > 32 || len(b.Audience) == 0 || len(b.Audience) > 8:
		return "scopes (1 to 32) and audience (1 to 8) are required"
	case b.ExpiresAt != nil && !b.ExpiresAt.After(time.Now()):
		return "expires_at must be in the future"
	case b.ExpiresAt != nil && m.opt.maxKey > 0 && b.ExpiresAt.After(time.Now().Add(m.opt.maxKey)):
		return "expires_at is later than the longest life of a key (" + m.opt.maxKey.String() + ")"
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
