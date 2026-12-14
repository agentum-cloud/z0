// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"io/fs"
	"net/url"
	"strings"
	"testing"
)

// Rows stored before resources were normalised, with an upper-case scheme or host, match nothing; the migration writes them as
// normalResource does, and the same refresh token and resource server work again.
func TestTheResourceMigrationNormalisesStoredRows_Spec_RFC3986_6_2_2_1(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c, a := newClient(t, pool, nil), rs(t, pool, rsA)
	out := issued(t, m, c, "ann@example.com", "resource", rsA, "scope", "notes:read offline_access")

	// as the old release stored it
	const old = "HTTPS://A.RS.Example/api"
	exec(t, pool, `UPDATE oauth_clients SET resource = $1 WHERE client_id = $2`, old, a.id)
	exec(t, pool, `UPDATE oauth_grants SET audience = replace(audience, $1, $2)`, rsA, old)
	exec(t, pool, `UPDATE identity.token SET audience = array_replace(audience, $1, $2)`, rsA, old)
	if ok, err := m.issuable(ctx, pool, rsA); ok || err != nil {
		t.Fatalf("the old row is issuable before the migration: %v %v", ok, err)
	}
	// every shape, in one grant's list: the SQL and normalResource agree
	shapes := []string{"HTTPS://A.B:8443/P?Q=R", "https://A.B", "https://A.B?X", "https://K.Example/K", "URN:X", "HTTPS://H/://Z"}
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		SELECT gen_random_uuid(), 1, now(), now(), actor_id, 'shapes', scopes, $1, consent_kind FROM oauth_grants LIMIT 1`, strings.Join(shapes, " "))

	sql, err := fs.ReadFile(Migrations(), "20261211000000_identity_resource_case.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // it may run again
		exec(t, pool, string(sql))
	}

	var got string
	if err := pool.QueryRow(ctx, `SELECT audience FROM oauth_grants WHERE client_id = 'shapes'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := make([]string, len(shapes))
	for i, s := range shapes {
		want[i] = normalResource(s)
	}
	if got != strings.Join(want, " ") {
		t.Errorf("the migration: %q, normalResource: %q", got, strings.Join(want, " "))
	}
	st, again, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}, "resource": {rsA}})
	if st != 200 {
		t.Fatalf("a token after the migration: %d %v", st, again)
	}
	for _, token := range []string{s2(out["access_token"]), s2(again["access_token"])} {
		if r := about(t, m, a, token); r["active"] != true || r["aud"] != rsA {
			t.Errorf("the resource server after the migration: %v", r)
		}
	}
}
