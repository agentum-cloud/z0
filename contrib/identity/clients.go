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
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

var ownClientID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// WithOwnClient is [WithPagesClient] for the application's own pages. At start the
// provider makes their public client once, invitation only, with PKCE, the scope
// openid and a person ceiling. It leaves a changed or soft-deleted client alone. After erasure it makes the client again.
func WithOwnClient(clientID string) Option {
	return func(o *options) { o.pagesClient, o.ownClient = clientID, true }
}

// makeOwnClient asks for a create only if the id has never been used. The lookup
// includes deleted rows. A concurrent first start retries on the same snapshot
// boundary as the insert, and sees the other replica's row on its next try.
func (m *Identity) makeOwnClient(ctx context.Context) error {
	return z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		id := m.opt.pagesClient
		var exists bool
		if err := platform.SQL(tx).QueryRow(tx.Context(), `SELECT EXISTS (SELECT 1 FROM oauth_clients WHERE client_id=$1)`, id).Scan(&exists); err != nil || exists {
			return err
		}
		_, _, err := tx.CreateIfAbsentOn("oauth_client", "client_id", map[string]any{
			"client_id": id, "source": sourceStatic, "name": m.appName(),
			"redirect_uris": []any{m.cfg.Issuer + m.opt.prefix}, "signup_mode": signupModeInvitationOnly,
			"allowed_scopes": "openid", "kind_ceiling": string(z0.KindPerson), "trusted": false,
			"token_endpoint_auth_method": authNone, "pkce_required": true,
		})
		return err
	})
}

// The auth methods of a client at the token endpoint.
const (
	authNone  = "none"
	authBasic = "client_secret_basic"
	authPost  = "client_secret_post"
)

// The sources of a client: a static one is made by the provider and is the only one the consent page presents as
// the deploy's; an api one is created through the API by a person, an agent or a service (the Hook writes it, never the request); a dynamic one is
// registered by the client itself (POST /register). The consent page says that every client but a static one made itself known.
const (
	sourceStatic  = "static"
	sourceAPI     = "api"
	sourceDynamic = "dynamic"
	sourceCIMD    = "cimd" // not a row: a client whose id is an https address, read from its metadata document
)

const maxRedirects = 10

// The sign-up modes of a client (its field signup_mode): what an outside sign-in or an invitation may do through the client. closed admits neither,
// invitation_only admits an accepted invitation, open admits that and a sign-up. An admin picks one
// for each client, and one they make without it is invitation_only: whoever comes in is somebody the rows of invitation let a person invite. Nothing but
// an admin's word is ever open. A registered (dynamic) client has none (NULL), which admits nothing.
const (
	signupModeClosed         = "closed"
	signupModeInvitationOnly = "invitation_only"
	signupModeOpen           = "open"
)

// errDoorClosed rolls the Do of a door back when the client's mode does not admit it: nothing is written.
var errDoorClosed = errors.New("identity: the client's sign-up mode does not admit this door")

// admits reads the client in the transaction of a door (the first statement of its Do, so the mode is the one the door's snapshot sees: a patch is
// in effect for every door that starts after it commits) and says whether its mode is one of modes. An unknown, deleted, registered or
// metadata-document client has no mode and admits nothing.
//
// Law: Accounts.account_through_admitted_door
func admits(tx z0.Tx, clientID string, modes ...string) (bool, error) {
	return admitted(tx.Context(), platform.SQL(tx), clientID, modes...)
}

// admitted is admits for any reader: a door looks at it from the pool before it spends a hash or a call to a verifier (the Do's read is the one that
// decides), and the verify of a sign-up looks again in its own transaction.
func admitted(ctx context.Context, q queryer, clientID string, modes ...string) (bool, error) {
	c, found, err := readClient(ctx, q, clientID)
	return found && slices.Contains(modes, c.signupMode), err
}

// OAuthClient is the resource of the OAuth clients of the provider, the table oauth_clients: who may write one (register it, change its
// redirect addresses, its scopes, its ceiling) is for the rows of the policy, with the kind and the actor of the requester and the record
// as it is. The module's Hook fills client_id (random); who registered the client is its created_by. What widens a client (trusted, pkce_required false, a person
// ceiling, a resource, an actor, a way of authenticating but none, a sign-up mode but closed, the one that is left out too) is for the rows: a registrant's rows state the safe values in their
// conditions on a create and list the fields a patch may change. A confidential client's secret is not here: it is the row of [OAuthClientSecret]
// (a public, dynamic or CIMD client has none). A delete of the client deletes its secret and every live grant that names it (the edges are
// cascades, each child a delete of its own as an inner write of the delete, whatever their number): the rows of oauth_client_secret and oauth_grant
// must let the actor of the delete end them, so a person who deletes a client needs a row for that.
type OAuthClient struct {
	z0.Schema
	issuer   string
	describe func(context.Context, z0.Principal, func(string, string, string))
	declared func() []string // the scopes the application declares, known once it has opened (set by the module's Resources); nil: the Hook does not check them, issuance still does
	scopeLen int             // as Token's: a registration that asks no scope holds every declared one
	algs     []string        // the algorithms the module signs with (set by Resources); nil: the Hook does not check id_token_alg
}

// OAuthProvider reports the public issuer and its supported scopes after the application binds.
// A hand-listed schema without its provider carries no metadata.
func (o OAuthClient) OAuthProvider() (string, []string) {
	if o.declared == nil || o.issuer == "" {
		return "", nil
	}
	return o.issuer, o.declared()
}

// OAuthScopeDescriptions gives the signed-in viewer the code, label and
// optional description of each supported scope. A missing label leaves the code.
func (o OAuthClient) OAuthScopeDescriptions(ctx context.Context, yield func(code, label, description string)) {
	if p, ok := z0.PrincipalFrom(ctx); ok && o.describe != nil && o.issuer != "" {
		o.describe(ctx, p, yield)
	}
}

// Fields of a client: kind_ceiling is the most a token issued to it may be (person, agent or service, never system or unknown).
func (o OAuthClient) Fields() []z0.Field {
	return []z0.Field{
		z0.String("client_id").MaxLen(64).Unique().Optional().Immutable().NotEdge().Comment("The id of the client; random, made at the create. Not an edge: the client's own public identifier, the one a request names it by (not the id of its row)."),
		z0.String("name").MaxLen(100).Title().Comment("What people see it called."),
		z0.JSON("redirect_uris").Label("Addresses").Comment("Where people come back to after they sign in, such as [\"https://app.example.com/callback\"]. At most 10, each whole and exact: https, or http for this machine alone."),
		z0.JSON("post_logout_redirect_uris").Optional().Comment("The exact addresses a logout the client asked for may return to (RP-Initiated Logout): at most 10, judged as redirect_uris are."),
		z0.String("allowed_scopes").MaxLen(listMax(o.scopeLen)).Comment("The scopes a token of the client may carry, separated by spaces, such as openid."),
		z0.Enum("kind_ceiling").Values(string(z0.KindPerson), string(z0.KindAgent), string(z0.KindService)).Default(string(z0.KindAgent)).Filter().Comment("The most a token of this client may be: the kind of a token is the lower of this and the kind of the person's session. A person ceiling is for the rows to admit."),
		z0.Enum("token_endpoint_auth_method").Values(authNone, authBasic, authPost).Default(authNone).Comment("How the client proves itself at /token; none needs PKCE."),
		z0.String("id_token_alg").MaxLen(10).Optional().Comment("The algorithm of the ID tokens issued to the client: RS256 (the default when empty) or another one the module signs with; never none or an HMAC."),
		z0.Bool("pkce_required").Default(true).Comment("Off only for a conformance client; the rows admit it."),
		z0.Bool("trusted").Default(false).Comment("Skips the consent PAGE, never the consent question: a first-party client only, and the rows admit it."),
		z0.Enum("source").Values(sourceStatic, sourceAPI, sourceDynamic).Default(sourceAPI).Immutable().Comment("How the client was made: static by the operator, api through the API (written by the module, never by the request), dynamic by the client itself. A registration writes no trust mark: it makes the client untrusted, PKCE-bound and below a person ceiling, and only a write the rows admit widens it later, of any source."),
		z0.String("resource").MaxLen(maxResource).Unique().Optional().Comment("The https address of the resource server this confidential client is (RFC 8707): tokens may be issued for it, and the client may ask at /introspect about those tokens only. Set by the handler's own write; a registrant's rows leave it out."),
		z0.Enum("signup_mode").Values(signupModeClosed, signupModeInvitationOnly, signupModeOpen).Optional().Filter().Label("Who may join").Comment("Closed: nobody new. Invitation only: whoever is invited. Open: everybody, with an address of mail that they can read. Not given: nobody new either. People who have an account sign in as before, whichever it is."),
		z0.String("backchannel_logout_uri").MaxLen(maxLogoutURI).Optional().Comment("Where the provider posts a logout token when a browser session the client got an ID token of ends (OpenID Connect Back-Channel Logout 1.0): an absolute https address on port 443, with no fragment and no user."),
		z0.Bool("backchannel_logout_session_required").Optional().Comment("The client asks that its logout tokens carry sid (Back-Channel Logout 2.2): every logout token of this provider does."),
	}
}

// Edges: actor is the user a machine acts as (the column actor_id): a client with one signs in as itself (client_credentials) and has no redirect
// address. Set by the handler's own write or an admin's create; a registrant's rows leave it out. It is a restrict, not a cascade: a
// delete of the user is refused 409 referenced while a live machine client acts as them (a machine does not go with a person; the client is deleted
// first).
func (OAuthClient) Edges() []z0.Edge {
	return []z0.Edge{z0.To("actor", User{}).Optional().Immutable()}
}

// NoRestore: a client that was deleted is not restored (no restore route, scope or row can bring it back).
func (OAuthClient) NoRestore() bool { return true }

// Hook completes a client and refuses a bad one. It runs for the writes of the API, and for the two writes the handler makes through the engine
// (a registration, which the context key registeringKey marks, and a delete of an unused registered client, as the handler). A client with an
// actor names a user who is no person.
// Law: Accounts.one_user_never_both
func (o OAuthClient) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch req.Op {
		case z0.OpCreate, z0.OpUpdate, z0.OpPatch:
		default:
			return nil
		}
		regID, registering := ctx.Value(registeringKey{}).(string)
		if registering && (req.Op != z0.OpCreate || regID == "" || !same(rec["client_id"], regID) || !same(rec["source"], sourceDynamic)) {
			return errors.New("a registration makes the one dynamic client it was given")
		}
		create := req.Op == z0.OpCreate
		operated := req.Handler == handlerName // the handler's own write (a static client): the values only it gives are its word
		if operated && (registering || create && (rec["client_id"] == nil || !same(rec["source"], sourceStatic))) {
			return errors.New("the module makes a static client with the id it gives")
		}
		// the way a client authenticates never flips (confidential or public): PKCE may be off only for a confidential client, so a client that
		// turned public would take a code issued with no challenge. client_id is Immutable: the engine refuses its change.
		if !create && !same(req.Old["token_endpoint_auth_method"], rec["token_endpoint_auth_method"]) {
			return errors.New("the member token_endpoint_auth_method of a client does not change")
		}
		if create && !registering && !operated { // POST /register chose the id and the source, the module made them for a static client
			rec["client_id"] = randomID(24)
			rec["source"] = sourceAPI // whatever the body says: static is the module's alone, dynamic is made by POST /register
		}
		// One that an admin or the deploy makes without a mode is by invitation. That is no Default of the field: a replace that leaves the mode out would
		// take it too, and open a closed client to invitations by a word nobody said. A replace leaves none then, and a client that registered itself has none,
		// whatever its body says, until an admin gives it one.
		// Law: Accounts.default_is_by_invitation
		switch {
		case registering:
			rec["signup_mode"] = nil
		case create && rec["signup_mode"] == nil:
			rec["signup_mode"] = signupModeInvitationOnly
		}
		// What widens a client past what a registrant should give it (trusted, pkce_required false, a person ceiling, a resource, an
		// actor, a sign-up mode but closed) is for the rows of the app: a row names the who and, in its `fields` (a patch) or its conditions on the record (a create), the
		// values it admits (docs/identity.md "The rows of the module").
		if o.declared != nil {
			as, _ := rec["allowed_scopes"].(string)
			declared := o.declared()
			if i := slices.IndexFunc(strings.Fields(as), func(s string) bool { return !slices.Contains(declared, s) }); i >= 0 {
				return z0.FieldError{Field: "/allowed_scopes", Code: "unknown_scope", Detail: "a client's scopes are among the ones the application declares: " + strings.Fields(as)[i] + " is not"}
			}
		}
		if r, _ := rec["resource"].(string); r != "" { // only a confidential client is a resource server (RFC 8707); stored in the one case the provider compares
			if r = normalResource(r); rec["token_endpoint_auth_method"] == authNone || !resourceURI(r) {
				return z0.FieldError{Field: "/resource", Code: "invalid_resource", Detail: resourceRule}
			}
			rec["resource"] = r
		}
		actor, _ := rec["actor_id"].(string)
		if actor != "" { // no redirect address: /authorize never matches, the client has the one grant client_credentials
			if l, ok := rec["redirect_uris"].([]any); !ok || len(l) != 0 {
				return z0.FieldError{Field: "/redirect_uris", Code: "invalid_redirect_uris", Detail: "a client with an actor signs in as itself (client_credentials) and has no redirect address"}
			}
			if err := checkMachine(rec); err != nil {
				return err
			}
			if create { // actor_id is Immutable: the kind is read at the create, in its transaction; it never changes after
				u, ok, err := z0.ReaderFrom(ctx).Get("user", actor)
				if err != nil {
					return err
				}
				if ok && u["person"] != false { // a user no row names is the edge's to refuse (unknown_reference)
					return z0.FieldError{Field: "/actor_id", Code: "person_actor", Detail: "a client signs in as a user who is no person (made by CreateNonPerson): a person signs in themselves"}
				}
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
		if u, _ := rec["backchannel_logout_uri"].(string); u != "" {
			if err := checkLogoutURI(u, "443"); err != nil {
				return z0.FieldError{Field: "/backchannel_logout_uri", Code: "invalid_client_metadata", Detail: err.Error()}
			}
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

// registeringKey is the context key of a registration (POST /register): its value is the client_id the module made. Only the module sets it,
// around the Do of insertDynamic, so a request of the API never carries it and its create of a client is still an api client with an id of
// the engine's choosing.
type registeringKey struct{}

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
// client (oauth_client_id is the edge to its row, a cascade: the client's delete deletes the secret). z0 draws the value, shows it once to a
// person with no Via at the create and at the move regenerate, and keeps its digest only; a regenerate keeps the digest it replaces until the
// setting identity.client.secret_overlap has passed. A public, dynamic or CIMD client has no row (nothing of it is ever pending, so core's purge
// of an unactivated row never reaches a client). Who may create or regenerate one is for the rows of the policy, as for a key.
type OAuthClientSecret struct{ z0.Schema }

// Edges: oauth_client is the row of the client this secret opens (the column oauth_client_id), one live secret for a client. The create reads the
// client as its writer (check A of core: a client the writer may not get is an unknown reference, the same answer as one that is not there).
func (OAuthClientSecret) Edges() []z0.Edge {
	return []z0.Edge{z0.To("oauth_client", OAuthClient{}).Unique().Immutable().Cascade()}
}

// Fields of a secret: the member secret is the value z0 draws, secret_previous and secret_previous_until are z0's alone.
func (OAuthClientSecret) Fields() []z0.Field {
	return []z0.Field{
		z0.String("secret").Digest("").Comment("The SHA-256 of the secret, in hex: the secret itself is shown once and kept nowhere."),
		z0.String("secret_previous").PreviousOf("secret", secretOverlap).Comment("The digest a regenerate replaced, accepted until secret_previous_until."),
		z0.Time("secret_previous_until").UntilOf("secret").Comment("When the replaced secret stops working."),
	}
}

// NoRestore: a deleted secret stays ended (make a new one).
func (OAuthClientSecret) NoRestore() bool { return true }

// Hook refuses a create for a client that is not a live confidential one (422): a public client
// has no secret to prove itself with. That the writer may get the client, and that it is live, is core's check of the edge (the writer's get: 400
// unknown_reference, the same answer for a client that is not there and one the rows hide), so a create cannot probe or claim a client it cannot see;
// what is left here is the way the client authenticates, read raw. The Hook runs before that check, so it says "public" only to a writer who may
// get the client: to any other it says nothing, and check A answers as it does for a client that is not there.
func (OAuthClientSecret) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpCreate {
			id, _ := rec["oauth_client_id"].(string)
			c, found, err := z0.ReaderFrom(ctx).Get("oauth_client", id)
			if err != nil {
				return err
			}
			if !found || c["token_endpoint_auth_method"] != authNone {
				return nil
			}
			p, ok := z0.PrincipalFrom(ctx)
			if !ok { // an app without WithAuth
				p = z0.Principal{Actor: req.Actor, Kind: req.Kind, Via: req.Via}
			}
			switch e := z0.Allowed(ctx, z0.Request{Resource: "oauth_client", Op: z0.OpGet, Old: c, At: req.At}, p); {
			case errors.Is(e, z0.ErrForbidden):
				return nil
			case e != nil:
				return e
			}
			return errors.New("a secret belongs to a client that authenticates with one: this client is public")
		}
		return nil
	}
}

// OAuthGrant is the resource of a user's consent to a client, the table oauth_grants: the scopes and the audience the user agreed to. The
// handler writes it (the consent page, a trusted client, a revoke) and the API writes only a delete: the create and the widen are the
// handler's alone (z0.Handler.Only, grantOnly), and the Hook refuses every other write, a restore included. The row of oauth_grant that admits
// the handler's create or widen for the person is the consent question. Reads and the delete are for the rows of the policy: a delete ends the grant and its cascade (the edge token.grant)
// ends every token of it in the same transaction, so an admin whose row allows it ends another person's consent.
type OAuthGrant struct {
	z0.Schema
	scopeLen int // as Token's: a consent to a client that asks no scope holds every declared one, so the bound of `scopes` is never below their length
}

// Indexes: one live grant for a person, a client and a resource (the audience, one address: a consent is for one resource, as a request
// is). The migrations make it by hand, as the index oauth_grants_actor_id_client_id_audience_key.
func (OAuthGrant) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("actor_id", "client_id", "audience").WhereNull("revoked_at")}
}

// Fields of a grant.
func (g OAuthGrant) Fields() []z0.Field {
	return []z0.Field{
		z0.String("client_id").MaxLen(255).Filter().Immutable().NotEdge().Comment("The client the user consented to: its random id, or its Client Identifier URL. Not an edge: it names the client by its public identifier, which a metadata-document client has with no row; the edge oauth_client is the row (Optional), and a grant's client_id is that row's client_id."),
		z0.String("scopes").MaxLen(listMax(g.scopeLen)).Immutable().Comment("The scopes, separated by spaces."),
		z0.String("audience").MaxLen(2000).Immutable().Comment("The address of the resource the grant is for: a person consents to a client for one resource at a time."),
		z0.Enum("consent_kind").Values(string(z0.KindPerson), string(z0.KindAgent), string(z0.KindService)).Immutable().Comment("The kind the user consented at (the lower of the session's kind and the client's ceiling then): a token of the grant is never higher, whatever the ceiling becomes."),
		z0.String("consent_amr").MaxLen(255).Optional().Immutable().Comment("How the user signed in at the consent: the methods of the browser session (amr), sorted and separated by spaces. Only the handler writes it, so a row reads it as proof."),
		z0.Time("consent_auth_time").Optional().Immutable().Comment("When the user signed in at the consent: the login time of the browser session (auth_time). Only the handler writes it."),
		z0.Time("revoked_at").Optional().Immutable().Comment("Set: the grant is withdrawn and every token hung on it is revoked; nothing clears it."),
	}
}

// Edges: actor is the user who consented (the column actor_id; a delete of the user deletes the grant), and oauth_client is the client row the consent
// was given to (the column oauth_client_id, Optional: a document client has no row; Immutable; a delete of the client deletes its grants), so
// GET /oauth_grants?expand=oauth_client carries the name of the client through core's join, gated by the person's get of the client. The
// edge is set by the consent's own write and names the client whose client_id the grant holds. Each child is judged by the rows of oauth_grant.
func (OAuthGrant) Edges() []z0.Edge {
	return []z0.Edge{z0.To("actor", User{}).Immutable().Cascade(), z0.To("oauth_client", OAuthClient{}).Optional().Immutable().Cascade()}
}

// grantActionWiden is the one action of a grant.
const grantActionWiden = "widen"

// Actions: widen is the consent page's write of a live grant, its scopes, the kind they were consented at and the login of that consent. Every
// other member stays as the create wrote it (Immutable).
func (OAuthGrant) Actions() []z0.Action {
	return []z0.Action{z0.Act(grantActionWiden).Input("scopes", "consent_kind", "consent_amr", "consent_auth_time")}
}

// grantOnly are the writes of a grant the handler alone makes (z0.Handler.Only): the consent page's create and widen.
var grantOnly = []z0.Need{{Resource: "oauth_grant", Op: z0.OpCreate}, {Resource: "oauth_grant", Op: grantActionWiden}}

// NoRestore: a grant that was ended is not restored, whoever the rows let (the consent page makes a new one). The engine admits the create and
// the widen from the handler alone (grantOnly), every member is Immutable (a PATCH or a PUT that changes one is core's 400 immutable), and the
// rows say who deletes.
func (OAuthGrant) NoRestore() bool { return true }

// client is a row of oauth_clients as the provider reads it.
type client struct {
	id, name, ceiling, method, source string
	signupMode                        string // the sign-up mode (closed, invitation_only, open); "" for a registered client or a document client: none, which admits nothing
	row                               string // the id of the row (the edge a grant holds), "" for a document client
	secret                            string // the hex digest of its secret, or ""
	previous                          string // the digest a regenerate replaced, "" once its window has ended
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
	coalesce(c.actor_id::text, ''), coalesce(CASE WHEN s.secret_previous_until > now() THEN s.secret_previous END, ''), c.id::text, coalesce(c.signup_mode, '')
	FROM oauth_clients c LEFT JOIN oauth_client_secrets s ON s.oauth_client_id = c.id AND s.deleted_at IS NULL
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
	err = q.QueryRow(ctx, clientSQL, id).Scan(&c.id, &c.name, &c.ceiling, &c.method, &c.secret, &redirects, &scopes, &c.pkce, &c.trusted, &c.source, &c.idAlg, &postLogout, &c.resource, &c.actor, &c.previous, &c.row, &c.signupMode)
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

// secretOK compares a presented secret with the stored digest, and with the one a regenerate replaced, in constant time; a client with no
// secret never matches.
func (c client) secretOK(presented string) bool {
	if presented == "" {
		return false
	}
	d := []byte(z0.DigestOf(presented))
	return subtle.ConstantTimeCompare(d, []byte(c.secret))|subtle.ConstantTimeCompare(d, []byte(c.previous)) == 1
}
