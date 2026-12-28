// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The kind of a token is in its prefix; the rest is 32 random bytes in base64url.
const (
	prefixAccess  = "z0at_"
	prefixRefresh = "z0rt_"
	prefixKey     = "z0k_"
	bodyLen       = 43 // 32 bytes, base64url, no padding
)

// Owns says token has the prefix of a token of this module (access, refresh or key), so an application that also accepts the tokens
// of an identity provider can send each to its own verifier: if identity.Owns(t) { return m.Verify(ctx, t) }; return idp(ctx, t).
// It looks at the prefix only: a refresh token is owned and [Identity.Verify] refuses it.
func Owns(token string) bool {
	return strings.HasPrefix(token, prefixAccess) || strings.HasPrefix(token, prefixRefresh) || strings.HasPrefix(token, prefixKey)
}

// newToken makes a token of a prefix and its stored digest: of the whole token, its prefix included, so a body under another prefix is another token.
func newToken(prefix string) (token, digest string) {
	token = prefix + randomID(32)
	return token, z0.DigestOf(token)
}

// claimKeyScopes is the claim of a person's own login with the scopes that its row keeps, separated by spaces: those a key which it makes may have.
const claimKeyScopes = "key_scopes"

// list is a list of names as a column holds it: separated by single spaces, never NULL (an empty list is "").
func list(names []string) string { return strings.Join(names, " ") }

// shaped says token is prefix + 43 base64url characters.
func shaped(token, prefix string) bool {
	body, ok := strings.CutPrefix(token, prefix)
	if !ok || len(body) != bodyLen {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(body)
	return err == nil
}

func invalidToken() error { return fmt.Errorf("identity: %w", z0.ErrInvalidToken) }

// The statements of the Verifier: one SELECT each, by the digest, in the autocommit of the pool (no transaction: an open write
// transaction of anyone is not waited for). An access token is valid iff its row is live (identity.session_live: not revoked, not expired, its user can
// act, made above the user's cut S); a key iff it is active and unexpired, its user can act (identity.can_act) and it was made above the user's cut K.
const (
	selAccess = `SELECT t.id, t.actor_id::text, t.scopes, t.audience, t.auth_time, t.amr, t.principal_kind, coalesce(t.via, ''), coalesce(t.client_id, ''), t.expires_at, t.family, coalesce(t.whole, false)
		FROM token t WHERE t.digest = $1 AND t.kind = 'access' AND identity.session_live(t, NULL)`
	// the digest of a key is the lowercase hex of the SHA-256 of the whole key, as core's Digest field stores it; a pending key has none. A key is
	// refused while its user is disabled (identity.can_act, beside the cut: a disable is not in cut K, and ends no key) and when made at or below the
	// last credential change or factor reset (cut K)
	// Law: IdentityPredicates.key_needs_canAct
	selKey = `SELECT k.id, k.actor_id::text, k.scopes, k.audience, coalesce(k.kind, ''), k.last_used_at IS NULL OR k.last_used_at < now() - interval '1 minute', k.expires_at
		FROM api_keys k
		WHERE k.digest = $1 AND k.status = 'active' AND k.deleted_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now())
		  AND identity.can_act(k.actor_id) AND k.created_at > identity.cut('K', k.actor_id)`
)

// SKIP LOCKED: a transaction that holds the row (a rename, a revoke) is not waited for: the next use writes. It leaves the version
// alone on purpose: last_used_at is usage tracking (a Generated field), and a use must not break the If-Match of a client.
const touchKey = `UPDATE api_keys SET last_used_at = now() WHERE id = (SELECT id FROM api_keys
		WHERE id = $1 AND deleted_at IS NULL AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute') FOR UPDATE SKIP LOCKED)`

// Verify is a z0.Verifier for the tokens of the module: an access token or a key. A refresh token, a token of another prefix, one
// that is not shaped as the module makes them, and a token with no live row are refused (an error that wraps z0.ErrInvalidToken)
// before or by ONE indexed SELECT; there is no cache, so a revoked token stops at once. A pool or context error is returned as it is
// (z0 answers 503): never anonymous. A token issued to an OAuth client and a key have CheckScopes set: z0 holds them to the scopes the user consented to or the minter chose. A person's own login carries no scope names (the row keeps the list for the trigger that bounds a key) and is not checked: the table alone judges it, by every release from its sign-in on. The one exception is a login that a release up to v0.8.0
// issued: it is held to its list until its next refresh. The Principal of a client's token has the scopes and audiences of the row as they are, and Claims "token_kind"
// ("access" or "key"), "token_id", "exp" (Unix seconds; absent for a key that does not expire) and, for an access token, "auth_time" (Unix seconds) and "amr", and, for a person's own login, "key_scopes", those a key of it may have. Its Kind: an access token has the kind
// and the Via its row stores (a login's is a person's, with no Via; a row that stores any other word is refused and logged); a key has the kind its minter gave it, agent or service (an agent key has Via, its id); a key minted before the kind existed is
// [z0.KindUnknown] until it is minted again. A client's token that holds the scope openid also holds the scopes of the two routes of /userinfo
// (OpenID Connect Core 5.3: the rule is OpenID's, so it is derived here, in one place, and stored nowhere: the token response, the
// introspection and the consent page list the consented scopes only).
func (m *Identity) Verify(ctx context.Context, token string) (z0.Principal, error) {
	p, err := m.principal(ctx, token)
	if err == nil && fromClient(p) && slices.Contains(p.Scopes, "openid") {
		p.Scopes = slices.Concat(p.Scopes, userinfoScopes)
	}
	return p, err
}

// principal is the Principal of the live row of a token, with the scopes of the row.
func (m *Identity) principal(ctx context.Context, token string) (z0.Principal, error) {
	if m.pool == nil {
		return z0.Principal{}, errNotOpen
	}
	switch {
	case shaped(token, prefixAccess):
		var id, actor, stored, via, clientID, family, scopeList, audList, amrList string
		var authTime, expires time.Time
		var whole bool
		err := m.pool.QueryRow(ctx, selAccess, z0.DigestOf(token)).Scan(&id, &actor, &scopeList, &audList, &authTime, &amrList, &stored, &via, &clientID, &expires, &family, &whole)
		scopes, aud, amr := strings.Fields(scopeList), strings.Fields(audList), strings.Fields(amrList)
		if errors.Is(err, pgx.ErrNoRows) {
			return z0.Principal{}, invalidToken()
		}
		if err != nil {
			return z0.Principal{}, err
		}
		kind := z0.ParseKind(stored)
		if kind == z0.KindUnknown { // fails closed: a kind this release does not know is nobody's
			slog.Error("identity: an access token row stores a kind that is not one", "token_id", id, "principal_kind", stored)
			return z0.Principal{}, invalidToken()
		}
		// A person's own login carries no scope names and is not checked: the table alone judges it, and a release that adds an action shuts out nobody who
		// is signed in. The row says that it is one (whole, written by insAccess); its list is what the trigger api_keys_minter_check bounds a key by. It is
		// never compared with the list of today: a login that was narrowed would be whole again under a release whose list happened to be as short. A row
		// with no mark is of a release before the column, which narrowed a login at a refresh that asked for it: it is held to its list, until its next
		// refresh (rotate). An empty list is no narrowed one (such a refresh named one scope at least): the login was made when the module had no scope to
		// give (ReleaseScopes.empty_was_never_narrowed). Whose row it is comes first: a client whose consent has nothing left has an empty list too, and passes nothing.
		// Law: ReleaseScopes.bounded_never_gains
		unchecked := clientID == "" && (whole || len(scopes) == 0)
		// Law: ReleaseScopes.unmarked_is_held
		if unchecked { // every other token keeps its names and is checked
			scopes = nil
		}
		// Law: ScopeCheck.issued_token_always_checked
		claims := map[string]any{"token_kind": tokenKindAccess, "token_id": id, "auth_time": authTime.Unix(), "amr": amr, "client_id": clientID, "exp": expires.Unix()}
		if unchecked { // what a key of this login may have, which its Scopes do not say: for the words of a refusal alone (beyondLogin)
			claims[claimKeyScopes] = scopeList
		}
		if clientID == "" { // sid: the family of a login's token, the id of its session record (the Hook of Session: the caller's own session needs no step-up); a client's family has no record
			claims["sid"] = family
		}
		return z0.Principal{Actor: actor, Via: via, Scopes: scopes, Audience: aud, Kind: kind, CheckScopes: !unchecked, Claims: claims}, nil
	case shaped(token, prefixKey):
		var id, actor, scopes, aud, kind string
		var stale bool
		var expires *time.Time
		err := m.pool.QueryRow(ctx, selKey, z0.DigestOf(token)).Scan(&id, &actor, &scopes, &aud, &kind, &stale, &expires)
		if errors.Is(err, pgx.ErrNoRows) {
			return z0.Principal{}, invalidToken()
		}
		if err != nil {
			return z0.Principal{}, err
		}
		if stale { // at most one write a minute for a key: a hot row would abort every concurrent request on it
			if err := m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := tx.Exec(ctx, touchKey, id); return e }); err != nil {
				slog.Warn("identity: last_used_at of a key was not written", "error", err)
			}
		}
		// Law: ScopeCheck.issued_token_always_checked
		p := z0.Principal{Actor: actor, Scopes: strings.Fields(scopes), Audience: strings.Fields(aud), Kind: keyKind(kind), CheckScopes: true, Claims: map[string]any{ // a key has the scope list its minter chose: z0 holds it to that list
			"token_kind": "key", "token_id": id}}
		if expires != nil {
			p.Claims["exp"] = expires.Unix()
		}
		if p.Kind == z0.KindAgent { // its writes record the person as the actor and the key as the one behind
			p.Via = id
		}
		return p, nil
	}
	return z0.Principal{}, invalidToken() // a refresh token, or none of ours: before any query
}

// sameScopes says two lists hold the same names, whatever the order and repeats.
func sameScopes(a, b []string) bool {
	return !slices.ContainsFunc(a, func(s string) bool { return !slices.Contains(b, s) }) && !slices.ContainsFunc(b, func(s string) bool { return !slices.Contains(a, s) })
}

// keyKind is the kind a key row stores: an agent or a service, as the column allows. Any other word, a person included (a key is never a
// person's own), is read by z0.ParseKind's rule for the unrecognised: unknown.
func keyKind(stored string) z0.Kind {
	if k := z0.ParseKind(stored); k == z0.KindAgent || k == z0.KindService {
		return k
	}
	return z0.KindUnknown
}

// fromClient says the token was issued to an OAuth client: the routes of the account (sessions, password, email, keys) take a login's
// token only, whatever audience or scope a client's token carries.
func fromClient(p z0.Principal) bool {
	id, _ := p.Claims["client_id"].(string)
	return id != ""
}
