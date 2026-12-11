// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// ClientSpec is a static client the deploy declares with [WithClients]: the module makes it as itself at the start when no client has its ID
// (the rows of the app admit the module's create). Trusted, NoPKCE and a person Ceiling are what the rows of a registrant never admit.
type ClientSpec struct {
	// ID is the client_id: the deploy chooses it, so a restart finds the client it made (required by WithClients).
	ID string
	// Secret is the client's secret, from the app's own configuration (at least 32 characters; required for a method other than none): the
	// module stores its sha256 digest only.
	Secret       string
	Name         string
	RedirectURIs []string
	// PostLogoutRedirectURIs are where a logout the client asked for may return to (RP-Initiated Logout): none is fine.
	PostLogoutRedirectURIs []string
	Scopes                 []string // the scopes a token of the client may carry
	Ceiling                string   // person, agent or service; empty is agent
	Method                 string   // none, client_secret_basic or client_secret_post; empty is none
	Trusted                bool     // skips the consent page, never the consent question
	NoPKCE                 bool     // a conformance client that does not send a challenge: it needs NoPKCEReason (ASVS 5.0 V10.4.6 L2 does not allow it)
	NoPKCEReason           string   // why PKCE is off: required
	Resource               string   // the https address of the resource server the client is (it needs a secret), "" for none
	// Actor is the id of the user a machine acts as: the client then signs in as itself (client_credentials). It needs a secret, an agent or
	// service ceiling, no redirect address and neither openid nor offline_access among its scopes. It never changes.
	Actor string
}

const resourceRule = "a resource is an absolute https address with no fragment, of at most 255 bytes, and only a confidential client has one"

var errNoPKCEReason = errors.New("identity: turning PKCE off for a client needs a reason (a client with pkce_required false does not meet ASVS 5.0 V10.4.6 L2: use it for a conformance client only)")

var errPublicPKCE = errors.New("identity: PKCE is never turned off for a public client (auth method none): it has no secret, so the challenge is all that proves it is the one that asked")

var errActorNotLive = errors.New("identity: the actor is the id of a live user")

// clientRecord judges a spec and makes the record of its client: the id, and for a client that authenticates its secret (the app's, or 32 random
// bytes, returned this once: createClient keeps its digest in the row of oauth_client_secret).
func clientRecord(s ClientSpec) (id, secret string, rec map[string]any, err error) {
	if s.Ceiling == "" {
		s.Ceiling = "agent"
	}
	if s.Method == "" {
		s.Method = authNone
	}
	if s.Name == "" || len(s.Name) > 100 {
		return "", "", nil, errors.New("identity: a client needs a name of at most 100 characters, plain text")
	}
	if s.NoPKCE && strings.TrimSpace(s.NoPKCEReason) == "" {
		return "", "", nil, errNoPKCEReason
	}
	if k := z0.ParseKind(s.Ceiling); k != z0.KindPerson && k != z0.KindAgent && k != z0.KindService {
		return "", "", nil, errors.New("identity: the ceiling is person, agent or service")
	}
	if s.Method != authNone && s.Method != authBasic && s.Method != authPost {
		return "", "", nil, errors.New("identity: the auth method is none, client_secret_basic or client_secret_post")
	}
	if s.NoPKCE && s.Method == authNone {
		return "", "", nil, errPublicPKCE
	}
	s.Resource = normalResource(s.Resource)
	if s.Resource != "" && (s.Method == authNone || !resourceURI(s.Resource)) {
		return "", "", nil, errors.New("identity: " + resourceRule)
	}
	redirects := make([]any, len(s.RedirectURIs))
	for i, r := range s.RedirectURIs {
		redirects[i] = r
	}
	if s.Actor == "" { // a machine's redirects, ceiling, method and scopes are judged by the Hook of the client
		if err := checkRedirects(redirects); err != nil {
			return "", "", nil, err
		}
	}
	postLogout := make([]any, len(s.PostLogoutRedirectURIs))
	for i, r := range s.PostLogoutRedirectURIs {
		postLogout[i] = r
	}
	if err := checkPostLogout(postLogout, s.Method == authNone); err != nil {
		return "", "", nil, err
	}
	if id = s.ID; id == "" {
		id = randomID(24)
	}
	rec = map[string]any{
		"client_id": id, "name": s.Name, "redirect_uris": redirects, "allowed_scopes": strings.Join(s.Scopes, " "), "kind_ceiling": s.Ceiling,
		"token_endpoint_auth_method": s.Method, "pkce_required": !s.NoPKCE, "trusted": s.Trusted, "source": sourceStatic, "post_logout_redirect_uris": postLogout,
	}
	if s.Method != authNone {
		if secret = s.Secret; secret == "" {
			secret = randomID(32)
		}
	}
	if s.Resource != "" {
		rec["resource"] = s.Resource
	}
	if s.Actor != "" {
		rec["actor"] = s.Actor
	}
	return id, secret, rec, nil
}

// createClient writes the record clientRecord made, in the Do of the module (the Hook admits the values only the module gives under its own
// write), and for a client that authenticates the row of its secret. The actor of a machine is a live user, read in the transaction that writes
// the client.
func createClient(tx z0.Tx, rec map[string]any, secret string) error {
	if actor, _ := rec["actor"].(string); actor != "" {
		var live bool
		if e := tx.SQL().QueryRow(tx.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id::text = $1 AND disabled_at IS NULL AND deleted_at IS NULL)`, actor).Scan(&live); e != nil {
			return e
		}
		if !live {
			return errActorNotLive
		}
	}
	made, e := tx.Create("oauth_client", rec)
	if e != nil || secret == "" {
		return e
	}
	// The secret the DEPLOY gives (WithClients) is written by SQL, the row and its digest together, in the same transaction: core draws the
	// value of a Digest field and shows it to a signed-in person only, and the start has none, so no write of the engine can hand it one. The
	// deploy owns this secret; the rows of the app say who makes or regenerates one through the API.
	_, e = tx.SQL().Exec(tx.Context(), `INSERT INTO oauth_client_secrets (id, version, created_at, updated_at, client, secret) VALUES (gen_random_uuid(), 1, now(), now(), $1, $2)`, made["id"], z0.DigestOf(secret))
	return e
}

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

// WithClients declares the static clients of the deploy (a provider's): at the start the module makes, as itself, each one that no live client
// has the ID of (the rows of the app must admit its create, a Need of the module), with the secret the app gives. A client that exists is left as
// it is: the module never changes or deletes it.
func WithClients(specs ...ClientSpec) Option {
	return func(o *options) { o.clients = append(o.clients, specs...) }
}

// checkSpec judges a declared client before the module starts: an ID, a secret of its own for a method that authenticates, and what clientRecord checks.
func checkSpec(s ClientSpec) error {
	switch {
	case s.ID == "" || len(s.ID) > 64:
		return errors.New("identity: WithClients: a client needs an ID of at most 64 characters, so a restart finds the client it made")
	case s.Method != "" && s.Method != authNone && len(s.Secret) < 32:
		return fmt.Errorf("identity: WithClients: the client %s needs a secret of at least 32 characters from the app's own configuration", s.ID)
	case (s.Method == "" || s.Method == authNone) && s.Secret != "":
		return fmt.Errorf("identity: WithClients: the client %s is public and has no secret", s.ID)
	}
	_, _, _, err := clientRecord(s)
	return err
}

// ensureClients is the part of the start that makes the declared clients that are absent.
func (m *Module) ensureClients(ctx context.Context) error {
	for _, s := range m.opt.clients {
		_, secret, rec, err := clientRecord(s)
		if err != nil {
			return err
		}
		err = z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error {
			var found bool
			if e := tx.SQL().QueryRow(tx.Context(), `SELECT EXISTS (SELECT 1 FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL)`, s.ID).Scan(&found); e != nil || found {
				return e
			}
			return createClient(tx, rec, secret)
		}, z0.RetryFor(startupBudget))
		if err != nil {
			return fmt.Errorf("identity: the client %s: %w", s.ID, err)
		}
	}
	return nil
}
