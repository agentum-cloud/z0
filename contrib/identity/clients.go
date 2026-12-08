// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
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

// The sources of a client: a static one is made by the operator (z0identity client add, AddClient) and is the only one the consent page presents as
// the operator's; an api one is created through the API by a person, an agent or a service (the Hook writes it, never the request); a dynamic one is
// registered by the client itself (POST /register). The consent page says that every client but a static one made itself known.
const (
	sourceStatic  = "static"
	sourceAPI     = "api"
	sourceDynamic = "dynamic"
	sourceCIMD    = "cimd" // not a row: a client whose id is an https address, read from its metadata document
)

const (
	maxRedirects  = 10
	secretDigestP = "sha256:"
)

// OAuthClient is the resource of the OAuth clients of the provider, the table oauth_clients: who may write one (register it, change its
// redirect addresses, its scopes, its ceiling) is for the rows of the policy, with the kind and the actor of the requester and the record
// as it is. The module's Hook fills client_id (random), owner (the requester) and who set the ceiling, trusted and pkce_required, and
// refuses the three values that only the operator gives (trusted, pkce_required false, a person ceiling: z0identity client add and set).
// The secret is made by the operator (z0identity client add --confidential), kept as a sha256 digest and in no answer; the operator alone also
// gives the resource and the actor, and rotates the secret. The Hook of a delete ends every live grant of the client through the engine
// (a delete of oauth_grant for each, as an inner write of the delete): the rows of oauth_grant must let the actor of the delete end them,
// so a person who deletes a client needs a row for that; a client with 1000 grants or more is refused until [Module.EndGrantsOf].
type OAuthClient struct {
	z0.Schema
	declared []string // the scopes the application declares (set by the module's Resources); nil: the Hook does not check them, issuance still does
	algs     []string // the algorithms the module signs with (set by Resources); nil: the Hook does not check id_token_alg
}

// Fields of a client: kind_ceiling is the most a token issued to it may be (person, agent or service, never system or unknown).
func (OAuthClient) Fields() []z0.Field {
	return []z0.Field{
		z0.String("client_id").MaxLen(64).Unique().Optional().Immutable().Comment("The id of the client; random, made at the create."),
		z0.String("name").MaxLen(100).Comment("What the consent page calls the client: plain text, never HTML."),
		z0.JSON("redirect_uris").Comment("The exact redirect addresses of the client: a list of at most 10 absolute https addresses (http only for localhost, 127.0.0.1 and [::1]), no fragment."),
		z0.JSON("post_logout_redirect_uris").Optional().Comment("The exact addresses a logout the client asked for may return to (RP-Initiated Logout): at most 10, judged as redirect_uris are."),
		z0.String("allowed_scopes").MaxLen(2000).Comment("The scopes a token of the client may carry, separated by spaces."),
		z0.Enum("kind_ceiling").Values("person", "agent", "service").Default("agent").Filter().Comment("The most a token of this client may be: the kind of a token is the lower of this and the kind of the person's session. person is set by the operator only (z0identity client)."),
		z0.Enum("token_endpoint_auth_method").Values(authNone, authBasic, authPost).Default(authNone).Comment("How the client proves itself at /token; none needs PKCE."),
		z0.String("id_token_alg").MaxLen(10).Optional().Comment("The algorithm of the ID tokens issued to the client: RS256 (the default when empty) or another one the module signs with; never none or an HMAC."),
		z0.Bool("pkce_required").Default(true).Comment("Off only for a conformance client, and only the operator turns it off (z0identity client). Who set it is kept in pkce_set_by_kind and pkce_set_by_actor."),
		z0.Bool("trusted").Default(false).Comment("Skips the consent PAGE, never the consent question: a first-party client only, and only the operator sets it (z0identity client). Who set it is kept in trusted_set_by_kind and trusted_set_by_actor."),
		z0.Enum("source").Values(sourceStatic, sourceAPI, sourceDynamic).Default(sourceAPI).Immutable().Comment("How the client was made: static by the operator, api through the API (written by the module, never by the request), dynamic by the client itself. A dynamic client never carries trusted or pkce_required false."),
		z0.String("secret").MaxLen(200).Secret().Optional().Comment("The sha256 digest of the secret of a confidential client: made by the operator (z0identity client add --confidential), never chosen through the API, never shown."),
		z0.String("resource").MaxLen(maxResource).Unique().Optional().Comment("The https address of the resource server this confidential client is (RFC 8707): tokens may be issued for it, and the client may ask at /introspect about those tokens only. Set by the operator (z0identity client), never through the API."),
		z0.String("secret_previous").MaxLen(200).Secret().Optional().Comment("The digest of the secret a rotation replaced (z0identity client secret), accepted until secret_previous_until."),
		z0.Time("secret_previous_until").Optional().Comment("When the replaced secret stops working."),
		z0.String("actor").MaxLen(36).Optional().Immutable().Comment("The id of the user a machine acts as: a client with one signs in as itself (client_credentials) and has no redirect address. Set by the operator (z0identity client add --actor), never through the API."),
		z0.String("owner").MaxLen(255).Optional().Immutable().Filter().Comment("The id of the user who registered the client."),
		z0.String("ceiling_set_by_kind").MaxLen(10).Optional().Comment("The kind of the requester whose write last set the ceiling."),
		z0.String("ceiling_set_by_actor").MaxLen(255).Optional().Comment("The actor whose write last set the ceiling."),
		z0.String("trusted_set_by_kind").MaxLen(10).Optional().Comment("The kind of the requester whose write last set trusted."),
		z0.String("trusted_set_by_actor").MaxLen(255).Optional().Comment("The actor whose write last set trusted."),
		z0.String("pkce_set_by_kind").MaxLen(10).Optional().Comment("The kind of the requester whose write last set pkce_required."),
		z0.String("pkce_set_by_actor").MaxLen(255).Optional().Comment("The actor whose write last set pkce_required."),
	}
}

// Hook completes a client and refuses a bad one. It runs for the writes of the API, and for the two writes the module makes through the engine
// (a registration, which the context key registeringKey marks, and a delete of an unused registered client, as the module): a delete ends every
// live grant of the client (endGrantsOfClient).
func (o OAuthClient) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if err := notTheOperator(ctx, req); err != nil {
			return err
		}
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
		operated := operating(ctx, req) // the operator's own write (AddClient, SetClient, RotateClientSecret): the values only it gives are its word
		if operated && (registering || create && (rec["client_id"] == nil || !same(rec["source"], sourceStatic))) {
			return errors.New("the operator makes a static client with the id it gives")
		}
		// the way a client authenticates never flips (confidential or public): PKCE may be off only for a confidential client, so a client that
		// turned public would take a code issued with no challenge
		for _, f := range []string{"client_id", "owner", "token_endpoint_auth_method"} {
			if !create && !same(req.Old[f], rec[f]) {
				return errors.New("the member " + f + " of a client does not change")
			}
		}
		switch {
		case registering: // POST /register: the module chose the id and the source; the owner is the requester, none for a visitor
			rec["owner"] = ownerOf(req.Actor)
		case operated: // the operator made the client_id and the source (static), and is no owner
		case create:
			rec["client_id"], rec["owner"] = randomID(24), ownerOf(req.Actor)
			rec["source"] = sourceAPI // whatever the body says: static is the operator's alone (z0identity), dynamic is made by POST /register
		}
		// Three values widen a client past what any registrant should give it: trusted, pkce_required false and kind_ceiling person. No row of the
		// policy admits a who for them and no caller of the API sets them: the operator does, with z0identity (the database access they already
		// hold), which writes the ghost fields as operator. A value already stored may stay while the rest of the client is changed or the value is
		// lowered. Who set each of the three is kept in its pair of ghost fields, written here and never taken from the request.
		for _, g := range []struct{ f, kind, actor string }{{"kind_ceiling", "ceiling_set_by_kind", "ceiling_set_by_actor"}, {"trusted", "trusted_set_by_kind", "trusted_set_by_actor"},
			{"pkce_required", "pkce_set_by_kind", "pkce_set_by_actor"}} {
			if elevating(g.f, rec[g.f]) && (create || !same(req.Old[g.f], rec[g.f])) && !operated {
				return z0.FieldError{Field: "/" + g.f, Code: "operator_only", Detail: "this value is set by the operator with z0identity client, never through the API"}
			}
			switch {
			case operated && (create || !same(req.Old[g.f], rec[g.f])):
				rec[g.kind], rec[g.actor] = operatorKind, req.Actor
			case create || !same(req.Old[g.f], rec[g.f]):
				rec[g.kind], rec[g.actor] = string(req.Kind), req.Actor
			default:
				rec[g.kind], rec[g.actor] = req.Old[g.kind], req.Old[g.actor]
			}
		}
		if o.declared != nil {
			as, _ := rec["allowed_scopes"].(string)
			if i := slices.IndexFunc(strings.Fields(as), func(s string) bool { return !slices.Contains(o.declared, s) }); i >= 0 {
				return z0.FieldError{Field: "/allowed_scopes", Code: "unknown_scope", Detail: "a client's scopes are among the ones the application declares: " + strings.Fields(as)[i] + " is not"}
			}
		}
		// A resource server asks about other clients' tokens, and a machine acts as a user: which one, and which replaced secret still proves it,
		// is the operator's word alone.
		for _, f := range []string{"resource", "actor", "secret_previous", "secret_previous_until"} {
			if !operated && (create && rec[f] != nil || !create && !same(req.Old[f], rec[f])) {
				if _, ok := rec[f]; !ok {
					rec[f] = nil // a member the write removed: the pointer of the refusal must resolve
				}
				return z0.FieldError{Field: "/" + f, Code: "operator_only", Detail: "this value of a client is set by the operator with z0identity client, never through the API"}
			}
		}
		actor, _ := rec["actor"].(string)
		if actor != "" { // no redirect address: /authorize never matches, the client has the one grant client_credentials
			if l, ok := rec["redirect_uris"].([]any); !ok || len(l) != 0 {
				return z0.FieldError{Field: "/redirect_uris", Code: "invalid_redirect_uris", Detail: "a client with an actor signs in as itself (client_credentials) and has no redirect address"}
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
		// A secret is never a registrant's choice (RFC 6749 2.3.1, 10.10): the API makes public clients only, and a confidential client (a
		// secret of 256 random bits, kept as a digest, shown once) is made by the operator with z0identity client add --confidential.
		if s, _ := rec["secret"].(string); s != "" && (create || !same(req.Old["secret"], s)) && !operated {
			return z0.FieldError{Field: "/secret", Code: "operator_only", Detail: "a client secret is made by the operator with z0identity client add --confidential, never chosen through the API"}
		}
		if m := rec["token_endpoint_auth_method"]; (m != authNone || actor != "") && (create || !same(req.Old["token_endpoint_auth_method"], m)) && !operated { // a machine keeps its secret
			return z0.FieldError{Field: "/token_endpoint_auth_method", Code: "operator_only", Detail: "a client made through the API is public (none, with PKCE): a confidential client is made by the operator with z0identity client add --confidential"}
		}
		return nil
	}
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
// refused, before anything is queued, with an error that says to end the grants first with [Module.EndGrantsOf], which does it in batches.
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
			return fmt.Errorf("the client has %d live grants or more, more than one delete ends: end its grants first with the identity module's EndGrantsOf, which ends them in batches, then delete the client", grantsPerDelete)
		case len(page) < grantsPage:
			for _, id := range ids {
				if err := w.Delete("oauth_grant", id); err != nil {
					return err
				}
			}
			return nil
		case fresh == 0:
			return errors.New("the client has more than 200 grants made at one instant: end them first with the identity module's EndGrantsOf")
		}
	}
}

// grantsPerDelete is the cap of the writes the Hooks of one write may queue (a thousand), and the client's own delete is one of them: a client with this
// many live grants or more is refused, one with fewer has them ended by its delete.
const grantsPerDelete = 1000

// elevating reports whether v is the value of field f that only the operator sets.
func elevating(f string, v any) bool {
	switch f {
	case "trusted":
		return v == true
	case "pkce_required":
		return v == false
	}
	return v == "person" // kind_ceiling
}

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

// OAuthGrant is the resource of a user's consent to a client, the table oauth_grants: the scopes and the audience the user agreed to. The
// module writes it (the consent page, a trusted client, a revoke) and the API writes only a delete: its Hook refuses every other write, a
// restore included. Before it writes one the module asks the rules of the application with [z0.Allowed]: a create by the session's user (the
// rows of oauth_grant). Reads and the delete are for the rows of the policy: a delete ends the grant and a trigger (identity.grant_ended)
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
		z0.String("actor").MaxLen(255).Filter().Comment("The id of the user who consented."),
		z0.String("client_id").MaxLen(255).Filter().Comment("The client the user consented to: its random id, or its Client Identifier URL."),
		z0.String("scopes").MaxLen(2000).Comment("The scopes, separated by spaces."),
		z0.String("audience").MaxLen(2000).Comment("The address of the resource the grant is for: a person consents to a client for one resource at a time."),
		z0.Enum("consent_kind").Values("person", "agent", "service").Comment("The kind the user consented at (the lower of the session's kind and the client's ceiling then): a token of the grant is never higher, whatever the ceiling becomes."),
		z0.Time("revoked_at").Optional().Comment("Set: the grant is withdrawn and every token hung on it is revoked; nothing clears it."),
	}
}

// consentingKey is the context key of the consent page's write: its value is the actor who consents. Only the module sets it, around the Do of
// writeGrant, so a request of the API never carries it.
type consentingKey struct{}

// Hook lets a delete through (the rows say who may), lets the consent page's own create and widening through (the context key the page sets, for the
// actor who consents, and nothing of the grant but its scopes and consent kind changing), and refuses every other write, whoever the rows let: a
// person never makes or widens a grant of their own through the API.
func (OAuthGrant) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if err := notTheOperator(ctx, req); err != nil {
			return err
		}
		switch req.Op {
		case z0.OpDelete:
			return nil
		case z0.OpRestore:
			return errors.New("a grant that was ended is not restored: the consent page makes a new one")
		case z0.OpCreate, z0.OpPatch:
			who, ok := ctx.Value(consentingKey{}).(string)
			if !ok || who == "" || req.Actor != who || !same(rec["actor"], who) {
				break
			}
			for _, f := range []string{"actor", "client_id", "audience", "revoked_at"} {
				if req.Op == z0.OpPatch && !same(req.Old[f], rec[f]) {
					return errors.New("the member " + f + " of a grant does not change")
				}
			}
			return nil
		}
		return errors.New("a grant is made by the consent page of the provider, not here")
	}
}

// client is a row of oauth_clients as the provider reads it.
type client struct {
	id, name, ceiling, method, source string
	secret                            string // "sha256:<hex>" or ""
	previous                          string // the digest a rotation replaced, "" once its window has ended
	actor                             string // the user a machine acts as, "" for a client that is not one
	resource                          string // the resource server it is, "" for none
	redirects                         []string
	postLogout                        []string // where a logout the client asked for may return to
	scopes                            []string
	pkce, trusted                     bool
	idAlg                             string // the algorithm of its ID tokens; empty is RS256
}

const clientSQL = `SELECT client_id, name, kind_ceiling, token_endpoint_auth_method, coalesce(secret, ''), redirect_uris, allowed_scopes, pkce_required, trusted, source, coalesce(id_token_alg, ''), coalesce(post_logout_redirect_uris, '[]'::jsonb), coalesce(resource, ''),
	coalesce(actor, ''), coalesce(CASE WHEN secret_previous_until > now() THEN secret_previous END, '')
	FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL`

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
	err = q.QueryRow(ctx, clientSQL, id).Scan(&c.id, &c.name, &c.ceiling, &c.method, &c.secret, &redirects, &scopes, &c.pkce, &c.trusted, &c.source, &c.idAlg, &postLogout, &c.resource, &c.actor, &c.previous)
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
	got := sha256.Sum256([]byte(presented))
	d := []byte(secretDigestP + hex.EncodeToString(got[:]))
	return subtle.ConstantTimeCompare(d, []byte(c.secret))|subtle.ConstantTimeCompare(d, []byte(c.previous)) == 1
}
