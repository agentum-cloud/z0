// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The operator's author in the ghost fields and in created_by and updated_by.
const (
	operatorKind  = "operator"
	operatorActor = "cli"
)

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
	NoPKCE                 bool     // a conformance client that does not send a challenge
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
	if k := z0.ParseKind(s.Ceiling); k != z0.KindPerson && k != z0.KindAgent && k != z0.KindService {
		return "", "", errors.New("identity: the ceiling is person, agent or service")
	}
	if s.Method != authNone && s.Method != authBasic && s.Method != authPost {
		return "", "", errors.New("identity: the auth method is none, client_secret_basic or client_secret_post")
	}
	redirects := make([]any, len(s.RedirectURIs))
	for i, r := range s.RedirectURIs {
		redirects[i] = r
	}
	if err := checkRedirects(redirects); err != nil {
		return "", "", err
	}
	postLogout := make([]any, len(s.PostLogoutRedirectURIs))
	for i, r := range s.PostLogoutRedirectURIs {
		postLogout[i] = r
	}
	if err := checkPostLogout(postLogout, s.Method == authNone); err != nil {
		return "", "", err
	}
	if id, err = randomID(24); err != nil {
		return "", "", err
	}
	var digest *string
	if s.Method != authNone {
		if secret, err = randomID(32); err != nil {
			return "", "", err
		}
		d := secretDigestP + hex.EncodeToString(digestOf(secret))
		digest = &d
	}
	rj, _ := json.Marshal(s.RedirectURIs)
	_, err = pool.Exec(ctx, `INSERT INTO oauth_clients (id, version, created_at, updated_at, created_by, updated_by, client_id, name, redirect_uris, allowed_scopes,
		kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source, secret,
		ceiling_set_by_kind, ceiling_set_by_actor, trusted_set_by_kind, trusted_set_by_actor, pkce_set_by_kind, pkce_set_by_actor, post_logout_redirect_uris)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, $1, $2, $3, $4::jsonb, $5, $6, $7, $8, $9, 'static', $10, $11, $1, $11, $1, $11, $1, $12::jsonb)`,
		operatorActor, id, s.Name, string(rj), strings.Join(s.Scopes, " "), s.Ceiling, s.Method, !s.NoPKCE, s.Trusted, digest, operatorKind, jsonList(s.PostLogoutRedirectURIs))
	if err != nil {
		return "", "", err
	}
	return id, secret, nil
}

// ClientChange is what [SetClient] changes: a nil field is left alone.
type ClientChange struct {
	Trusted *bool
	NoPKCE  *bool
	Ceiling *string
}

// SetClient sets trusted, pkce_required or the ceiling of a client of the operator (static) or one made through the API (api) as the operator, and
// records operator as who set each. A client that is dynamic never carries these values, so it is not found here.
func SetClient(ctx context.Context, pool *pgxpool.Pool, id string, c ClientChange) error {
	if c.Ceiling != nil {
		if k := z0.ParseKind(*c.Ceiling); k != z0.KindPerson && k != z0.KindAgent && k != z0.KindService {
			return errors.New("identity: the ceiling is person, agent or service")
		}
	}
	var pkce *bool
	if c.NoPKCE != nil {
		v := !*c.NoPKCE
		pkce = &v
	}
	// a field that is nil keeps its column and its ghosts (CASE on the parameter), the others take the operator
	tag, err := pool.Exec(ctx, `UPDATE oauth_clients SET version = version + 1, updated_at = now(), updated_by = $1,
		trusted = coalesce($3, trusted), pkce_required = coalesce($4, pkce_required), kind_ceiling = coalesce($5, kind_ceiling),
		trusted_set_by_kind = CASE WHEN $3::boolean IS NULL THEN trusted_set_by_kind ELSE $6 END, trusted_set_by_actor = CASE WHEN $3::boolean IS NULL THEN trusted_set_by_actor ELSE $1 END,
		pkce_set_by_kind = CASE WHEN $4::boolean IS NULL THEN pkce_set_by_kind ELSE $6 END, pkce_set_by_actor = CASE WHEN $4::boolean IS NULL THEN pkce_set_by_actor ELSE $1 END,
		ceiling_set_by_kind = CASE WHEN $5::text IS NULL THEN ceiling_set_by_kind ELSE $6 END, ceiling_set_by_actor = CASE WHEN $5::text IS NULL THEN ceiling_set_by_actor ELSE $1 END
		WHERE client_id = $2 AND source IN ('static', 'api') AND deleted_at IS NULL`, operatorActor, id, c.Trusted, pkce, c.Ceiling, operatorKind)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoClient
	}
	return nil
}
