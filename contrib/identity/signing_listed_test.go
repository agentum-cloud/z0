// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"maps"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A SigningKey listed by hand (the declaration `ddl` and `migrate` need before the module can start) holds no module. It serves the module's own Do,
// which puts the module in the context, and nothing else: a write with no key in the context, // one of another handler are each refused as with the provider off.
func TestAHandListedSigningKeyServesOnlyTheModulesOwnDo(t *testing.T) {
	t.Parallel()
	m, _, _ := pm(t)
	hook := SigningKey{}.Hook()
	plain, own := appCtx(m), m.signing(appCtx(m))
	row, err := m.newRow("RS256", "active")
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]any{"alg": "RS256", "status": "active", "kid": row.kid, "public_jwk": row.jwk, "private_enc": row.private, "not_before": "n"}
	req := func(op z0.Op, move string, handler string) z0.Request {
		return z0.Request{Resource: "signing_key", Op: op, Action: move, Handler: handler, Old: old}
	}

	// The module's own Do: a key listed by hand serves the module the context carries.
	if got := (SigningKey{}).module(own, req(z0.OpPatch, "rotate", handlerName)); got != m {
		t.Fatalf("the module's own write through a hand-listed key serves %v", got)
	}
	// an empty patch is refused, even the module's own: a key changes by its life alone
	if err := hook(own, req(z0.OpPatch, "", handlerName), maps.Clone(old)); err == nil {
		t.Error("an empty patch of the module was taken")
	}

	for name, c := range map[string]struct {
		handler string
		keyed   bool
	}{
		"no key in the context":    {handler: handlerName},
		"the key, another handler": {handler: "another_module", keyed: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := plain
			if c.keyed {
				ctx = own
			}
			err := hook(ctx, req(z0.OpPatch, "rotate", c.handler), maps.Clone(old))
			if !errors.Is(err, errNoProvider) {
				t.Fatalf("got %v, want the provider is off", err)
			}
		})
	}
}
