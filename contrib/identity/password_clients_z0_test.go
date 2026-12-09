// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// A change of password ends the person's other sign-ins and keeps the tokens of the applications they consented to; with
// identity.password_change.revoke_clients on it ends those too (their grants stay either way).
func TestAPasswordChangeEndsTheTokensOfApplicationsOnlyWhenTheSettingSays(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		kek := make([]byte, 32)
		_, _ = rand.Read(kek)
		r := newCfgRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, identity.WithKeyEncryptionKey(kek))
		r.m.SetRevokeClients(on)
		id, tk := r.user(t, "ann@example.com")
		_, other := r.do2(t, "ann@example.com")
		for _, kind := range []string{"access", "refresh"} {
			if _, err := r.pool.Exec(context.Background(), `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id)
				VALUES (sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), $2, gen_random_uuid(), $1::uuid, '{notes:read}', '{x}', now(), '{pwd}', now() + interval '1 hour', 'person', 'app1')`, id, kind); err != nil {
				t.Fatal(err)
			}
		}
		if c, _, _ := r.do(t, "POST", "/auth/password", s(tk, "access_token"), `{"current":"correct horse battery","new":"a brand new password"}`); c != 204 {
			t.Fatalf("revoke_clients=%v: the change: %d", on, c)
		}
		var clients, logins int
		_ = r.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE client_id IS NOT NULL), count(*) FILTER (WHERE client_id IS NULL) FROM identity.token WHERE actor = $1::uuid AND revoked_at IS NULL AND kind IN ('access','refresh')`, id).Scan(&clients, &logins)
		if want := map[bool]int{false: 2, true: 0}[on]; clients != want {
			t.Errorf("revoke_clients=%v: %d live tokens of applications, want %d", on, clients, want)
		}
		if logins != 2 { // the caller's pair only: the other login ended
			t.Errorf("revoke_clients=%v: %d live tokens of logins, want 2 (the caller's access and refresh)", on, logins)
		}
		if c, _, _ := r.do(t, "GET", "/auth/sessions", other, ""); c != 401 {
			t.Errorf("revoke_clients=%v: the other login: %d", on, c)
		}
	}
}
