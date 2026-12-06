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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The operator's author in the ghost fields and in created_by and updated_by.
const (
	operatorKind  = "operator"
	operatorActor = "cli"
)

const resourceRule = "a resource is an absolute https address with no fragment, of at most 255 bytes, and only a confidential client has one"

// ErrNoClient is what [SetClient] returns for a client that is absent, deleted or not static.
var ErrNoClient = errors.New("identity: there is no static client with this id")

// ClientSpec is a client the operator registers with [AddClient]. Trusted, NoPKCE and a person Ceiling are the three values the API refuses to
// anyone: they are given here, by whoever holds the database credentials, like AddUser.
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
// digest is kept). The secret is made here: 32 random bytes. It writes through pool and records operator in every ghost field.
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
	} else if err := checkMachine(ctx, pool, s); err != nil {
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
	var digest *string
	if s.Method != authNone {
		secret = randomID(32)
		d := secretDigestP + hex.EncodeToString(digestOf(secret))
		digest = &d
	}
	why := ""
	if s.NoPKCE {
		why = s.NoPKCEReason
	}
	_, err = pkceWrite(ctx, pool, id, why, `INSERT INTO oauth_clients (id, version, created_at, updated_at, created_by, updated_by, client_id, name, redirect_uris, allowed_scopes,
		kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source, secret,
		ceiling_set_by_kind, ceiling_set_by_actor, trusted_set_by_kind, trusted_set_by_actor, pkce_set_by_kind, pkce_set_by_actor, post_logout_redirect_uris, resource, actor)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, $1, $2, $3, $4::jsonb, $5, $6, $7, $8, $9, 'static', $10, $11, $1, $11, $1, $11, $1, $12::jsonb, NULLIF($13, ''), NULLIF($14, ''))`,
		operatorActor, id, s.Name, jsonList(s.RedirectURIs), strings.Join(s.Scopes, " "), s.Ceiling, s.Method, !s.NoPKCE, s.Trusted, digest, operatorKind, jsonList(s.PostLogoutRedirectURIs), s.Resource, s.Actor)
	if err != nil {
		return "", "", err
	}
	return id, secret, nil
}

// operatorWrite runs one write of the operator at SERIALIZABLE, as every write of the module runs.
func operatorWrite(ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) (pgconn.CommandTag, error) {
	return pkceWrite(ctx, pool, "", "", sql, args...)
}

var errNoPKCEReason = errors.New("identity: turning PKCE off for a client needs a reason (--reason TEXT; a client with pkce_required false does not meet ASVS 5.0 V10.4.6 L2: use it for a conformance client only)")

var errPublicPKCE = errors.New("identity: PKCE is never turned off for a public client (auth method none): it has no secret, so the challenge is all that proves it is the one that asked (add --confidential for a client that may do without)")

// pkceWrite is operatorWrite, and with a reason it also appends one row of z0_operator_log (the client and the reason, no secret) in the
// same transaction, when the statement changed a row. The table belongs to an app with a settings resource; without it PKCE would go off
// with no trace, so the write is refused and nothing is written.
func pkceWrite(ctx context.Context, pool *pgxpool.Pool, clientID, reason, sql string, args ...any) (tag pgconn.CommandTag, err error) {
	err = (&Module{pool: pool}).serializable(ctx, false, func(tx pgx.Tx) (e error) {
		if tag, e = tx.Exec(ctx, sql, args...); e != nil || reason == "" || tag.RowsAffected() == 0 {
			return e
		}
		_, e = tx.Exec(ctx, `INSERT INTO z0_operator_log (id, at, actor, kind, action, key, reason) VALUES (gen_random_uuid(), now(), 'operator', 'system', 'identity.client.no_pkce', $1, $2)`, clientID, reason)
		var pg *pgconn.PgError
		if errors.As(e, &pg) && pg.Code == "42P01" {
			return errors.New("identity: the table z0_operator_log does not exist (the application has no settings resource): PKCE is not turned off, since it would leave no trace")
		}
		return e
	})
	return tag, err
}

// checkMachine judges a client with an actor.
func checkMachine(ctx context.Context, pool *pgxpool.Pool, s ClientSpec) error {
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
	var live bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id::text = $1 AND disabled_at IS NULL AND deleted_at IS NULL)`, s.Actor).Scan(&live); err != nil {
		return err
	}
	if !live {
		return errors.New("identity: the actor is the id of a live user")
	}
	return nil
}

// RotateClientSecret gives a confidential static client a new secret, shown this once, and keeps the one it replaces valid for overlap (by
// the database clock; 0 ends it now). At most two secrets work: a second rotation ends the older at once. Tokens already issued live on.
func RotateClientSecret(ctx context.Context, pool *pgxpool.Pool, id string, overlap time.Duration) (secret string, err error) {
	if overlap < 0 {
		return "", errors.New("identity: the overlap is not negative")
	}
	secret = randomID(32)
	// the right sides read the row as it was: secret_previous takes the secret this statement replaces
	tag, err := operatorWrite(ctx, pool, `UPDATE oauth_clients SET version = version + 1, updated_at = now(), updated_by = $1, secret = $3,
		secret_previous = CASE WHEN $4::float8 > 0 THEN secret END,
		secret_previous_until = CASE WHEN $4::float8 > 0 THEN now() + $4::float8 * interval '1 second' END
		WHERE client_id = $2 AND source = 'static' AND token_endpoint_auth_method <> 'none' AND deleted_at IS NULL`,
		operatorActor, id, secretDigestP+hex.EncodeToString(digestOf(secret)), overlap.Seconds())
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", fmt.Errorf("%w that has a secret", ErrNoClient)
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
// static client only.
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
	if c.Ceiling != nil && z0.ParseKind(*c.Ceiling) == z0.KindPerson { // actor never changes, so this read cannot be stale
		var machine bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM oauth_clients WHERE client_id = $1 AND actor IS NOT NULL)`, id).Scan(&machine); err != nil {
			return err
		}
		if machine {
			return errors.New("identity: a client with an actor is an agent or a service, never a person")
		}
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
			var public bool // the auth method of a client never changes (its Hook), so this read cannot be stale; the UPDATE below says the same
			if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM oauth_clients WHERE client_id = $1 AND token_endpoint_auth_method = 'none' AND deleted_at IS NULL)`, id).Scan(&public); err != nil {
				return err
			}
			if public {
				return errPublicPKCE
			}
		}
	}
	// a field that is nil keeps its column and its ghosts (CASE on the parameter), the others take the operator
	tag, err := pkceWrite(ctx, pool, id, why, `UPDATE oauth_clients SET version = version + 1, updated_at = now(), updated_by = $1,
		trusted = coalesce($3, trusted), pkce_required = coalesce($4, pkce_required), kind_ceiling = coalesce($5, kind_ceiling),
		trusted_set_by_kind = CASE WHEN $3::boolean IS NULL THEN trusted_set_by_kind ELSE $6 END, trusted_set_by_actor = CASE WHEN $3::boolean IS NULL THEN trusted_set_by_actor ELSE $1 END,
		pkce_set_by_kind = CASE WHEN $4::boolean IS NULL THEN pkce_set_by_kind ELSE $6 END, pkce_set_by_actor = CASE WHEN $4::boolean IS NULL THEN pkce_set_by_actor ELSE $1 END,
		ceiling_set_by_kind = CASE WHEN $5::text IS NULL THEN ceiling_set_by_kind ELSE $6 END, ceiling_set_by_actor = CASE WHEN $5::text IS NULL THEN ceiling_set_by_actor ELSE $1 END,
		resource = coalesce($7, resource)
		WHERE client_id = $2 AND source IN ('static', 'api') AND deleted_at IS NULL
		  AND ($7::text IS NULL OR source = 'static' AND token_endpoint_auth_method <> 'none')
		  AND ($4::boolean IS NULL OR source = 'static' AND ($4 OR token_endpoint_auth_method <> 'none'))`, operatorActor, id, c.Trusted, pkce, c.Ceiling, operatorKind, c.Resource)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if c.Resource != nil {
			return fmt.Errorf("%w that has a secret (%s)", ErrNoClient, resourceRule)
		}
		if pkce != nil {
			return fmt.Errorf("%w (PKCE is changed on a static client only)", ErrNoClient)
		}
		return ErrNoClient
	}
	return nil
}
