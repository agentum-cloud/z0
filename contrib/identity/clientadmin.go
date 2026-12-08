// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The operator's author in the ghost fields and in created_by and updated_by: the principal of the command line ([operator]) is the actor, the
// ghost fields of a client say operator as the kind.
const (
	operatorKind  = "operator"
	operatorActor = "cli"
)

const resourceRule = "a resource is an absolute https address with no fragment, of at most 255 bytes, and only a confidential client has one"

// ErrNoClient is what [SetClient] returns for a client that is absent, deleted or not static.
var ErrNoClient = errors.New("identity: there is no static client with this id")

// ClientSpec is a client the operator registers with [AddClient]. Trusted, NoPKCE and a person Ceiling are the three values the API refuses to
// anyone: they are given here, by the operator, like AddUser.
type ClientSpec struct {
	Name         string
	RedirectURIs []string
	// PostLogoutRedirectURIs are where a logout the client asked for may return to (RP-Initiated Logout): none is fine.
	PostLogoutRedirectURIs []string
	Scopes                 []string // the scopes a token of the client may carry
	Ceiling                string   // person, agent or service; empty is agent
	Method                 string   // none, client_secret_basic or client_secret_post; empty is none
	Trusted                bool     // skips the consent page, never the consent question
	NoPKCE                 bool     // a conformance client that does not send a challenge: it needs NoPKCEReason (ASVS 5.0 V10.4.6 L2 does not allow it)
	NoPKCEReason           string   // why PKCE is off: one row of z0_operator_log is written with the client, in one transaction, no secret in it
	Resource               string   // the https address of the resource server the client is (it needs a secret), "" for none
	// Actor is the id of the user a machine acts as: the client then signs in as itself (client_credentials). It needs a secret, an agent or
	// service ceiling, no redirect address and neither openid nor offline_access among its scopes. It never changes.
	Actor string
}

// AddClient registers a static client and returns its id and, for a client that authenticates, its secret, which is shown this once (only a
// digest is kept). The secret is made here: 32 random bytes. It writes through the engine as the operator ([z0.Do] with the principal of the
// command line, a person named cli: the Hook of OAuthClient admits the three values only the operator gives under that principal alone, and
// records operator in every ghost field), so the rows of the application judge the create and it leaves its outbox rows. ctx must be the
// context of an app ([z0.App.Context]); a client the rows refuse is [z0.ErrForbidden] and nothing is written.
func AddClient(ctx context.Context, pool *pgxpool.Pool, s ClientSpec) (id, secret string, err error) {
	if s.Ceiling == "" {
		s.Ceiling = "agent"
	}
	if s.Method == "" {
		s.Method = authNone
	}
	if s.Name == "" || len(s.Name) > 100 {
		return "", "", errors.New("identity: a client needs a name of at most 100 characters, plain text")
	}
	if s.NoPKCE && strings.TrimSpace(s.NoPKCEReason) == "" {
		return "", "", errNoPKCEReason
	}
	if k := z0.ParseKind(s.Ceiling); k != z0.KindPerson && k != z0.KindAgent && k != z0.KindService {
		return "", "", errors.New("identity: the ceiling is person, agent or service")
	}
	if s.Method != authNone && s.Method != authBasic && s.Method != authPost {
		return "", "", errors.New("identity: the auth method is none, client_secret_basic or client_secret_post")
	}
	if s.NoPKCE && s.Method == authNone {
		return "", "", errPublicPKCE
	}
	s.Resource = normalResource(s.Resource)
	if s.Resource != "" && (s.Method == authNone || !resourceURI(s.Resource)) {
		return "", "", errors.New("identity: " + resourceRule)
	}
	redirects := make([]any, len(s.RedirectURIs))
	for i, r := range s.RedirectURIs {
		redirects[i] = r
	}
	if s.Actor == "" {
		if err := checkRedirects(redirects); err != nil {
			return "", "", err
		}
	} else if err := checkMachine(s); err != nil {
		return "", "", err
	}
	postLogout := make([]any, len(s.PostLogoutRedirectURIs))
	for i, r := range s.PostLogoutRedirectURIs {
		postLogout[i] = r
	}
	if err := checkPostLogout(postLogout, s.Method == authNone); err != nil {
		return "", "", err
	}
	id = randomID(24)
	rec := map[string]any{
		"client_id": id, "name": s.Name, "redirect_uris": redirects, "allowed_scopes": strings.Join(s.Scopes, " "), "kind_ceiling": s.Ceiling,
		"token_endpoint_auth_method": s.Method, "pkce_required": !s.NoPKCE, "trusted": s.Trusted, "source": sourceStatic, "post_logout_redirect_uris": postLogout,
	}
	if s.Method != authNone {
		secret = randomID(32)
		rec["secret"] = secretDigestP + hex.EncodeToString(digestOf(secret))
	}
	if s.Resource != "" {
		rec["resource"] = s.Resource
	}
	if s.Actor != "" {
		rec["actor"] = s.Actor
	}
	why := ""
	if s.NoPKCE {
		why = s.NoPKCEReason
	}
	err = operate(ctx, pool, "", func(tx z0.Tx) error {
		if s.Actor != "" { // the actor is a live user: read in the transaction that writes the client
			var live bool
			if e := tx.SQL().QueryRow(tx.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id::text = $1 AND disabled_at IS NULL AND deleted_at IS NULL)`, s.Actor).Scan(&live); e != nil {
				return e
			}
			if !live {
				return errActorNotLive
			}
		}
		if _, e := tx.Create("oauth_client", rec); e != nil {
			return e
		}
		return logNoPKCE(tx, id, why)
	})
	if err != nil {
		return "", "", err
	}
	return id, secret, nil
}

var errNoPKCEReason = errors.New("identity: turning PKCE off for a client needs a reason (--reason TEXT; a client with pkce_required false does not meet ASVS 5.0 V10.4.6 L2: use it for a conformance client only)")

var errPublicPKCE = errors.New("identity: PKCE is never turned off for a public client (auth method none): it has no secret, so the challenge is all that proves it is the one that asked (add --confidential for a client that may do without)")

var errActorNotLive = errors.New("identity: the actor is the id of a live user")

// logNoPKCE appends, in the transaction of the write, one row of z0_operator_log (the client and the reason, no secret) when a reason is given.
// The table belongs to an app with a settings resource; without it PKCE would go off with no trace, so the write is refused and nothing is
// written.
func logNoPKCE(tx z0.Tx, clientID, reason string) error {
	if reason == "" {
		return nil
	}
	_, e := tx.SQL().Exec(tx.Context(), `INSERT INTO z0_operator_log (id, at, actor, kind, action, key, reason) VALUES (gen_random_uuid(), now(), 'operator', 'system', 'identity.client.no_pkce', $1, $2)`, clientID, reason)
	var pg *pgconn.PgError
	if errors.As(e, &pg) && pg.Code == "42P01" {
		return errors.New("identity: the table z0_operator_log does not exist (the application has no settings resource): PKCE is not turned off, since it would leave no trace")
	}
	return e
}

// checkMachine judges a client with an actor, before any read.
func checkMachine(s ClientSpec) error {
	switch {
	case s.Method == authNone:
		return errors.New("identity: a client with an actor is confidential: it signs in with its secret")
	case z0.ParseKind(s.Ceiling) == z0.KindPerson:
		return errors.New("identity: a client with an actor is an agent or a service, never a person")
	case len(s.RedirectURIs) > 0:
		return errors.New("identity: a client with an actor has no redirect address")
	case slices.Contains(s.Scopes, "openid") || slices.Contains(s.Scopes, "offline_access"):
		return errors.New("identity: a client with an actor gets no ID token and no refresh token: neither openid nor offline_access")
	}
	return nil
}

// clientOf reads the live client with this client_id in the Do: nil when there is none.
func clientOf(tx z0.Tx, id string) (map[string]any, error) {
	rows, err := tx.List("oauth_client", 1, z0.Eq("client_id", id))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// RotateClientSecret gives a confidential static client a new secret, shown this once, and keeps the one it replaces valid for overlap (by
// the clock of the Do; 0 ends it now). At most two secrets work: a second rotation ends the older at once. Tokens already issued live on. It
// writes as the operator, as [AddClient] does; ctx must be the context of an app.
func RotateClientSecret(ctx context.Context, pool *pgxpool.Pool, id string, overlap time.Duration) (secret string, err error) {
	if overlap < 0 {
		return "", errors.New("identity: the overlap is not negative")
	}
	secret = randomID(32)
	err = operate(ctx, pool, "", func(tx z0.Tx) error {
		c, e := clientOf(tx, id)
		if e != nil {
			return e
		}
		if c == nil || c["source"] != sourceStatic || c["token_endpoint_auth_method"] == authNone {
			return fmt.Errorf("%w that has a secret", ErrNoClient)
		}
		patch := map[string]any{"secret": secretDigestP + hex.EncodeToString(digestOf(secret)), "secret_previous": nil, "secret_previous_until": nil}
		if overlap > 0 { // the secret this write replaces still proves the client until the overlap ends
			patch["secret_previous"] = c["secret"]
			patch["secret_previous_until"] = z0.At(tx.Context()).Add(overlap).UTC().Format(time.RFC3339Nano)
		}
		_, e = tx.Patch("oauth_client", fmt.Sprint(c["id"]), patch)
		return e
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// ClientChange is what [SetClient] changes: a nil field is left alone.
type ClientChange struct {
	Trusted *bool
	// NoPKCE changes a static client only. Turning PKCE off (true) needs NoPKCEReason, written to z0_operator_log in the same transaction.
	NoPKCE       *bool
	NoPKCEReason string
	Ceiling      *string
	// Resource is the resource server a confidential static client is.
	Resource *string
}

// SetClient sets trusted, pkce_required, the ceiling or the resource of a client of the operator (static) or one made through the API (api) as the operator, and
// records operator as who set each. A client that is dynamic never carries these values, so it is not found here; PKCE is changed on a
// static client only. It writes as the operator, as [AddClient] does; ctx must be the context of an app.
func SetClient(ctx context.Context, pool *pgxpool.Pool, id string, c ClientChange) error {
	if c.Ceiling != nil {
		if k := z0.ParseKind(*c.Ceiling); k != z0.KindPerson && k != z0.KindAgent && k != z0.KindService {
			return errors.New("identity: the ceiling is person, agent or service")
		}
	}
	if c.Resource != nil {
		res := normalResource(*c.Resource)
		if !resourceURI(res) {
			return errors.New("identity: " + resourceRule)
		}
		c.Resource = &res // c is a copy: the caller's string stays
	}
	var pkce *bool
	why := ""
	if c.NoPKCE != nil {
		v := !*c.NoPKCE
		pkce = &v
		if *c.NoPKCE {
			if why = strings.TrimSpace(c.NoPKCEReason); why == "" {
				return errNoPKCEReason
			}
		}
	}
	return operate(ctx, pool, "", func(tx z0.Tx) error {
		cl, e := clientOf(tx, id)
		if e != nil {
			return e
		}
		if cl == nil || cl["source"] != sourceStatic && cl["source"] != sourceAPI {
			return notSet(c, pkce)
		}
		static, public := cl["source"] == sourceStatic, cl["token_endpoint_auth_method"] == authNone
		if actor, _ := cl["actor"].(string); actor != "" && c.Ceiling != nil && z0.ParseKind(*c.Ceiling) == z0.KindPerson {
			return errors.New("identity: a client with an actor is an agent or a service, never a person")
		}
		if pkce != nil && !*pkce && public { // turned off for a public client
			return errPublicPKCE
		}
		if c.Resource != nil && (!static || public) || pkce != nil && (!static || !*pkce && public) {
			return notSet(c, pkce)
		}
		patch := map[string]any{}
		if c.Trusted != nil {
			patch["trusted"] = *c.Trusted
		}
		if pkce != nil {
			patch["pkce_required"] = *pkce
		}
		if c.Ceiling != nil {
			patch["kind_ceiling"] = *c.Ceiling
		}
		if c.Resource != nil {
			patch["resource"] = *c.Resource
		}
		if len(patch) > 0 {
			if _, e = tx.Patch("oauth_client", fmt.Sprint(cl["id"]), patch); e != nil {
				return e
			}
		}
		return logNoPKCE(tx, id, why)
	})
}

// notSet is the refusal of SetClient for a client it cannot set: absent, dynamic, or without the secret a resource or a PKCE change needs.
func notSet(c ClientChange, pkce *bool) error {
	if c.Resource != nil {
		return fmt.Errorf("%w that has a secret (%s)", ErrNoClient, resourceRule)
	}
	if pkce != nil {
		return fmt.Errorf("%w (PKCE is changed on a static client only)", ErrNoClient)
	}
	return ErrNoClient
}
