// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// claims are what a rule may read of how and when the person of the browser session signed in, named and typed as [Module.Verify] sets them
// on an access token, and the token kind session: the module knows the request is the person's own browser (they signed in at its page), so a row on
// $actor.direct matches them there.
func (bs bsession) claims() map[string]any {
	return map[string]any{"amr": bs.amr, "auth_time": bs.authTime.Unix(), "token_kind": "session"}
}

// consentAsker is the ONE question the provider puts to the policy engine about a consent: may the user of this browser session, with the
// kind of that session, give this client these scopes and this audience? Who may is a row of the policy, never Go. The module has no
// answer of its own: [allowedConsent] asks the engine, which is closed when no rule names the grants.
type consentAsker interface {
	// MayConsent asks for the grant of ONE resource (audience) with the scopes the statement writes for it, at the instant at, the
	// transaction's now(), the one the row is stamped with.
	MayConsent(ctx context.Context, bs bsession, c client, scopes, audience []string, at time.Time) (bool, error)
	// MayManage is the question about the person's own grants (the connected applications): may who list them (op list, no grant) or end this one
	// (op delete, the grant as stored)? The same rows, of oauth_grant.
	MayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error)
}

// allowedConsent is the asker of the module: it puts the question to the rules of the application with [z0.Allowed]. The question is the
// create of a grant by the user of the browser session, with the kind of that session lowered to the client's ceiling (what a token of the
// grant can never exceed), and the record a grant would be: the user, the client, the scopes and the audience. The rows of the policy say
// who may (the rows of oauth_grant); an application with no rule for the grants is closed, so a provider with no policy gives no grant. It must be
// asked from the goroutine of the request, whose context is the application's.
type allowedConsent struct{}

func (allowedConsent) MayConsent(ctx context.Context, bs bsession, c client, scopes, audience []string, at time.Time) (bool, error) {
	kind := z0.NarrowKind(bs.kind, z0.ParseKind(c.ceiling))
	who := z0.Principal{Actor: bs.actor, Kind: kind, Claims: bs.claims()}
	rec := map[string]any{"actor": bs.actor, "client_id": c.id, "scopes": strings.Join(scopes, " "), "audience": strings.Join(audience, " "), "consent_kind": string(kind)}
	switch err := z0.Allowed(ctx, z0.Request{Resource: "oauth_grant", Op: z0.OpCreate, New: rec, At: at}, who); {
	case err == nil:
		return true, nil
	case errors.Is(err, z0.ErrForbidden):
		return false, nil
	default:
		return false, err
	}
}

func (allowedConsent) MayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error) {
	switch err := z0.Allowed(ctx, z0.Request{Resource: "oauth_grant", Op: op, Old: grant}, who); {
	case err == nil:
		return true, nil
	case errors.Is(err, z0.ErrForbidden):
		return false, nil
	default:
		slog.Warn("identity: the question about a person's grants failed, so the answer is no", "error", err)
		return false, err
	}
}

var errNotAllowed = errors.New("identity: the policy does not let this session give this consent")

// mayConsent is the question with the closed reading: a refusal and an error both answer no.
func (m *Module) mayConsent(ctx context.Context, bs bsession, c client, scopes, aud []string, at time.Time) bool {
	ok, err := m.consent.MayConsent(ctx, bs, c, scopes, aud, at)
	if err != nil {
		slog.Warn("identity: the consent question failed, so the answer is no", "error", err)
		return false
	}
	return ok
}
