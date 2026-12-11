// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"log/slog"

	"github.com/agentum-cloud/z0"
)

// claims are what a rule may read of how and when the person of the browser session signed in, named and typed as [Module.Verify] sets them
// on an access token, and the token kind session: the module knows the request is the person's own browser (they signed in at its page), so a row on
// $request.token matches them in a question put to [z0.Allowed]. A write never carries them: z0.As, z0.AsHandler and z0.AsHandlerFor drop the three
// (only a verifier sets them), so what a write must remember of the login (a consent: its amr and its time) is a field the handler writes
// ([Module.writeGrant]: consent_amr, consent_auth_time).
func (bs bsession) claims() map[string]any {
	return map[string]any{"amr": bs.amr, "auth_time": bs.authTime.Unix(), "token_kind": "session"}
}

// consentAsker is the question the provider puts to the policy engine about a person's own grants. The consent itself has no question of its
// own: the create or widen of the grant is the handler's alone (z0.Handler.Only), made for the person, and its row is the question
// ([Module.writeGrant]).
type consentAsker interface {
	// MayManage is the question about the person's own grants (the connected applications): may who list them (op list, no grant) or end this one
	// (op delete, the grant as stored)? The same rows, of oauth_grant.
	MayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error)
}

// allowedConsent is the asker of the module: it puts the question to the rules of the application with [z0.Allowed]. An application with no
// rule for the grants is closed. It must be asked from the goroutine of the request, whose context is the application's.
type allowedConsent struct{}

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
