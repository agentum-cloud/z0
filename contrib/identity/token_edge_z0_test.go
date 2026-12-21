// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// Token is an app's own embedding of the module's Token: the same table.
type Token struct{ identity.Token }

// 19.6 L2: the refusal of an edge to a session exempts the module's token by the resource's name, not by its Go type, so an app that embeds Token (its
// edge to the session is the one session_settle reads) starts.
func TestAnAppsOwnTokenIsNoEdgeToSession(t *testing.T) {
	t.Parallel()
	if _, err := identity.SQL([]z0.Interface{Token{}}); err != nil {
		t.Fatalf("an app's embedding of Token, resource %q, is refused: %v", z0.ResourceName(Token{}), err)
	}
}
