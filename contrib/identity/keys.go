// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// APIKey is the resource of the keys (z0k_...) a user minted: the table api_keys. Core's own create and activate make a key (POST /api_keys,
// POST /api_keys/{id}/activate), judged by the rows of the application and by the Hook below; a user lists, reads, renames and deletes their own keys
// through the same API, and nobody changes a key's scopes or audiences, or restores a deleted one: a deleted key stays revoked. The key is a
// Digest field of core: z0 draws it, answers it once and keeps only its SHA-256 in the column digest (the verifier looks a presented key up by
// it); `prefix` is its hint, the first ten characters, made by core with the key. A key a person makes is `active` at once; one made for an
// agent or a service by no person is `pending`, with no key, until a person runs the action `activate` and is shown the key then, within 24
// hours; which person may is the rows' on api_keys:activate (the key's own actor, or an administrator). scopes and audience are lists separated by spaces, as OAuth writes scope; the scopes are within the minter's login (the trigger
// api_keys_minter_check holds them to its token's list, which is the module's whole list: WithScopes).
type APIKey struct {
	z0.Schema
	ttl *z0.Setting[time.Duration] // identity.api_key.max_ttl (Module.Resources gives it the module's setting; a hand-listed APIKey has the default)
}

// Actor: the id of a key is the Via of an agent's token, so a create names none.
func (APIKey) Actor() bool { return true }

// scopeList is the pattern of a list of RFC 6749 §3.3 tokens (visible ASCII but the quote and the backslash) separated by one space; an
// audience is an address of the same characters.
const scopeList = `[\x21\x23-\x5B\x5D-\x7E]+(?: [\x21\x23-\x5B\x5D-\x7E]+)*`

// Fields: the member `actor` is the id of the user the key acts as; it, minted_by_family and minted_by_token are the Hook's.
func (APIKey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MinLen(1).MaxLen(100).Comment("What the key is for."),
		z0.String("actor").MaxLen(255).Filter().Immutable().HookSet().Comment("The id of the user the key acts as: the minter's, set by the Hook."),
		z0.String("prefix").HintOf("digest", 10).Comment("The first characters of the key, to tell keys apart; none while the key is pending."),
		z0.String("scopes").MinLen(1).MaxLen(2000).Pattern(scopeList).Immutable().Comment("The scopes of the key, separated by spaces: within the minter's."),
		z0.String("audience").MinLen(1).MaxLen(2000).Pattern(scopeList).Immutable().Comment("The addresses the key is for, separated by spaces: within the minter's."),
		z0.Time("expires_at").Optional().Immutable().Comment("When the key stops working; none: the longest life the setting identity.api_key.max_ttl gives, or no end when that is 0."),
		z0.Time("last_used_at").Generated().Comment("The last use, to the minute: usage tracking written by the verifier, so a use changes no version and no ETag."),
		z0.String("minted_by_family").MaxLen(36).Optional().Immutable().HookSet().Comment("The family of tokens the key was made from; informational, revoking the family does not revoke the key."),
		z0.Enum("kind").Values(kindAgent, kindService).Optional().Immutable().Comment("What holds the key, declared at its mint: agent or service; none for a key made before the kind existed."),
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

const (
	kindAgent   = "agent" // the kinds a key may have: a person logs in and does not hold a key
	kindService = "service"
)

// bearerRoutes serves the routes that need a token (POST {Prefix}/password and /email, the routes of /mfa) behind WithAuth: they cannot be public.
func (m *Module) bearerRoutes(next http.Handler) http.Handler {
	p := m.cfg.Prefix
	mux := http.NewServeMux() // no "/" pattern: a path it does not know is next's, never the mux's redirect or 404
	taken := map[string][]string{}
	for _, rt := range []struct {
		pattern string
		h       http.HandlerFunc
	}{
		{"POST " + p + "/password", m.changePassword},
		{"POST " + p + "/email", m.changeEmail},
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.provider() && r.URL.Path == userinfoPath { // GET and POST, behind WithAuth: z0 reads the Authorization header on this route only
			m.userinfo(w, r) // core answered the preflight (userinfoPath is in CrossOrigin)
			return
		}
		if _, pat := mux.Handler(r); pat != "" { // Handler sets no path values: ServeHTTP matches again
			mux.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Most a key lists: the scopes and the addresses (the verifier reads them for each request).
const (
	maxKeyScopes   = 32
	maxKeyAudience = 8
)

// Hook is the gate of the mint, for a create and for the activate of a key (the route's, or the person's create that ends active), kept in code
// whatever the rows say. The caller is an access token: no module Do (req.Handler), no key, no client's token and no agent behind it (ErrAsRule:
// 403, after the rows). A create is a person's, or a minter's own kind (an agent's key for an agent, a service's for a service): a person's
// login older than reauthWindow is the 401 step-up (z0.StepUp, held until the rows allow); a non-person has no login to be fresh and is asked
// for none, and its key ends pending, with no key shown. An activate is a person's alone (any other kind: ErrAsRule) and is asked for the same
// fresh login; which person may activate which key, the key's own actor or an administrator, is the rows' on api_keys:activate, closed by
// default, and the Hook holds no ownership rule. A create gets the actor, the minter's token and family from the caller, and the end of its life from
// the setting; the trigger api_keys_minter_check keeps the scopes and the audience within the token's, in the write's transaction. Hook
// never sees the key: core makes it after. A restore is refused whoever rules the keys: a deleted key stays revoked.
func (k APIKey) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch {
		case req.Op == z0.OpRestore:
			return errors.New("a key that was deleted is not restored")
		case req.Op != z0.OpCreate && req.Action != moveActivate:
			return nil
		}
		p, ok := z0.PrincipalFrom(ctx)
		tokenID, _ := p.Claims["token_id"].(string)
		if req.Handler != "" || !ok || p.Claims["token_kind"] != "access" || tokenID == "" || fromClient(p) || p.Via != "" {
			return z0.ErrAsRule
		}
		person := p.Kind == z0.KindPerson
		if req.Op != z0.OpCreate && !person { // an activate is a person's alone; which person is the rows' (api_keys:activate)
			return z0.ErrAsRule
		}
		kind, _ := rec["kind"].(string)
		if req.Op == z0.OpCreate && !person && kind != string(p.Kind) {
			return z0.ErrAsRule // a minter that is not a person makes a key of its own kind only, and it ends pending
		}
		if person && !freshLogin(p, req.At) { // a non-person has no login to be fresh: its key waits for a person's fresh activate
			return z0.StepUp(int(reauthWindow.Seconds()))
		}
		rec["minted_by_token"] = tokenID // the trigger finds the token live in this write
		if req.Op != z0.OpCreate {
			return nil
		}
		return k.mint(ctx, p, rec, kind)
	}
}

// mint fills a create (the caller passed Hook's gate) and refuses what the columns do not: a key with no kind, too long a list, an end not in
// the future or later than the longest life.
func (k APIKey) mint(ctx context.Context, p z0.Principal, rec map[string]any, kind string) error {
	if kind == "" {
		return z0.FieldError{Field: "/kind", Code: "required", Detail: "kind is required: agent or service, never person"}
	}
	var errs []error
	if s, _ := rec["scopes"].(string); len(strings.Fields(s)) > maxKeyScopes {
		errs = append(errs, z0.FieldError{Field: "/scopes", Code: "too_many", Detail: "a key has at most 32 scopes"})
	}
	if a, _ := rec["audience"].(string); len(strings.Fields(a)) > maxKeyAudience {
		errs = append(errs, z0.FieldError{Field: "/audience", Code: "too_many", Detail: "a key has at most 8 addresses"})
	}
	ttl := k.ttl
	if ttl == nil {
		ttl = newMaxKeyTTL(90 * day)
	}
	longest, now := ttl.Get(ctx), z0.At(ctx)
	end, set := instantOf(rec["expires_at"])
	switch {
	case rec["expires_at"] == nil:
		if longest > 0 {
			rec["expires_at"] = now.Add(longest).UTC().Format(time.RFC3339Nano)
		}
	case !set || !end.After(now):
		errs = append(errs, z0.FieldError{Field: "/expires_at", Code: "invalid", Detail: "expires_at must be in the future"})
	case longest > 0 && end.After(now.Add(longest)):
		errs = append(errs, z0.FieldError{Field: "/expires_at", Code: "too_late", Detail: "expires_at is later than the longest life of a key (" + longest.String() + ")"})
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	rec["actor"] = p.Actor
	if sid, _ := p.Claims["sid"].(string); sid != "" {
		rec["minted_by_family"] = sid
	}
	return nil
}
