// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// The consent page makes and widens a grant as the person, but a person never does, through the API, whatever the rows of the app allow: the
// Hook of the grant admits the create and the patch only under the context key the consent page sets, so a direct POST, PUT or PATCH is refused
// (422 hook_refused) and the grant stays as the consent made it.
func TestAPersonCannotMakeOrWidenAGrantThroughTheAPI(t *testing.T) {
	t.Parallel()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, ownSeed(noteTable, tableOf("oauth_grant", "", allowAllRow)), identity.WithKeyEncryptionKey(kek))
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	var gid string
	if err := r.pool.QueryRow(context.Background(), `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, 'c1', 'notes:read', 'x', 'person') RETURNING id::text`, id).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "GET", "/oauth_grants/"+gid, acc, ""); c != 200 {
		t.Fatalf("every row allows, yet the person cannot read their grant: %d %v", c, out)
	}
	_, _, h := r.do(t, "GET", "/oauth_grants/"+gid, acc, "")
	body := `{"actor":"` + id + `","client_id":"c1","scopes":"notes:read notes:write","audience":"x","consent_kind":"person"}`
	for name, call := range map[string][3]string{
		"a create of a grant of another client": {"POST", "/oauth_grants", `{"actor":"` + id + `","client_id":"c2","scopes":"notes:read","audience":"x","consent_kind":"person"}`},
		"a patch that widens the scopes":        {"PATCH", "/oauth_grants/" + gid, `{"scopes":"notes:read notes:write"}`},
		"a put that widens the scopes":          {"PUT", "/oauth_grants/" + gid, body},
		"a patch that raises the kind":          {"PATCH", "/oauth_grants/" + gid, `{"consent_kind":"agent"}`},
	} {
		c, out, _ := r.do(t, call[0], call[1], acc, call[2], "If-Match", h.Get("ETag"))
		if c != 422 || s(out, "code") != "hook_refused" {
			t.Errorf("%s: %d %v, want 422 hook_refused", name, c, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM oauth_grants WHERE actor = '`+id+`' AND revoked_at IS NULL AND deleted_at IS NULL AND version = 1 AND scopes = 'notes:read' AND consent_kind = 'person'`); n != 1 {
		t.Errorf("the grant after the refused writes: %d rows as the consent made it, want 1", n)
	}
	if n := r.count(t, `SELECT count(*) FROM oauth_grants WHERE actor = '`+id+`'`); n != 1 {
		t.Errorf("%d grants of the person, want the 1 of the consent", n)
	}
}
