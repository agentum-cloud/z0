// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"
)

// appGrant makes a grant of the user id, a minute old, with an access and a refresh token of the application hung on it, and
// returns the grant's id.
func appGrant(t *testing.T, r *tokRig, id string) string {
	t.Helper()
	ctx := context.Background()
	var gid string
	if err := r.pool.QueryRow(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind, consent_amr, consent_auth_time)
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
	return gid
}

// G5 F1: a change of password (the real POST /auth/password) is a credential change (Accounts.credReset): it ends the person's other sign-ins and
// their consents (the grants older than the change), and the tokens hung on a deleted grant end with it, an application's access and
// refresh tokens included. The setting identity.password_change.revoke_clients that once chose otherwise is retired.
func TestAPasswordChangeEndsTheGrantsAndSoTheApplicationsTokens(t *testing.T) {
	t.Parallel()
	r := providerRig(t)
	id, tk := r.user(t, "ann@example.com")
	_, other := r.do2(t, "ann@example.com")
	gid := appGrant(t, r, id)
	// an application's token on no grant (a client_credentials token whose actor is the person), of a client with no grant of the person: no grant
	// delete ends it (grant_ended ends the grant-less tokens of the grant's own client only), revokeClientTokens does
	if _, err := r.pool.Exec(context.Background(), `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id)
		VALUES (sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), 'access', gen_random_uuid(), $1::uuid, '{notes:read}', '{x}', now(), '{}', now() + interval '1 hour', 'person', 'app2')`, id); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := r.do(t, "POST", "/auth/password", s(tk, "access_token"), `{"current":"correct horse battery","new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE actor = '`+id+`' AND client_id = 'app2' AND grant_id IS NULL AND revoked_at IS NULL`); n != 0 {
		t.Errorf("%d live application tokens on no grant after the change, want 0 (revokeClientTokens)", n)
	}
	if n := r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`' AND deleted_at IS NULL`); n != 0 {
		t.Errorf("%d live grants at the answer of the change, want 0 (RT99 a: the cut's own transaction deletes it)", n)
	}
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
