// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// The consent page makes and widens a grant as the person, but a person never does, through the API, whatever the rows of the app allow: each
// member of a grant is Immutable, so a PUT or a PATCH of any of them is 400 immutable, and the create and the widen are the handler's alone
// (z0.Handler.Only: 403 to the person's own request under allow-all). The grant stays as the consent made it.
func TestPatchOfAGrantMemberIsImmutable(t *testing.T) {
	t.Parallel()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, ownSeed(noteTable, tableOf("oauth_grant", "", allowAllRow)), identity.WithKeyEncryptionKey(kek))
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	var gid string
	if err := r.pool.QueryRow(context.Background(), `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, 'c1', 'notes:read', 'x', 'person') RETURNING id::text`, id).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "GET", "/oauth_grants/"+gid, acc, ""); c != 200 {
		t.Fatalf("every row allows, yet the person cannot read their grant: %d %v", c, out)
	}
	_, _, h := r.do(t, "GET", "/oauth_grants/"+gid, acc, "")
	body := `{"actor_id":"` + id + `","client_id":"c1","scopes":"notes:read notes:write","audience":"x","consent_kind":"person"}`
	for name, call := range map[string][4]string{
		"a create of a grant of another client": {"POST", "/oauth_grants", `{"actor_id":"` + id + `","client_id":"c2","scopes":"notes:read","audience":"x","consent_kind":"person"}`, "403"},
		"the widen of the route":                {"POST", "/oauth_grants/" + gid + "/widen", `{"scopes":"notes:read notes:write","consent_kind":"person"}`, "403"},
		"a put that widens the scopes":          {"PUT", "/oauth_grants/" + gid, body, "400"},
		"a patch of actor":                      {"PATCH", "/oauth_grants/" + gid, `{"actor_id":"00000000-0000-4000-8000-0000000000b0"}`, "400"},
		"a patch of client_id":                  {"PATCH", "/oauth_grants/" + gid, `{"client_id":"c2"}`, "400"},
		"a patch of scopes":                     {"PATCH", "/oauth_grants/" + gid, `{"scopes":"notes:read notes:write"}`, "400"},
		"a patch of audience":                   {"PATCH", "/oauth_grants/" + gid, `{"audience":"y"}`, "400"},
		"a patch of consent_kind":               {"PATCH", "/oauth_grants/" + gid, `{"consent_kind":"agent"}`, "400"},
		"a patch of revoked_at":                 {"PATCH", "/oauth_grants/" + gid, `{"revoked_at":"2001-01-01T00:00:00Z"}`, "400"},
		"a patch of consent_amr":                {"PATCH", "/oauth_grants/" + gid, `{"consent_amr":"mfa otp pwd"}`, "400"},
		"a patch of consent_auth_time":          {"PATCH", "/oauth_grants/" + gid, `{"consent_auth_time":"2001-01-01T00:00:00Z"}`, "400"},
		"a create that sets the login":          {"POST", "/oauth_grants", `{"actor_id":"` + id + `","client_id":"c2","scopes":"notes:read","audience":"x","consent_kind":"person","consent_amr":"mfa otp pwd","consent_auth_time":"2026-12-10T00:00:00Z"}`, "403"},
		"a widen that sets the login":           {"POST", "/oauth_grants/" + gid + "/widen", `{"scopes":"notes:read notes:write","consent_kind":"person","consent_amr":"mfa otp pwd","consent_auth_time":"2026-12-10T00:00:00Z"}`, "403"},
	} {
		c, out, _ := r.do(t, call[0], call[1], acc, call[2], "If-Match", h.Get("ETag"))
		if want := map[string]string{"403": "forbidden", "400": "immutable"}[call[3]]; fmt.Sprint(c) != call[3] || !says(out, want) {
			t.Errorf("%s: %d %v, want %s %s", name, c, out, call[3], want)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM oauth_grants WHERE actor_id = '`+id+`' AND revoked_at IS NULL AND deleted_at IS NULL AND version = 1 AND scopes = 'notes:read' AND consent_kind = 'person'`); n != 1 {
		t.Errorf("the grant after the refused writes: %d rows as the consent made it, want 1", n)
	}
	if n := r.count(t, `SELECT count(*) FROM oauth_grants WHERE actor_id = '`+id+`'`); n != 1 {
		t.Errorf("%d grants of the person, want the 1 of the consent", n)
	}
}
