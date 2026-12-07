// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestTheDocumentedUpgradeOfTheKeyKind was deleted with the digest column (Secret Digest C2): it applied 20261202000000_identity_key_kind.sql
// to a database that had identity.key_digest, a table the migration 20261220000000 drops, so the file cannot run on the shape the module
// now makes. Its claims live in TestAKeyMintedBeforeTheDigestColumnStillVerifies (the old key is read with its kind, or as unknown when it
// had none, and a key without a digest row never verifies).

// The mint asks the kind of the principal as well as the kind of the token: an access token that an app's own wrapper lowered to an
// agent makes no key.
func TestALoweredLoginMintsNoKey(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "low@example.com")
	acc := s(tk, "access_token")
	r.kind.Store(z0.KindAgent)
	r.mint(t, acc, mintBodyOf("agent"), 403)
	r.kind.Store(z0.KindPerson)
	r.mint(t, acc, mintBodyOf("agent"), 201)
}
