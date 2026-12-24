// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "errors"

// claims are what a rule may read of how and when the person of the browser session signed in, named and typed as [Identity.Verify] sets them
// on an access token, and the token kind session: the module knows the request is the person's own browser (they signed in at its page), so a row on
// $request.token matches them in a question put to [z0.Allowed]. A write never carries them: z0.As, z0.AsHandler and z0.AsHandlerFor drop the three
// (only a verifier sets them), so what a write must remember of the login (a consent: its amr and its time) is a field the handler writes
// ([Identity.writeGrant]: consent_amr, consent_auth_time).
func (bs bsession) claims() map[string]any {
	return map[string]any{"amr": bs.amr, "auth_time": bs.authTime.Unix(), "token_kind": tokenKindSession}
}

// The consent itself has no question of its own: the create or widen of the grant is the handler's alone (z0.Handler.Only), made for the
// person, and its row is the question ([Identity.writeGrant]); the person's own list and end of grants is [Identity.mayManage].
var errNotAllowed = errors.New("identity: the policy does not let this session give this consent")
