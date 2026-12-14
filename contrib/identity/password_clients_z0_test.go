// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// G5 F1: a change of password (the real POST /auth/password) is a credential change (Accounts.credReset): it ends the person's other sign-ins and
// their consents (the grants older than the change), and the trigger of a deleted grant revokes every token hung on it, an application's access and
// refresh tokens included. The setting identity.password_change.revoke_clients that once chose otherwise is retired.
func TestAPasswordChangeEndsTheGrantsAndSoTheApplicationsTokens(t *testing.T) {
	t.Parallel()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	r := newCfgRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, identity.WithKeyEncryptionKey(kek))
	id, tk := r.user(t, "ann@example.com")
	_, other := r.do2(t, "ann@example.com")
	ctx := context.Background()
	var gid string
	if err := r.pool.QueryRow(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor, client_id, scopes, audience, consent_kind, consent_amr, consent_auth_time)
		VALUES (gen_random_uuid(), 1, now() - interval '1 minute', now() - interval '1 minute', $1, 'app1', 'notes:read', 'x', 'person', 'pwd', now()) RETURNING id::text`, id).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"access", "refresh"} {
		if _, err := r.pool.Exec(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id, grant_id)
			VALUES (sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), $2, gen_random_uuid(), $1::uuid, '{notes:read}', '{x}', now(), '{pwd}', now() + interval '1 hour', 'person', 'app1', $3::uuid)`, id, kind, gid); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE grant_id = '`+gid+`' AND revoked_at IS NULL`); n != 2 {
		t.Fatalf("%d live tokens of the application before the change, want 2", n)
	}
	if c, _, _ := r.do(t, "POST", "/auth/password", s(tk, "access_token"), `{"current":"correct horse battery","new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change: %d", c)
	}
	eventually(t, "the grant is ended", func() bool {
		return r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`' AND deleted_at IS NULL`) == 0
	})
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE grant_id = '`+gid+`' AND revoked_at IS NULL`); n != 0 {
		t.Errorf("%d live tokens of the application after the change, want 0 (the grant ended)", n)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE actor = '`+id+`' AND client_id IS NULL AND revoked_at IS NULL AND kind IN ('access','refresh')`); n != 2 {
		t.Errorf("%d live tokens of logins, want 2 (the caller's access and refresh)", n)
	}
	if c, _, _ := r.do(t, "GET", "/sessions", other, ""); c != 401 {
		t.Errorf("the other login: %d, want 401", c)
	}
}
