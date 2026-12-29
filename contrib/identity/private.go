// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	_ "embed" // identity.sql
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/platform"

	"github.com/agentum-cloud/z0"
)

// The tables of the module are Private resources of core (docs/schema.md, "Private resources"): core owns their DDL, `migrate
// diff`, the check at start and the erase, and no route, scope, tool or condition reaches them. The module writes them with its own SQL in its
// own transactions, and the parents' cascade deletes them: the delete of a user, a session record, a grant or a client ends what names it in ONE
// statement (core's private cascade, SetWrite.const_set_once). The table of each is named as the law names it (token, mfa, ...), in the schema
// public, so a resource of the app of one of these names is refused at start. Every digest is the lowercase hex SHA-256 of what it digests
// (z0.DigestOf), held to digestPattern by the database; a list is a String of names separated by single spaces, never NULL.

// digestPattern is the form of every digest the module stores: z0.DigestOf's.
const digestPattern = "[0-9a-f]{64}"

// digestField is a digest the module stores (z0.DigestOf): a String of 64 lowercase hex characters, the database holding the pattern.
func digestField(name string) *z0.FieldBuilder {
	return z0.String(name).MaxLen(64).Pattern(digestPattern)
}

// tokenKindSession is the claim token_kind of the person of a browser session: at the pages of the application ([Identity.Session]) and in the question the
// module asks of a consent. It is the word a row's $request.token knows for the browser of a person who signed in; the row of the token is of kind browser.
const tokenKindSession = "session"

// The kinds of a token. Access is also the claim token_kind of a Principal.
const (
	tokenKindAccess     = "access"
	tokenKindRefresh    = "refresh"
	tokenKindCode       = "code"
	tokenKindBrowser    = "browser" // a browser session
	tokenKindMFALogin   = "mfa"     // the pending second step of a login
	tokenKindEnrolLogin = "enrol"   // the forced enrolment of a login
)

// purposeLink is the purpose of the nonce of a link (the table otp): no mail carries it, so it is no [Message]'s.
const purposeLink = "link"

// Token is a row of the tokens of the module (the table token): an access, a refresh or a code token of a login or a client, a browser
// session, the pending second step of a login (mfa) and the challenge of a forced enrolment (enrol). A token is found by its digest only. Its
// end is its soft delete (deleted_at: a revoke, a rotation's use, the cut, a logout, a cascade and the hourly prune of the expired ones), which
// every verifier reads (identity.session_live), and nothing restores it; core's retention erases it after erase_after@token and
// never before its expires_at (a used refresh row stays until its end, so its replay still revokes the family).
// Law: IdentityPredicates.cascade_is_revoke
type Token struct {
	z0.Schema
	provider bool // the edges of a client's token: grant and oauth_client, resources of the provider alone
	scopeLen int  // the length of the declared scopes joined by spaces: a login stores all of them, so the bound of `scopes` is never below it
}

// maxScopes is the length a list is declared for when the module takes every scope of the application, whose names are not known yet when the columns are
// declared: a megabyte, some 40,000 names. No CHECK of the database holds the bound, so it costs nothing and no new resource ever moves it.
const maxScopes = 1 << 20

// listMax is the stated bound of a stored list of scopes: 4000, or the length of the whole declared list when that is more (a login stores it all).
func listMax(scopeLen int) int { return max(4000, scopeLen) }

func (Token) Private() platform.Private { return true }
func (Token) Plural() string            { return "token" }
func (Token) Comment() string {
	return "A token of the identity module, found by its digest; its end is its delete."
}

// Fields of a token. family is the family a rotation keeps (a login's is the id of its session record, the sid of its ID tokens); scopes,
// audience and amr are lists separated by spaces.
func (t Token) Fields() []z0.Field {
	return []z0.Field{
		digestField("digest").Unique(),
		z0.Enum("kind").Values(tokenKindAccess, tokenKindRefresh, tokenKindCode, tokenKindBrowser, tokenKindMFALogin, tokenKindEnrolLogin),
		z0.String("family").MaxLen(36).Filter(),
		z0.String("scopes").MaxLen(listMax(t.scopeLen)),
		z0.String("audience").MaxLen(4000),
		z0.Time("auth_time"),
		z0.String("amr").MaxLen(255),
		z0.Time("expires_at"),
		z0.Time("used_at").Optional(),
		z0.String("principal_kind").MaxLen(20).Default(string(z0.KindPerson)),
		z0.String("via").MaxLen(255).Optional(),
		z0.String("client_id").MaxLen(255).Optional().NotEdge().Comment("The OAuth client the token was issued to, by its public identifier (a Client Identifier URL has no row); empty for a login's own."),
		z0.String("redirect_uri").MaxLen(2000).Optional(),
		z0.String("code_challenge").MaxLen(128).Optional(),
		z0.String("nonce").MaxLen(512).Optional(),
		z0.Int("attempts").Default(0),
		z0.String("sid").MaxLen(36).Optional().Comment("Of a code and a client's family: the session record of the browser session the code was made from (the sid of the ID tokens), copied to every rotation. A value, not a parent: the end of that session ends no client token (Back-Channel Logout 2.7)."),
		z0.Bool("whole").Optional().Comment("Of an access token of a person's own login: nobody asked for fewer scopes, so the tables alone judge it. Written with the row and never changed; empty reads as not whole, and the token is held to its scopes."),
	}
}

// Edges of a token: the user it is for (actor), the session record of a login's family, and for a client's token its grant and its client's
// row. Each is Cascade: the delete of any ends the token in the parent's transaction.
func (t Token) Edges() []z0.Edge {
	es := []z0.Edge{z0.To("actor", User{}).Cascade(), z0.To("session", Session{}).Optional().Cascade()}
	if t.provider {
		es = append(es, z0.To("grant", OAuthGrant{}).Optional().Cascade(), z0.To("oauth_client", OAuthClient{}).Optional().Cascade())
	}
	return es
}

// Indexes: the prune finds the expired rows by their expiry; a browser session is one row of its family.
func (Token) Indexes() []z0.Index {
	return []z0.Index{z0.Fields("expires_at"), z0.Unique("family").WhereIn("kind", tokenKindBrowser)}
}

// OTP is a code mailed to an address (the table otp): its challenge's digest and the digest of the challenge with the code, the address (email: of
// a change, the new one), the purpose, and what its verify needs (the user, the family of the session that asked, the pair of an identity proof). A code
// of a sign-up by an address with no account names no user.
type OTP struct{ z0.Schema }

func (OTP) Private() platform.Private { return true }
func (OTP) Plural() string            { return "otp" }
func (OTP) Fields() []z0.Field {
	return []z0.Field{
		digestField("id_digest").Unique(),
		digestField("code_digest"),
		z0.Email("email").MaxLen(maxEmail),
		z0.Enum("purpose").Values(PurposeVerify, PurposeReset, PurposeChange, purposeLink),
		z0.Int("attempts").Default(0),
		z0.Time("expires_at"),
		z0.Time("used_at").Optional(),
		z0.String("family").MaxLen(36).Optional(),
		z0.Bool("signup").Default(false),
		z0.String("link_issuer").MaxLen(2000).Optional(),
		z0.String("link_subject").MaxLen(255).Optional(),
	}
}
func (OTP) Edges() []z0.Edge { return []z0.Edge{z0.To("user", User{}).Optional().Cascade()} }

// MFA is the TOTP authenticator of a user (the table mfa): one row each, its secret sealed by core at the address of the row (the module seals
// and opens it through z0.Tx.Seal and Tx.Open as its handler), the last step accepted, the count of wrong codes, the enrolment's challenge and
// the instant its first code confirmed it (confirmed_at: the TOTP is on while that is above the user's cut F, identity.totp_on).
type MFA struct{ z0.Schema }

func (MFA) Private() platform.Private { return true }
func (MFA) Plural() string            { return "mfa" }
func (MFA) Fields() []z0.Field {
	return []z0.Field{
		z0.String("secret").MaxLen(200).Secret().Comment("The TOTP secret, sealed at rest by core at this row's address."),
		z0.Int("last_step").Default(0),
		z0.Int("failures").Default(0),
		digestField("challenge").Optional(),
		z0.Time("failed_at").Optional(),
		z0.Time("locked_until").Optional(),
		z0.Time("pending_until").Optional(),
		z0.Time("confirmed_at").Optional(),
	}
}

// PasskeyCredential is what the module keeps of a passkey's credential (the table passkey_credential), the Level 3 credential record (§4) beside
// the passkey's own record: the credential id and its digest (unique over every row, a deleted one's included: an id is registered once, §7.1
// step 26; the digest is the key, an id of 1023 bytes is longer than an index entry), the public key as COSE and its algorithm, the signature
// counter, BE (written once, never updated: §6.1.3) and uvInitialized (true: every ceremony requires UV). The public key is no secret and is not
// sealed (it grants nothing without its private key) and is shown to nobody.
type PasskeyCredential struct{ z0.Schema }

func (PasskeyCredential) Private() platform.Private { return true }
func (PasskeyCredential) Plural() string            { return "passkey_credential" }
func (PasskeyCredential) Fields() []z0.Field {
	return []z0.Field{
		digestField("credential_digest").Unique().Comment("The digest of the credential id (credentialDigest): what a ceremony finds the credential by."),
		z0.String("credential_id").MaxLen(1366).NotEdge().Comment("The credential id, base64url (at most 1023 bytes): WebAuthn's name of the credential, no record of z0."),
		z0.String("public_key").MaxLen(1366).Comment("The credential public key, a COSE_Key in base64url."),
		z0.Int("alg"),
		z0.Int("sign_count").Default(0),
		z0.Bool("backup_eligible"),
		z0.Bool("uv_initialized"),
	}
}
func (PasskeyCredential) Edges() []z0.Edge {
	return []z0.Edge{z0.To("passkey", Passkey{}).Unique().Cascade(), z0.To("user", User{}).Cascade()}
}

// PasskeyChallenge is a challenge of a passkey ceremony (the table passkey_challenge): its digest (never the value), its purpose (registration
// or authentication), the principal it is bound to (a registration's user; at an authentication the pending login a second
// step answers, or none: the challenge is the attempt), the session record that began a registration, the RP ID, and its end. A ceremony
// deletes it by digest, purpose, binding and session, whatever its outcome, so it serves once.
type PasskeyChallenge struct{ z0.Schema }

func (PasskeyChallenge) Private() platform.Private { return true }
func (PasskeyChallenge) Plural() string            { return "passkey_challenge" }
func (PasskeyChallenge) Fields() []z0.Field {
	return []z0.Field{
		digestField("digest").Unique(),
		z0.Enum("purpose").Values(ceremonyRegistration, ceremonyAuthentication),
		z0.String("bound").MaxLen(64),
		z0.String("session").MaxLen(36),
		z0.String("rp_id").MaxLen(255).NotEdge().Comment("The RP ID the options named (WebAuthn §5.1.4.1): a host, no record of z0."),
		z0.Time("expires_at"),
	}
}
func (PasskeyChallenge) Indexes() []z0.Index { return []z0.Index{z0.Fields("expires_at")} }
func (MFA) Edges() []z0.Edge                 { return []z0.Edge{z0.To("user", User{}).Unique().Cascade()} }

// Recovery is one recovery code of a user's second factor (the table recovery): its digest, and when it was spent.
type Recovery struct{ z0.Schema }

func (Recovery) Private() platform.Private { return true }
func (Recovery) Plural() string            { return "recovery" }
func (Recovery) Fields() []z0.Field {
	return []z0.Field{digestField("digest"), z0.Time("used_at").Optional()}
}
func (Recovery) Edges() []z0.Edge    { return []z0.Edge{z0.To("user", User{}).Cascade()} }
func (Recovery) Indexes() []z0.Index { return []z0.Index{z0.Unique("user", "digest")} }

// Password is the password of a user (the table password): its argon2id hash, compared and never read back, and rehashed_from, the SHA-256 in hex
// of the hash a rehash replaced (NULL after a set of the password): a login that checked that hash still issues.
type Password struct{ z0.Schema }

func (Password) Private() platform.Private { return true }
func (Password) Plural() string            { return "password" }
func (Password) Fields() []z0.Field {
	return []z0.Field{z0.String("hash").MaxLen(512), z0.Time("changed_at"), z0.String("rehashed_from").MaxLen(64).Optional()}
}
func (Password) Edges() []z0.Edge { return []z0.Edge{z0.To("user", User{}).Unique().Cascade()} }

// Attempt is one counted attempt of the throttle (the table attempt): a key and its instant.
type Attempt struct{ z0.Schema }

func (Attempt) Private() platform.Private { return true }
func (Attempt) Plural() string            { return "attempt" }
func (Attempt) Fields() []z0.Field {
	return []z0.Field{z0.String("key").MaxLen(64), z0.Time("at")}
}
func (Attempt) Indexes() []z0.Index { return []z0.Index{z0.Fields("key", "at")} }

// ProofUsed is the digest of a proof of a door (an identity proof) that was used, kept until its end (the table proof_used): a proof works once.
type ProofUsed struct{ z0.Schema }

func (ProofUsed) Private() platform.Private { return true }
func (ProofUsed) Plural() string            { return "proof_used" }
func (ProofUsed) Fields() []z0.Field {
	return []z0.Field{digestField("digest").Unique(), z0.Time("expires_at")}
}
func (ProofUsed) Indexes() []z0.Index { return []z0.Index{z0.Fields("expires_at")} }

// AuthRequest is an authorization request of the provider, kept between /authorize, the login and the consent (the table auth_request).
type AuthRequest struct {
	z0.Schema
	scopeLen int // as Token's
}

func (AuthRequest) Private() platform.Private { return true }
func (AuthRequest) Plural() string            { return "auth_request" }
func (a AuthRequest) Fields() []z0.Field {
	return []z0.Field{
		digestField("digest").Unique(),
		z0.String("client_id").MaxLen(2000).NotEdge().Comment("The client of the request, by its public identifier."),
		z0.String("redirect_uri").MaxLen(2000),
		z0.String("scopes").MaxLen(listMax(a.scopeLen)),
		z0.String("audience").MaxLen(4000),
		z0.String("code_challenge").MaxLen(128).Optional(),
		z0.String("state").MaxLen(maxOpaque).Optional(),
		z0.String("nonce").MaxLen(maxOpaque).Optional(),
		z0.Time("expires_at"),
		z0.Time("consumed_at").Optional(),
		z0.Bool("prompt_none").Default(false),
		z0.Bool("reconsent").Default(false),
		z0.Time("not_before").Optional(),
		z0.Int("max_age").Optional(),
		z0.String("hint_sub").MaxLen(255).Optional(),
		z0.Bool("acr_mfa").Default(false),
		z0.Bool("acr_unknown").Default(false).Comment("acr_values asked only values this server never meets."),
		z0.String("request_error").MaxLen(64).Optional().Comment("The error of a request stored with it while nobody was signed in: answered after the login, never a code."),
	}
}
func (AuthRequest) Indexes() []z0.Index { return []z0.Index{z0.Fields("expires_at")} }

// Registration says who registered a dynamic client (the table registration): the requester's key, for the cap of clients per address. The key
// is the SHA-256 of the registrant's address (an IPv4 address, an IPv6 /64), not keyed: pseudonymous, not anonymous, since a reader of the table
// finds the address by trying every candidate. It lives as long as the client (docs/identity.md, "Retention of identity data").
type Registration struct{ z0.Schema }

func (Registration) Private() platform.Private { return true }
func (Registration) Plural() string            { return "registration" }
func (Registration) Fields() []z0.Field {
	return []z0.Field{
		z0.String("client_id").MaxLen(64).Unique().NotEdge().Comment("The registered client, by its public identifier."),
		z0.String("requester").MaxLen(64),
	}
}
func (Registration) Indexes() []z0.Index { return []z0.Index{z0.Fields("requester")} }

// SigningHorizon is the one row of the JWKS max-age last seen and the instant before which no next key may sign (the table signing_horizon).
type SigningHorizon struct{ z0.Schema }

func (SigningHorizon) Private() platform.Private { return true }
func (SigningHorizon) Plural() string            { return "signing_horizon" }
func (SigningHorizon) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("singleton").Values("one").Unique().Comment("The one row: its one value."),
		z0.Int("max_age_ms"),
		z0.Time("horizon").Optional(),
	}
}

// scopeLen is the length of the declared scopes joined by spaces: what a login stores, and what a client that asks no scope holds. It is maxScopes when
// they are the application's, which the module knows only from the bind on.
func (m *Identity) scopeLen() int {
	if !m.opt.scopesGiven {
		return maxScopes
	}
	return len(strings.Join(m.declaredScopes(), " "))
}

// privateSchemas are the Private resources of the module: the provider's three only with it.
func (m *Identity) privateSchemas() []z0.Interface {
	n := m.scopeLen()
	out := []z0.Interface{Token{provider: m.provider(), scopeLen: n}, OTP{}, MFA{}, Recovery{}, Password{}, Attempt{}, ProofUsed{}, PasskeyCredential{}, PasskeyChallenge{}}
	if m.provider() {
		out = append(out, AuthRequest{scopeLen: n}, Registration{}, SigningHorizon{})
	}
	return out
}

// privateSeed is the table of each Private resource a parent's cascade reaches (a user, a session record, a grant, a client) and the erase of
// core's retention: the delete and the erase are allowed whoever asks, since the delete of the parent was judged (the cascade asks once for
// every child, with the parent's delete as Outer) and a row is erased only after its window (erase_after). An app narrows a table by a new
// version, a deny row that reads the principal alone (a Private table reads nothing else).
func privateSeed() string {
	var b strings.Builder
	for i, res := range []string{"token", "otp", "mfa", "recovery", "password", "passkey_credential"} {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"with-parent","when":{"field":"$request.action","in":["delete","erase"]},"then":{"effect":"allow"}}]}}`)
	}
	return b.String()
}

// identitySQL is the module's one SQL file: its predicates and the state rules of its tables (z0.Plugin.SQL).
//
//go:embed identity.sql
var identitySQL string

// providerMark starts the provider's part of identitySQL.
const providerMark = "-- The provider's rules"

// SQL is the module's one SQL file for an app of schemas (z0.Plugin.SQL; [Identity.Plugin] brings it): the predicates every statement of the
// module calls and the triggers that hold its state rules for every writer; the provider's rules only when the schemas hold the provider's
// table signing_horizon (the module of an Issuer declares it). `<app> migrate diff` writes it into the app's migrations after the tables, and
// the start refuses a database that lacks a function or trigger of it or holds another body.
//
// It refuses (and so does the start, New and Run) schemas where a record other than the module's token names a session: session_settle ends
// a session by its own SQL once its family has no live token, outside the reference check that keeps a named record live, so a session is
// never the target of an edge.
func SQL(schemas []z0.Interface) (string, error) {
	for _, s := range schemas {
		if z0.ResourceName(s) == "token" { // by the resource's name, as the provider's mark below: an app's own embedding of Token is the same table
			continue // the family whose live tokens session_settle reads
		}
		fs, _ := z0.Columns(s) // a schema New refuses is reported there
		for _, f := range fs {
			if f.Target == "session" {
				return "", fmt.Errorf("identity: the edge %s.%s names a session, which identity ends outside the reference check (session_settle, once its family has no live token): a session is never the target of an edge", z0.ResourceName(s), f.Name)
			}
		}
	}
	if slices.ContainsFunc(schemas, func(s z0.Interface) bool { return z0.ResourceName(s) == "signing_horizon" }) {
		return identitySQL, nil
	}
	return identitySQL[:strings.Index(identitySQL, providerMark)], nil
}
