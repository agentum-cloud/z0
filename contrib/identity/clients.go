// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The auth methods of a client at the token endpoint.
const (
	authNone  = "none"
	authBasic = "client_secret_basic"
	authPost  = "client_secret_post"
)

// The sources of a client: a static one is a seed record of the deploy ({"name", "resource": "oauth_client", "record"} of z0.WithSeed, made once at the first install) and is the only one the consent page presents as
// the deploy's; an api one is created through the API by a person, an agent or a service (the Hook writes it, never the request); a dynamic one is
// registered by the client itself (POST /register). The consent page says that every client but a static one made itself known.
const (
	sourceStatic  = "static"
	sourceAPI     = "api"
	sourceDynamic = "dynamic"
	sourceCIMD    = "cimd" // not a row: a client whose id is an https address, read from its metadata document
)

const maxRedirects = 10

// The sign-in modes of a client (its field signup): what an outside sign-in or an invitation may do through the client. closed admits neither,
// invitation admits an accepted invitation, open admits that and a sign-up. There is no default and no mapping from a purpose to a mode: the
// admin (or the deploy, by the `signup` of a seed record) picks one for each client. A registered (dynamic) client has none (NULL), which admits nothing.
const (
	modeClosed     = "closed"
	modeInvitation = "invitation"
	modeOpen       = "open"
)

// errDoorClosed rolls the Do of a door back when the client's mode does not admit it: nothing is written.
var errDoorClosed = errors.New("identity: the client's sign-in mode does not admit this door")

// admits reads the client in the transaction of a door (the first statement of its Do, so the mode is the one the door's snapshot sees: a patch is
// in effect for every door that starts after it commits) and says whether its mode is one of modes. An unknown, deleted, registered or
// metadata-document client has no mode and admits nothing.
//
// Law: Accounts.account_through_admitted_door
func admits(tx z0.Tx, clientID string, modes ...string) (bool, error) {
	return admitted(tx.Context(), tx.SQL(), clientID, modes...)
}

// admitted is admits for any reader: a door looks at it from the pool before it spends a hash or a call to a verifier (the Do's read is the one that
// decides), and the verify of a sign-up looks again in its own transaction.
func admitted(ctx context.Context, q queryer, clientID string, modes ...string) (bool, error) {
	c, found, err := readClient(ctx, q, clientID)
	return found && slices.Contains(modes, c.signup), err
}

// OAuthClient is the resource of the OAuth clients of the provider, the table oauth_clients: who may write one (register it, change its
// redirect addresses, its scopes, its ceiling) is for the rows of the policy, with the kind and the actor of the requester and the record
// as it is. The module's Hook fills client_id (random) and owner (the requester). What widens a client (trusted, pkce_required false, a person
// ceiling, a resource, an actor, a way of authenticating but none, a sign-in mode but closed) is for the rows: a registrant's rows state the safe values in their
// conditions on a create and list the fields a patch may change. A confidential client's secret is not here: it is the row of [OAuthClientSecret]
// (a public, dynamic or CIMD client has none). The Hook of a delete ends every live grant of the client through the engine
// (a delete of oauth_grant for each, as an inner write of the delete): the rows of oauth_grant must let the actor of the delete end them,
// so a person who deletes a client needs a row for that; a client with 1000 grants or more is refused until its grants are ended through the API (a /batch of their deletes).
type OAuthClient struct {
	z0.Schema
	declared []string // the scopes the application declares (set by the module's Resources); nil: the Hook does not check them, issuance still does
	algs     []string // the algorithms the module signs with (set by Resources); nil: the Hook does not check id_token_alg
}

// Fields of a client: kind_ceiling is the most a token issued to it may be (person, agent or service, never system or unknown).
func (OAuthClient) Fields() []z0.Field {
	return []z0.Field{
		z0.String("client_id").MaxLen(64).Unique().Optional().Immutable().NotEdge().Comment("The id of the client; random, made at the create. Not an edge: the client's own public identifier, the one a request names it by (not the id of its row)."),
		z0.String("name").MaxLen(100).Comment("What the consent page calls the client: plain text, never HTML."),
		z0.JSON("redirect_uris").Comment("The exact redirect addresses of the client: a list of at most 10 absolute https addresses (http only for localhost, 127.0.0.1 and [::1]), no fragment."),
		z0.JSON("post_logout_redirect_uris").Optional().Comment("The exact addresses a logout the client asked for may return to (RP-Initiated Logout): at most 10, judged as redirect_uris are."),
		z0.String("allowed_scopes").MaxLen(2000).Comment("The scopes a token of the client may carry, separated by spaces."),
		z0.Enum("kind_ceiling").Values("person", "agent", "service").Default("agent").Filter().Comment("The most a token of this client may be: the kind of a token is the lower of this and the kind of the person's session. A person ceiling is for the rows to admit."),
		z0.Enum("token_endpoint_auth_method").Values(authNone, authBasic, authPost).Default(authNone).Comment("How the client proves itself at /token; none needs PKCE."),
		z0.String("id_token_alg").MaxLen(10).Optional().Comment("The algorithm of the ID tokens issued to the client: RS256 (the default when empty) or another one the module signs with; never none or an HMAC."),
		z0.Bool("pkce_required").Default(true).Comment("Off only for a conformance client; the rows admit it."),
		z0.Bool("trusted").Default(false).Comment("Skips the consent PAGE, never the consent question: a first-party client only, and the rows admit it."),
		z0.Enum("source").Values(sourceStatic, sourceAPI, sourceDynamic).Default(sourceAPI).Immutable().Comment("How the client was made: static by the operator, api through the API (written by the module, never by the request), dynamic by the client itself. A dynamic client never carries trusted or pkce_required false."),
		z0.String("resource").MaxLen(maxResource).Unique().Optional().Comment("The https address of the resource server this confidential client is (RFC 8707): tokens may be issued for it, and the client may ask at /introspect about those tokens only. Set by the module's own write; a registrant's rows leave it out."),
		z0.String("actor").MaxLen(36).Optional().Immutable().Comment("The id of the user a machine acts as: a client with one signs in as itself (client_credentials) and has no redirect address. Set by an administrator's create (the rows of the app admit it); a registrant's rows leave it out."),
		z0.String("owner").MaxLen(255).Optional().Immutable().Filter().Comment("The id of the user who registered the client."),
		z0.Enum("signup").Values(modeClosed, modeInvitation, modeOpen).Optional().Filter().Comment("What a sign-in through this client may do for a person with no account: closed admits nothing, invitation admits the accept of an invitation, open admits that and a sign-up. Required at a create, with no default: the admin (or the deploy) picks it; a registrant's rows admit closed only. A registered client has none, which admits nothing; clearing it fails closed."),
	}
}

// Hook completes a client and refuses a bad one. It runs for the writes of the API, and for the two writes the module makes through the engine
// (a registration, which the context key registeringKey marks, and a delete of an unused registered client, as the module): a delete ends every
// live grant of the client (endGrantsOfClient).
func (o OAuthClient) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch req.Op {
		case z0.OpRestore:
			return errors.New("a client that was deleted is not restored")
		case z0.OpDelete:
			id, _ := req.Old["client_id"].(string)
			return endGrantsOfClient(ctx, id)
		case z0.OpCreate, z0.OpUpdate, z0.OpPatch:
		default:
			return nil
		}
		regID, registering := ctx.Value(registeringKey{}).(string)
		if registering && (req.Op != z0.OpCreate || regID == "" || !same(rec["client_id"], regID) || !same(rec["source"], sourceDynamic)) {
			return errors.New("a registration makes the one dynamic client it was given")
		}
		create := req.Op == z0.OpCreate
		operated := req.Handler == moduleName // the module's own write (a static client, a seed record of the first install): the values only it gives are its word
		if operated && (registering || create && (rec["client_id"] == nil || !same(rec["source"], sourceStatic))) {
			return errors.New("the module makes a static client with the id it gives")
		}
		// the way a client authenticates never flips (confidential or public): PKCE may be off only for a confidential client, so a client that
		// turned public would take a code issued with no challenge. client_id and owner are Immutable: the engine refuses their change.
		if !create && !same(req.Old["token_endpoint_auth_method"], rec["token_endpoint_auth_method"]) {
			return errors.New("the member token_endpoint_auth_method of a client does not change")
		}
		switch {
		case registering: // POST /register: the module chose the id and the source; the owner is the requester, none for a visitor
			rec["owner"] = ownerOf(req.Actor)
		case operated: // the module made the client_id and the source (static), and is no owner
		case create:
			rec["client_id"], rec["owner"] = randomID(24), ownerOf(req.Actor)
			rec["source"] = sourceAPI // whatever the body says: static is the module's alone (a seed record), dynamic is made by POST /register
		}
		switch {
		case registering: // a registered client has no mode, whatever its body says; the admin's patch may give one
			rec["signup"] = nil
		case create && rec["signup"] == nil:
			return z0.FieldError{Field: "/signup", Code: "required", Detail: "a client has a sign-in mode, picked at its create: closed, invitation or open"}
		}
		// What widens a client past what a registrant should give it (trusted, pkce_required false, a person ceiling, a resource, an
		// actor, a sign-in mode but closed) is for the rows of the app: a row names the who and, in its `fields` (a patch) or its conditions on the record (a create), the
		// values it admits (docs/identity.md "The rows of the module").
		if o.declared != nil {
			as, _ := rec["allowed_scopes"].(string)
			if i := slices.IndexFunc(strings.Fields(as), func(s string) bool { return !slices.Contains(o.declared, s) }); i >= 0 {
				return z0.FieldError{Field: "/allowed_scopes", Code: "unknown_scope", Detail: "a client's scopes are among the ones the application declares: " + strings.Fields(as)[i] + " is not"}
			}
		}
		if r, _ := rec["resource"].(string); r != "" { // only a confidential client is a resource server (RFC 8707); stored in the one case the provider compares
			if r = normalResource(r); rec["token_endpoint_auth_method"] == authNone || !resourceURI(r) {
				return z0.FieldError{Field: "/resource", Code: "invalid_resource", Detail: resourceRule}
			}
			rec["resource"] = r
		}
		actor, _ := rec["actor"].(string)
		if actor != "" { // no redirect address: /authorize never matches, the client has the one grant client_credentials
			if l, ok := rec["redirect_uris"].([]any); !ok || len(l) != 0 {
				return z0.FieldError{Field: "/redirect_uris", Code: "invalid_redirect_uris", Detail: "a client with an actor signs in as itself (client_credentials) and has no redirect address"}
			}
			if err := checkMachine(rec); err != nil {
				return err
			}
		} else if err := checkRedirects(rec["redirect_uris"]); err != nil {
			return z0.FieldError{Field: "/redirect_uris", Code: "invalid_redirect_uris", Detail: err.Error()}
		}
		if err := checkPostLogout(rec["post_logout_redirect_uris"], rec["token_endpoint_auth_method"] == authNone); err != nil {
			return z0.FieldError{Field: "/post_logout_redirect_uris", Code: "invalid_redirect_uris", Detail: err.Error()}
		}
		if a, _ := rec["id_token_alg"].(string); a != "" && o.algs != nil && !slices.Contains(o.algs, a) {
			return z0.FieldError{Field: "/id_token_alg", Code: "unsupported_alg", Detail: "the module signs ID tokens with " + strings.Join(o.algs, ", ") + " only (never none or an HMAC)"}
		}
		return nil
	}
}

const resourceRule = "a resource is an absolute https address with no fragment, of at most 255 bytes, and only a confidential client has one"

// checkMachine is the Hook's judgment of a client with an actor (a machine): confidential, an agent or a service, no ID token and no refresh token.
func checkMachine(rec map[string]any) error {
	fault := func(field, code, detail string) error {
		return z0.FieldError{Field: "/" + field, Code: code, Detail: detail}
	}
	scopes := strings.Fields(fmt.Sprint(rec["allowed_scopes"]))
	switch {
	case rec["token_endpoint_auth_method"] == authNone:
		return fault("token_endpoint_auth_method", "invalid_client", "a client with an actor is confidential: it signs in with its secret")
	case z0.ParseKind(fmt.Sprint(rec["kind_ceiling"])) == z0.KindPerson:
		return fault("kind_ceiling", "invalid_client", "a client with an actor is an agent or a service, never a person")
	case slices.Contains(scopes, "openid") || slices.Contains(scopes, "offline_access"):
		return fault("allowed_scopes", "invalid_scope", "a client with an actor gets no ID token and no refresh token: neither openid nor offline_access")
	}
	return nil
}

// ownerOf is the owner a client is stored with: the requester's id, or none (NULL) when nobody is signed in (a registration).
func ownerOf(actor string) any {
	if actor == "" {
		return nil
	}
	return actor
}

// registeringKey is the context key of a registration (POST /register): its value is the client_id the module made. Only the module sets it,
// around the Do of insertDynamic, so a request of the API never carries it and its create of a client is still an api client with an id of
// the engine's choosing.
type registeringKey struct{}

const grantsPage = 200 // the most the Reader of a Hook lists at once

// endGrantsOfClient asks the Writer of the Hook of a client's delete to delete EVERY live grant of the client (deleted_at NULL: the Reader is raw, so no
// row of the app hides one from the list). Each is judged as the delete is, with the delete as Outer, so a row of the app that refuses the grant's
// delete fails the client's delete, loudly, and leaves the client and every grant as they were. The trigger of the grant ends its tokens; the
// trigger of the client revokes the rest. A delete ends fewer than grantsPerDelete grants (the writes one chain may queue, its own among them): a client with that many or more is
// refused, before anything is queued, with an error that says to end the grants first through the API (a /batch of their deletes).
func endGrantsOfClient(ctx context.Context, clientID string) error {
	if clientID == "" {
		return nil
	}
	rd, w := z0.ReaderFrom(ctx), z0.WriterFrom(ctx)
	var ids []string
	seen := map[string]bool{}
	var after any
	for {
		conds := []z0.Filter{z0.Eq("client_id", clientID)}
		if after != nil {
			conds = append(conds, z0.Gte("created_at", after)) // oldest first: the next page starts where this one ended, and the ones seen are skipped
		}
		page, err := rd.List("oauth_grant", grantsPage, conds...)
		if err != nil {
			return err
		}
		fresh := 0
		for _, g := range page {
			after = g["created_at"]
			if id, _ := g["id"].(string); !seen[id] {
				seen[id] = true
				fresh++
				ids = append(ids, id)
			}
		}
		switch {
		case len(ids) >= grantsPerDelete:
			return fmt.Errorf("the client has %d live grants or more, more than one delete ends: end its grants first through the API (POST /batch with a delete of each grant, up to a thousand writes a request), then delete the client", grantsPerDelete)
		case len(page) < grantsPage:
			for _, id := range ids {
				if err := w.Delete("oauth_grant", id); err != nil {
					return err
				}
			}
			return nil
		case fresh == 0:
			return errors.New("the client has more than 200 grants made at one instant: end them first through the API (POST /batch with a delete of each grant)")
		}
	}
}

// grantsPerDelete is the cap of the writes the Hooks of one write may queue (a thousand), and the client's own delete is one of them: a client with this
// many live grants or more is refused, one with fewer has them ended by its delete.
const grantsPerDelete = 1000

// randomID is n random bytes in base64url.
func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails (Go 1.24)
	return base64.RawURLEncoding.EncodeToString(b)
}

// checkRedirects holds the list to what an exact match can trust: one to ten absolute addresses, https (http for a loopback host), no
// fragment, no user, no control character, a clean host.
func checkRedirects(v any) error {
	list, ok := v.([]any)
	if !ok || len(list) == 0 || len(list) > maxRedirects {
		return errors.New("redirect_uris is a list of one to 10 addresses")
	}
	for _, e := range list {
		s, ok := e.(string)
		if !ok {
			return errors.New("every address is a string")
		}
		if err := checkRedirect(s); err != nil {
			return err
		}
	}
	return nil
}

// checkPostLogout judges post_logout_redirect_uris: none (nil or an empty list), or a list that redirect_uris would accept, and without http
// for a public client (RP-Initiated Logout 2 and 3.1: http only when the client is confidential).
func checkPostLogout(v any, public bool) error {
	l, isList := v.([]any)
	if v == nil || isList && len(l) == 0 {
		return nil
	}
	if err := checkRedirects(v); err != nil {
		return err
	}
	if public && slices.ContainsFunc(l, func(e any) bool {
		u, err := url.Parse(e.(string))
		return err != nil || u.Scheme == "http"
	}) {
		return errors.New("a public client has no http address here: https, or a private-use scheme")
	}
	return nil
}

// responseParams are the names a redirect address may not carry in its query: they would collide with what the provider adds (OAuth 2.1 2.3).
var responseParams = []string{"code", "state", "iss", "error", "error_description", "error_uri", "access_token", "id_token", "token_type", "expires_in", "refresh_token"}

// isLoopback says h is a loopback host of RFC 8252 7.3.
func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

// checkRedirect accepts an https address, an http address of a loopback host, and a private-use scheme of RFC 8252 7.1: a reverse domain name
// (it has a dot, so javascript: and data: are out) and one slash, `com.example.app:/path`, with no host.
func checkRedirect(s string) error {
	u, err := url.Parse(s)
	bad := err != nil || len(s) > 2000 || !utf8.ValidString(s) || strings.ContainsAny(s, "\\\r\n\t #") || u.User != nil || u.Fragment != "" || u.Opaque != ""
	if !bad {
		switch u.Scheme {
		case "https":
			bad = u.Host == "" || u.Hostname() == ""
		case "http":
			bad = u.Hostname() == "" || !isLoopback(u.Hostname())
		default: // private-use
			bad = !strings.Contains(u.Scheme, ".") || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") || strings.Contains(s, "://")
		}
	}
	if !bad {
		for _, p := range responseParams {
			bad = bad || u.Query().Has(p)
		}
	}
	if bad {
		return errors.New("a redirect address is absolute: https, http for localhost, 127.0.0.1 and [::1], or a private-use scheme com.example.app:/path; it has no fragment, user, space or response parameter (code, state, error...): " + trunc(s))
	}
	return nil
}

// redirectMatch says got is one of the registered addresses: the same string, or, for a registered loopback http address, the same address
// with any port (RFC 8252 7.3: the app takes a free port at run time).
func redirectMatch(registered []string, got string) bool {
	if slices.Contains(registered, got) {
		return true
	}
	g, err := url.Parse(got)
	if err != nil || g.Scheme != "http" || !isLoopback(g.Hostname()) {
		return false
	}
	return slices.ContainsFunc(registered, func(r string) bool {
		u, err := url.Parse(r)
		if err != nil || u.Scheme != "http" || u.Hostname() != g.Hostname() {
			return false
		}
		u.Host, g.Host = u.Hostname(), g.Hostname() // the port is the one thing that may differ
		return u.String() == g.String()
	})
}

// identityProven says the provider knows who the client is: it authenticates with a secret, or it is the operator's trusted client, or its
// address is an https one it owns. A public client on a loopback or a private-use address is not.
func identityProven(c client, redirect string) bool {
	return c.method != authNone || c.trusted || strings.HasPrefix(redirect, "https://")
}

func trunc(s string) string {
	if len(s) > 60 {
		return s[:60] + "..."
	}
	return s
}

// OAuthClientSecret is the secret of a confidential client, the table oauth_client_secrets: a Digest resource as [APIKey] is, one live row for a
// client (client is the id of its row, a plain field: an edge would make the client's delete a 409). z0 draws the value, shows it once to a
// person with no Via at the create and at the move regenerate, and keeps its digest only; a regenerate keeps the digest it replaces until the
// setting identity.client.secret_overlap has passed. A public, dynamic or CIMD client has no row (nothing of it is ever pending, so core's purge
// of an unactivated row never reaches a client). Who may create or regenerate one is for the rows of the policy, as for a key.
type OAuthClientSecret struct{ z0.Schema }

// Fields of a secret: the member secret is the value z0 draws, secret_previous and secret_previous_until are z0's alone.
func (OAuthClientSecret) Fields() []z0.Field {
	return []z0.Field{
		z0.String("client").MaxLen(36).Unique().Immutable().Filter().Comment("The id of the row of the client this secret opens."),
		z0.String("secret").Digest("").Comment("The SHA-256 of the secret, in hex: the secret itself is shown once and kept nowhere."),
		z0.String("secret_previous").PreviousOf("secret", secretOverlap).Comment("The digest a regenerate replaced, accepted until secret_previous_until."),
		z0.Time("secret_previous_until").UntilOf("secret").Comment("When the replaced secret stops working."),
	}
}

// Hook refuses a restore (a deleted secret stays ended) and a create for a client that is not a live confidential one (422): a public client
// has no secret to prove itself with. The client is read as the writer would read it (judged by the rows of oauth_client, never the raw
// reader): one the writer may not get is as unknown, with the same refusal, so a create cannot probe or claim a client it cannot see.
func (OAuthClientSecret) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch req.Op {
		case z0.OpRestore:
			return errors.New("a secret that was deleted is not restored: make a new one")
		case z0.OpCreate:
			id, _ := rec["client"].(string)
			c, found, err := z0.ReaderFrom(ctx).Get("oauth_client", id)
			if err != nil {
				return err
			}
			if found {
				p, ok := z0.PrincipalFrom(ctx)
				if !ok { // an app without WithAuth
					p = z0.Principal{Actor: req.Actor, Kind: req.Kind, Via: req.Via}
				}
				if e := z0.Allowed(ctx, z0.Request{Resource: "oauth_client", Op: z0.OpGet, Old: c, At: req.At}, p); errors.Is(e, z0.ErrForbidden) {
					found = false
				} else if e != nil {
					return e
				}
			}
			if !found || c["token_endpoint_auth_method"] == authNone {
				return errors.New("a secret belongs to a live client that authenticates with one: not a public client, and not one that is unknown or deleted")
			}
			rec["client"] = c["id"] // the canonical row id: the unique index and a row of the policy see one text, whatever case the body used
		}
		return nil
	}
}

// OAuthGrant is the resource of a user's consent to a client, the table oauth_grants: the scopes and the audience the user agreed to. The
// handler writes it (the consent page, a trusted client, a revoke) and the API writes only a delete: the create and the widen are the
// handler's alone (z0.Handler.Only, grantOnly), and the Hook refuses every other write, a restore included. The row of oauth_grant that admits
// the handler's create or widen for the person is the consent question. Reads and the delete are for the rows of the policy: a delete ends the grant and a trigger (identity.grant_ended)
// revokes every token of it in the same transaction, so an admin whose row allows it ends another person's consent.
type OAuthGrant struct{ z0.Schema }

// Indexes: one live grant for a person, a client and a resource (the audience, one address: a consent is for one resource, as a request
// is). The migrations make it by hand, as the index oauth_grants_actor_client_id_audience_key.
func (OAuthGrant) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("actor", "client_id", "audience").WhereNull("revoked_at")}
}

// Fields of a grant.
func (OAuthGrant) Fields() []z0.Field {
	return []z0.Field{
		z0.String("actor").MaxLen(255).Filter().Immutable().Comment("The id of the user who consented."),
		z0.String("client_id").MaxLen(255).Filter().Immutable().NotEdge().Comment("The client the user consented to: its random id, or its Client Identifier URL. Not an edge yet: it names the client by its public identifier, which a metadata-document client has with no row (story G5e makes the grant's edge)."),
		z0.String("scopes").MaxLen(2000).Immutable().Comment("The scopes, separated by spaces."),
		z0.String("audience").MaxLen(2000).Immutable().Comment("The address of the resource the grant is for: a person consents to a client for one resource at a time."),
		z0.Enum("consent_kind").Values("person", "agent", "service").Immutable().Comment("The kind the user consented at (the lower of the session's kind and the client's ceiling then): a token of the grant is never higher, whatever the ceiling becomes."),
		z0.String("consent_amr").MaxLen(255).Optional().Immutable().Comment("How the user signed in at the consent: the methods of the browser session (amr), sorted and separated by spaces. Only the handler writes it, so a row reads it as proof."),
		z0.Time("consent_auth_time").Optional().Immutable().Comment("When the user signed in at the consent: the login time of the browser session (auth_time). Only the handler writes it."),
		z0.Time("revoked_at").Optional().Immutable().Comment("Set: the grant is withdrawn and every token hung on it is revoked; nothing clears it."),
	}
}

// Edges: oauth_client is the client row the consent was given to (the column oauth_client_id, Optional: a document client has no row; Immutable), so
// GET /oauth_grants?expand=oauth_client carries the name of the client through core's join, gated by the person's get of the client (RT91). The edge is
// set by the consent's own write and names the client whose client_id the grant holds.
func (OAuthGrant) Edges() []z0.Edge {
	return []z0.Edge{z0.To("oauth_client", OAuthClient{}).Optional().Immutable()}
}

// Actions: widen is the consent page's write of a live grant, its scopes, the kind they were consented at and the login of that consent. Every
// other member stays as the create wrote it (Immutable).
func (OAuthGrant) Actions() []z0.Action {
	return []z0.Action{z0.Act("widen").Input("scopes", "consent_kind", "consent_amr", "consent_auth_time")}
}

// grantOnly are the writes of a grant the handler alone makes (z0.Handler.Only): the consent page's create and widen.
var grantOnly = []z0.Need{{Resource: "oauth_grant", Op: z0.OpCreate}, {Resource: "oauth_grant", Op: "widen"}}

// Hook refuses a restore whoever the rows let, and lets every other write through: the engine admits the create and the widen from the handler
// alone (grantOnly), every member is Immutable (a PATCH or a PUT that changes one is core's 400 immutable), and the rows say who deletes.
func (OAuthGrant) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, _ map[string]any) error {
		if req.Op == z0.OpRestore {
			return errors.New("a grant that was ended is not restored: the consent page makes a new one")
		}
		return nil
	}
}

// client is a row of oauth_clients as the provider reads it.
type client struct {
	id, name, ceiling, method, source string
	signup                            string // the sign-in mode (closed, invitation, open); "" for a registered client or a document client: none, which admits nothing
	row                               string // the id of the row (the edge a grant holds), "" for a document client
	secret                            string // the hex digest of its secret, or ""
	previous                          string // the digest a rotation replaced, "" once its window has ended
	actor                             string // the user a machine acts as, "" for a client that is not one
	resource                          string // the resource server it is, "" for none
	redirects                         []string
	postLogout                        []string // where a logout the client asked for may return to
	scopes                            []string
	pkce, trusted                     bool
	idAlg                             string // the algorithm of its ID tokens; empty is RS256
}

// clientSQL reads a client with its live secret row, if it has one (the unique live client of the row gives at most one): the current digest, and
// the previous one while its window is open.
const clientSQL = `SELECT c.client_id, c.name, c.kind_ceiling, c.token_endpoint_auth_method, coalesce(s.secret, ''), c.redirect_uris, c.allowed_scopes, c.pkce_required, c.trusted, c.source, coalesce(c.id_token_alg, ''), coalesce(c.post_logout_redirect_uris, '[]'::jsonb), coalesce(c.resource, ''),
	coalesce(c.actor, ''), coalesce(CASE WHEN s.secret_previous_until > now() THEN s.secret_previous END, ''), c.id::text, coalesce(c.signup, '')
	FROM oauth_clients c LEFT JOIN oauth_client_secrets s ON s.client = c.id::text AND s.deleted_at IS NULL
	WHERE c.client_id = $1 AND c.deleted_at IS NULL`

type queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// readClient reads the client with this id from q (the pool, or the transaction of a redemption, which must never use one read earlier).
// found is false for an unknown, a deleted or an unreadable row (a ceiling that is not a kind is none).
func readClient(ctx context.Context, q queryer, id string) (c client, found bool, err error) {
	if id == "" || len(id) > 64 {
		return c, false, nil
	}
	var redirects, postLogout []byte
	var scopes string
	err = q.QueryRow(ctx, clientSQL, id).Scan(&c.id, &c.name, &c.ceiling, &c.method, &c.secret, &redirects, &scopes, &c.pkce, &c.trusted, &c.source, &c.idAlg, &postLogout, &c.resource, &c.actor, &c.previous, &c.row, &c.signup)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if err := json.Unmarshal(redirects, &c.redirects); err != nil || z0.ParseKind(c.ceiling) == z0.KindUnknown {
		return c, false, nil
	}
	if json.Unmarshal(postLogout, &c.postLogout) != nil {
		c.postLogout = nil // an unreadable list is none: nothing is redirected to
	}
	c.scopes = strings.Fields(scopes)
	return c, true, nil
}

// secretOK compares a presented secret with the stored digest, and with the one a rotation replaced, in constant time; a client with no
// secret never matches.
func (c client) secretOK(presented string) bool {
	if presented == "" {
		return false
	}
	d := []byte(z0.DigestOf(presented))
	return subtle.ConstantTimeCompare(d, []byte(c.secret))|subtle.ConstantTimeCompare(d, []byte(c.previous)) == 1
}
