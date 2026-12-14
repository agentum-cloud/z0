// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"
	"unsafe"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// LoginIdentity is the resource of one link: the pair (issuer, subject) of a sign-in at another provider, bound to one account. One account is one
// ID: an identity provider's sign-in acts as the account its link names, never as a string of its own ([Module.Linked]). The link is made by the
// person's own action link (POST /users/{id}/link, after start_link), with an account proof (a fresh login of the account, and the nonce start_link drew)
// and an identity proof (the provider's token holding that nonce and this API's audience); no path makes one from an address. It is Immutable and
// no create is public: the module's own create is the only one (z0.Handler.Only). A link is judged as a grant of its user: it ends at a password
// change or reset, a factor reset and the proof of an unverified address (the later of credentials_changed_at and factors_reset_at, [cutK]), is
// refused while its user is disabled and is deleted with the user (the edge is a cascade). An unlink is the engine's delete, judged by the rows.
//
// Law: Accounts.link_functional, Accounts.link_is_grant_aux
type LoginIdentity struct{ z0.Schema }

// Immutable: a link is made and deleted, never written.
func (LoginIdentity) Immutable() bool { return true }

// Fields of a link.
func (LoginIdentity) Fields() []z0.Field {
	return []z0.Field{
		z0.String("issuer").MaxLen(255).Comment("The issuer of the other provider, exactly as its tokens hold it in iss."),
		z0.String("subject").MaxLen(255).Comment("The sub the provider gives the person: exactly as its tokens hold it."),
	}
}

// Edges: user is the account the pair signs in as. A delete of the user deletes its links.
func (LoginIdentity) Edges() []z0.Edge {
	return []z0.Edge{z0.To("user", User{}).Immutable().Cascade()}
}

// Indexes: one live link for a pair, so a pair names one account in every store, a race included (a second link of the pair is a 409).
func (LoginIdentity) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("issuer", "subject")}
}

// linkOnly is the one write of a link the module alone makes: the create, inside the person's action link.
var linkOnly = []z0.Need{{Resource: "login_identity", Op: z0.OpCreate}}

// linkSeed is the table of login_identity the module seeds: its own create and its own delete (the cleanup after a credential change), and a
// person's read and unlink of their own links.
const linkSeed = `{"name":"login_identity","resource":"login_identity","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
	`{"key":"identity-writes-link","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},` +
	`{"key":"module-ends-links","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}},` +
	`{"key":"own-links","when":{"all":[{"field":"$request.action","in":["get","list","delete"]},{"field":"user_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}]}}`

// selLinked is the ONE statement of [Module.Linked] ($1 issuer, $2 subject, $3 the iat): the live link of exactly the pair, whose user is neither
// disabled nor gone, made after the user's last credential change or factor reset (the link is a grant of its user), for a token issued after the
// user's last mark (the token is a login). One autocommit read, no transaction, as the verifier of a token (selAccess).
const selLinked = `SELECT u.id::text FROM login_identities l JOIN users u ON u.id = l.user_id
	WHERE l.issuer = $1 AND l.subject = $2 AND l.deleted_at IS NULL AND u.disabled_at IS NULL AND u.deleted_at IS NULL
	  AND l.created_at > ` + cutKHead + "u.id" + cutTail + ` AND $3::timestamptz > ` + cutSHead + "u.id" + cutTail

// Linked wraps v, the [z0.Verifier] of another provider (oidc.New), so that its sign-in acts as the account a link names: the token is verified by v
// first, then the exact pair (iss, sub) of its claims is read in the links, in one statement that refuses a link that ended (selLinked) and a token
// issued at or before the last mark of the account. The Principal keeps Kind, Via, Scopes, Audience, CheckScopes and Claims of v and has Actor =
// the account's id; a pair with no live link is [z0.ErrInvalidToken], so no sign-in names or makes an account by itself. A token with no iss, sub
// or iat is refused. The Principal has no token_kind (oidc.OwnClaims are dropped from a copy of its Claims, whatever verifier v is): the module's
// own routes of an account (bearer) refuse it, since an account's own login is the module's. Linked also keeps v, which the action link asks to
// verify the identity proof; call it once for each provider, before the app runs (Google and Microsoft: both can be linked, a proof is taken when
// one of them verifies it). The same verifier given twice is kept once; the action answers 404 until the first call.
//
// Law: Accounts.actor_of_account, Accounts.unlinked_never_acts
func (m *Module) Linked(v z0.Verifier) z0.Verifier {
	m.proofMu.Lock()
	if !slices.ContainsFunc(m.proofVs, func(o z0.Verifier) bool { return sameFunc(o, v) }) {
		m.proofVs = append(m.proofVs, v)
	}
	m.proofMu.Unlock()
	return func(ctx context.Context, token string) (z0.Principal, error) {
		p, err := v(ctx, token)
		if err != nil {
			return p, err
		}
		// z0's own facts about a token (its kind and id, a flow run's names) are never an outside verifier's to set: the claims are copied and
		// those names dropped, so that a verifier that is not oidc's cannot pass a sign-in off as the module's own login or a run's token.
		p.Claims = maps.Clone(p.Claims)
		for _, k := range oidc.OwnClaims {
			delete(p.Claims, k)
		}
		iss, _ := p.Claims["iss"].(string) // read from Claims, not Actor: a claim mapper may rewrite Actor
		sub, _ := p.Claims["sub"].(string)
		iat, ok := numericDate(p.Claims["iat"])
		if iss == "" || sub == "" || !ok {
			return z0.Principal{}, invalidToken()
		}
		var id string
		switch err = m.pool.QueryRow(ctx, selLinked, iss, sub, iat).Scan(&id); {
		case errors.Is(err, pgx.ErrNoRows):
			return z0.Principal{}, invalidToken()
		case err != nil:
			return z0.Principal{}, err // an outage: 503, never anonymous
		}
		p.Actor = id
		return p, nil
	}
}

// sameFunc says whether a and b are one func value (the same closure). reflect's Pointer is the code, which every verifier one constructor makes
// shares (two oidc.New are two providers), so the closure itself is compared.
func sameFunc(a, b z0.Verifier) bool {
	return *(*unsafe.Pointer)(unsafe.Pointer(&a)) == *(*unsafe.Pointer)(unsafe.Pointer(&b)) // #nosec G103 -- a func value is one pointer to its closure
}

// numericDate is a NumericDate claim (seconds since 1970) as a time: the JSON number of a decoded claim set, or the integer a claim mapper set.
func numericDate(v any) (time.Time, bool) {
	switch n := v.(type) {
	case float64:
		return time.Unix(int64(n), 0), n >= 0 && n < 1<<42
	case int64:
		return time.Unix(n, 0), n >= 0
	}
	return time.Time{}, false
}
