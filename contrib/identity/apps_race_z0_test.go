// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The routes of the connected applications read the caller's token again in their own transaction: a token revoked after the Verifier accepted it
// (a logout, a reset) lists nothing and ends nothing, and the answer is 401, never the rows.
func TestTheAppsRoutesReadTheCallersTokenInTheirTransaction(t *testing.T) {
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	rules := func(res string) z0.Rule {
		if res == "oauth_grant" {
			return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
		}
		return ownRules(res)
	}
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, []z0.Option{z0.WithRules(rules)}, identity.WithKeyEncryptionKey(kek))
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	ctx := context.Background()
	var gid string
	if err := r.pool.QueryRow(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, 'c1', 'notes:read', 'x', 'person') RETURNING id::text`, id).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "GET", "/auth/apps", acc, ""); c != 200 || len(out["apps"].([]any)) != 1 {
		t.Fatalf("the list: %d %v", c, out)
	}
	for name, call := range map[string][2]string{"list": {"GET", "/auth/apps"}, "end": {"DELETE", "/auth/apps/" + gid}} {
		r.hook.Store(func() { _, _ = r.pool.Exec(ctx, `UPDATE identity.token SET revoked_at = now()`) })
		c, out, _ := r.do(t, call[0], call[1], acc, "")
		r.hook.Store(func() {})
		if c != 401 {
			t.Errorf("%s with a token revoked after the Verifier: %d %v", name, c, out)
		}
		var live int
		_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, gid).Scan(&live)
		if live != 1 {
			t.Fatalf("%s: a grant was ended for a token that was revoked", name)
		}
		_, _ = r.pool.Exec(ctx, `UPDATE identity.token SET revoked_at = NULL`)
	}
}
