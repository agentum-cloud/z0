// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"testing"

	"github.com/agentum-cloud/z0"
)

// The actor "cli" is the command line of contrib/identity (the rows of an app name it): a token whose sub is cli, with no prefix, yields no
// principal, and neither does a mapper that sets the actor to it; with a prefix the actor is another name and passes.
func TestNoTokenYieldsTheOperatorsActor(t *testing.T) {
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	refuse(t, v, k.sign(t, p.claims("sub", "cli")))
	v, _ = verifierOf(t, p, WithActorPrefix("idp:"))
	if got := accept(t, v, k.sign(t, p.claims("sub", "cli"))); got.Actor != "idp:cli" {
		t.Errorf("actor %q, want idp:cli", got.Actor)
	}
	set := WithClaims(func(_ map[string]any, p z0.Principal) (z0.Principal, error) { p.Actor = "cli"; return p, nil })
	v, _ = verifierOf(t, p, set)
	refuse(t, v, k.sign(t, p.claims("sub", "ann")))
}
