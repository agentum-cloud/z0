// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"errors"
	"slices"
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
// hours; which person may is the rows' on api_keys:activate (an administrator, for a key an agent or a service minted), but never another
// person for a key a person made: that key acts as its minter, who alone is shown it (the Hook). scopes and audience are lists separated by spaces, as OAuth writes scope; the scopes are within the minter's login (the trigger
// api_keys_minter_check holds them to the list stored with its token, of the release that issued it).
type APIKey struct {
	z0.Schema
	issuer *Identity
	ttl    *z0.Setting[time.Duration] // identity.api_key.max_ttl (Identity.Resources gives it the module's setting; a hand-listed APIKey has the default)
}

// Actor: the id of a key is the Via of an agent's token, so a create names none.
func (APIKey) Actor() bool { return true }

// Edges: actor is the user the key acts as (the column actor_id): the minter, set by the Hook (whatever the body names). A delete of the user
// deletes its keys, each judged by the rows of api_key. The edge is Optional only because a body is checked for required fields before the
// Hook fills it: every key the API makes has one, and the trigger api_keys_minter_check refuses a key whose actor is not its minter's.
func (APIKey) Edges() []z0.Edge {
	return []z0.Edge{z0.To("actor", User{}).Optional().Immutable().Cascade()}
}

// Fields: the members minted_by_session and minted_by_token are the Hook's, as the edge actor is.
func (APIKey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MinLen(1).MaxLen(100).Comment("What the key is for."),
		z0.String("prefix").HintOf("digest", 10).Comment("The first characters of the key, to tell keys apart; none while the key is pending."),
		z0.String("scopes").MinLen(1).MaxLen(2000).Pattern(z0.ScopeListPattern).Immutable().Comment("The scopes of the key, separated by spaces: within the minter's."),
		z0.String("audience").MinLen(1).MaxLen(2000).Pattern(z0.ScopeListPattern).Immutable().Comment("The addresses the key is for, separated by spaces: within the minter's."),
		z0.Time("expires_at").Optional().Immutable().Comment("When the key stops working; none: the longest life the setting identity.api_key.max_ttl gives, or no end when that is 0."),
		z0.Time("last_used_at").Generated().Comment("The last use, to the minute: usage tracking written by the verifier, so a use changes no version and no ETag."),
		z0.String("minted_by_session").MaxLen(36).Optional().Immutable().HookSet().Comment("The id of the session (the family of tokens) the key was made from; informational, revoking the session does not revoke the key."), //mutant:equivalent const-swap a UUID the Hook sets is 36 characters: no longer value reaches the bound
		z0.Enum("kind").Values(string(z0.KindAgent), string(z0.KindService)).Optional().Immutable().Comment("What holds the key, declared at its mint: agent or service; none for a key made before the kind existed."),
		z0.Enum("status").Values(apiKeyStatusPending, apiKeyStatusActive).Default(apiKeyStatusPending).Strict().Comment("pending: made, not yet activated by a person, no key exists; active: the key works. Moves by activate alone."),
		z0.String("digest").Digest(prefixKey).Comment("The SHA-256 of the key, in hex: the key itself is shown once and kept nowhere."),
		z0.String("minted_by_token").HookSet().Comment("The id of the minter's access token row at the mint, which a trigger finds live or refuses the key, then empties: always empty here. An id is no credential (a token is found by the digest of its value), so the field is no Secret."),
	}
}

// The status of a key.
const (
	apiKeyStatusPending = "pending"
	apiKeyStatusActive  = "active"
)

// apiKeyActionActivate is the one action of a key.
const apiKeyActionActivate = "activate"

// Actions: the one step of a key's life, the person's activate of a pending key. A person's own create does it in the same write.
func (APIKey) Actions() []z0.Action {
	return []z0.Action{z0.Act(apiKeyActionActivate).Sets("status", apiKeyStatusActive).From(apiKeyStatusPending)}
}

// Most a key lists: the scopes and the addresses (the verifier reads them for each request).
const (
	maxKeyScopes   = 32
	maxKeyAudience = 8
)

// NoRestore: a deleted key stays revoked, whoever rules the keys.
func (APIKey) NoRestore() bool { return true }

// Hook is the gate of the mint, for a create and for the activate of a key (the route's, or the person's create that ends active), kept in code
// whatever the rows say. The caller is an access token: no module Do (req.Handler), no key, no client's token, no agent behind it and no browser
// session of a page, whose row keeps no scope and no audience to bound a key by (ErrAsRule: 403, after the rows). A create is a person's, or a minter's own kind (an agent's key for an agent, a service's for a service): a person's
// login older than reauthWindow is the 401 step-up (z0.StepUp, held until the rows allow); a non-person has no login to be fresh and is asked
// for none, and its key ends pending, with no key shown. An activate is a person's alone (core refuses any other kind) and is asked for the same
// fresh login; which person may activate the key of an agent or a service, its actor or an administrator, is the rows' on api_keys:activate,
// closed by default. The one rule the Hook holds on whose key it is: a key a person made (created_kind person) acts as that person, so only its
// actor activates it (ErrAsRule), whatever the rows say: its secret is shown to that person only, and a four-eyes approval of it is core's
// approval, after which the person activates. A create gets the actor, the minter's token and family from the caller, and the end of its life from
// the setting; the trigger api_keys_minter_check keeps the scopes and the audience within the token's, in the write's transaction. Hook
// never sees the key: core makes it after.
func (k APIKey) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch {
		case req.Op != z0.OpCreate && req.Action != apiKeyActionActivate:
			return nil
		}
		p, ok := z0.PrincipalFrom(ctx)
		tokenID, _ := p.Claims["token_id"].(string)
		if req.Handler != "" || !ok || p.Claims["token_kind"] != tokenKindAccess || tokenID == "" || fromClient(p) || p.Via != "" {
			return z0.ErrAsRule
		}
		person := p.Kind == z0.KindPerson // an activate is a person's alone: core refuses any other before the Hook (OpActivate)
		if req.Op != z0.OpCreate && req.Old["created_kind"] == string(z0.KindPerson) && req.Old["actor_id"] != p.Actor {
			return z0.ErrAsRule // the key acts as a person and its secret is shown to that person only; an approver approves, the person activates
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

// beyondLogin says which scopes and addresses the key rec asks for that the login which makes it has not, and what that has: whoever asks is told of their own
// login which to leave out. It decides nothing: the trigger api_keys_minter_check holds the bound in the write, on the row of the token, and refuses what is
// left, a token that has ended among it.
func beyondLogin(p z0.Principal, rec map[string]any) (errs []error) {
	scopes := p.Scopes
	if !p.CheckScopes {
		kept, mine := p.Claims[claimKeyScopes].(string)
		if !mine { // a Principal that another verifier made
			return nil
		}
		scopes = strings.Fields(kept)
	} else if !slices.Contains(scopes, "api_keys:create") { // it makes no key at all: core's 403 says so
		return nil
	}
	for _, of := range []struct {
		field, what string
		has         []string
	}{{"scopes", "scope", scopes}, {"audience", "address", p.Audience}} {
		has := slices.Clone(of.has)
		lacks := slices.DeleteFunc(strings.Fields(asString(rec[of.field])), func(one string) bool { return slices.Contains(has, one) })
		if len(lacks) == 0 {
			continue
		}
		far := func(one string) int { // 0 of a resource that is asked for: those come first, for a long list is cut
			of, _, _ := strings.Cut(one, ":")
			if slices.ContainsFunc(lacks, func(l string) bool { return strings.HasPrefix(l, of+":") }) {
				return 0
			}
			return 1
		}
		slices.SortStableFunc(has, func(a, b string) int { return cmp.Compare(far(a), far(b)) })
		detail := "a key has no " + of.what + " that the login which makes it has not. Not of this login: " + strings.Join(lacks, ", ") + ". "
		if of.field == "scopes" { // (before what may be cut)
			detail += "Each operation of /catalogue.json?resource=<name> says its scope. "
		}
		errs = append(errs, z0.FieldError{Field: "/" + of.field, Code: "invalid", Detail: detail + "It has: " + cmp.Or(strings.Join(has, ", "), "none")})
	}
	return errs
}

// mint fills a create (the caller passed Hook's gate) and refuses what the columns do not: a key with no kind, too long a list, an end not in
// the future or later than the longest life.
func (k APIKey) mint(ctx context.Context, p z0.Principal, rec map[string]any, kind string) error {
	if kind == "" {
		return z0.FieldError{Field: "/kind", Code: "required", Detail: "kind is required: agent or service, never person"}
	}
	if rec["actor_id"] != nil { // the edge is no HookSet field (an edge has none): the Hook closes it to the client itself
		return z0.FieldError{Field: "/actor_id", Code: "generated", Detail: "the actor of a key is its minter: set by the module, never by a client"}
	}
	var errs []error
	if s, _ := rec["scopes"].(string); len(strings.Fields(s)) > maxKeyScopes {
		errs = append(errs, z0.FieldError{Field: "/scopes", Code: "too_many", Detail: "a key has at most 32 scopes"})
	}
	if a, _ := rec["audience"].(string); len(strings.Fields(a)) > maxKeyAudience {
		errs = append(errs, z0.FieldError{Field: "/audience", Code: "too_many", Detail: "a key has at most 8 addresses"})
	}
	errs = append(errs, beyondLogin(p, rec)...)
	ttl := k.ttl
	if ttl == nil {
		ttl = newMaxKeyTTL(90 * day)
	}
	// the verifier compares expires_at with now(): the end and the judging of a body's end are on that clock
	now, err := z0.NowFrom(ctx) // outside a Hook an error: a mint never stamps from another clock
	if err != nil {
		return err
	}
	longest := ttl.Get(ctx)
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
	rec["actor_id"] = p.Actor
	if sid, _ := p.Claims["sid"].(string); sid != "" {
		rec["minted_by_session"] = sid
	}
	return nil
}
