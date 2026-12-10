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
// which puts the module in the context, and nothing else: a write with no key in the context, one that is not the module's own (Internal false), and
// one of another handler are each refused as with the provider off.
func TestAHandListedSigningKeyServesOnlyTheModulesOwnDo(t *testing.T) {
	t.Parallel()
	m, _, _ := pm(t)
	hook := SigningKey{}.Hook()
	plain, own := appCtx(m), m.signing(appCtx(m))
	row, err := m.newRow("RS256", "active")
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]any{"alg": "RS256", "status": "active", "kid": row.kid, "public_jwk": row.jwk, "private_enc": row.sealed, "not_before": "n"}
	req := func(op z0.Op, move string, internal bool, handler string) z0.Request {
		return z0.Request{Resource: "signing_key", Op: op, Action: move, Internal: internal, Handler: handler, Old: old}
	}

	// The module's own Do: the Hook seals the key again (the module's rewrap), through a key listed by hand.
	rec := maps.Clone(old)
	if err := hook(own, req(z0.OpPatch, "rewrap", true, moduleName), rec); err != nil || rec["private_enc"] == old["private_enc"] {
		t.Fatalf("the module's own write through a hand-listed key: %v, sealed again: %v", err, rec["private_enc"] != old["private_enc"])
	}
	// an empty patch is no rewrap, even the module's own: the action is
	if err := hook(own, req(z0.OpPatch, "", true, moduleName), maps.Clone(old)); err == nil {
		t.Error("an empty patch of the module sealed the key again")
	}

	for name, c := range map[string]struct {
		internal bool
		handler  string
		keyed    bool
	}{
		"no key in the context":    {internal: true, handler: moduleName},
		"the key, not an own Do":   {internal: false, handler: moduleName, keyed: true},
		"the key, another handler": {internal: true, handler: "another_module", keyed: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := plain
			if c.keyed {
				ctx = own
			}
			err := hook(ctx, req(z0.OpPatch, "rotate", c.internal, c.handler), maps.Clone(old))
			if !errors.Is(err, errNoProvider) {
				t.Fatalf("got %v, want the provider is off", err)
			}
		})
	}
}
