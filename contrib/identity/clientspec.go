// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// clientSpec is a static client the module makes as itself (phase 3 of 18.2d-2: identity.WithClients, at the start). Trusted, NoPKCE and a
// person Ceiling are the three values the API refuses to anyone.
type clientSpec struct {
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

// clientRecord judges a spec and makes the record of its client: the id, and for a client that authenticates its secret (32 random bytes, kept as
// a digest in the record, returned this once).
func clientRecord(s clientSpec) (id, secret string, rec map[string]any, err error) {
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
	if s.Actor == "" {
		if err := checkRedirects(redirects); err != nil {
			return "", "", nil, err
		}
	} else if err := checkMachine(s); err != nil {
		return "", "", nil, err
	}
	postLogout := make([]any, len(s.PostLogoutRedirectURIs))
	for i, r := range s.PostLogoutRedirectURIs {
		postLogout[i] = r
	}
	if err := checkPostLogout(postLogout, s.Method == authNone); err != nil {
		return "", "", nil, err
	}
	id = randomID(24)
	rec = map[string]any{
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
	return id, secret, rec, nil
}

// createClient writes the record clientRecord made, in the Do of the module (the Hook admits the values only the module gives under its own
// write). The actor of a machine is a live user, read in the transaction that writes the client.
func createClient(tx z0.Tx, rec map[string]any) error {
	if actor, _ := rec["actor"].(string); actor != "" {
		var live bool
		if e := tx.SQL().QueryRow(tx.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id::text = $1 AND disabled_at IS NULL AND deleted_at IS NULL)`, actor).Scan(&live); e != nil {
			return e
		}
		if !live {
			return errActorNotLive
		}
	}
	_, e := tx.Create("oauth_client", rec)
	return e
}

// checkMachine judges a client with an actor, before any read.
func checkMachine(s clientSpec) error {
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
