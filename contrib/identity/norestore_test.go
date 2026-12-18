// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// No resource of the module has a restore (RT102 A2, adversary M1): a revoked credential, an ended session or consent, a deleted user,
// client, secret or invitation, a signing key stays deleted. It is core's mark (NoRestore, or Immutable), never a Hook or a row, so the
// catalogue has no restore operation and no scope `<plural>:restore` for any of them; the delete stays where the module had one. The cache of the
// client metadata documents is no credential and is left out: an evicted row comes back by the module's own restore (W6-IL 2b), which its handler
// alone makes (metadataOnly, TestTheCatalogueHoldsTheModulesWritesOfTheCacheAndTheyAreClaimed).
// Law: Reference.deleted_stays_deleted
func TestNoResourceOfTheModuleIsRestored(t *testing.T) {
	t.Parallel()
	m := &Module{cfg: Config{Issuer: "https://idp.example.com"}}
	if !m.provider() {
		t.Fatal("the module is not a provider: the test would miss the provider's resources")
	}
	mine := []string{"user", "session", "api_key", "invitation", "login_identity", "signing_key", "oauth_client", "oauth_client_secret", "oauth_grant"}
	ops, err := z0.Operations(m.Resources())
	if err != nil {
		t.Fatal(err)
	}
	deletes := map[string]bool{}
	for _, o := range ops {
		if !slices.Contains(mine, o.Resource) {
			continue
		}
		if o.Op == z0.OpRestore {
			t.Errorf("%s has a restore: %s", o.Resource, o.Scope)
		}
		if o.Op == z0.OpDelete {
			deletes[o.Resource] = true
		}
	}
	for _, r := range []string{"user", "session", "api_key", "invitation", "oauth_client", "oauth_client_secret", "oauth_grant"} {
		if !deletes[r] {
			t.Errorf("%s lost its delete", r)
		}
	}
	scopes, err := z0.Scopes(m.Resources())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scopes {
		plural, op, _ := strings.Cut(s, ":")
		if op == "restore" && slices.ContainsFunc(mine, func(n string) bool { return strings.HasPrefix(plural, n) }) {
			t.Errorf("the scope %s names a restore", s)
		}
	}
}
