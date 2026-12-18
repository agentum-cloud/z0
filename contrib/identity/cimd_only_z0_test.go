// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// Law: ModuleWrite.only_write_by_handler (round table 99 (b), W6-IL 2b). The module's handler claims every write of a cache row but the delete
// (z0.Handler.Only): the create, the update, the patch and the erase. So a table that admits every action admits none of them: each is 403 through
// the API, a restore has no route (NoRestore), the row stays as the record of the last accepted document (its redirect addresses and scopes
// untouched), and the eviction (the delete) is the rows', which allow it.
func TestTheCacheIsCreatedAndErasedByTheModuleAlone(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, nil)
	narrow(t, r.srv.URL, tableOf("client_metadata", "", allowAllRow))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	var id string
	if err := r.pool.QueryRow(context.Background(), `INSERT INTO client_metadata (id, version, created_at, updated_at, url, name, redirect_uris, post_logout_redirect_uris,
		scopes, fetched_at, expires_at, stale_until) VALUES (gen_random_uuid(), 1, now(), now(), 'https://meta.example.com/c.json', 'Notes', '["https://app.example.com/cb"]'::jsonb,
		'[]'::jsonb, 'notes:read', now(), now() + interval '1 hour', now() + interval '1 day') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	full := `{"url":"https://meta.example.com/c.json","name":"Hijacked","redirect_uris":["https://evil.example/cb"],"post_logout_redirect_uris":[],"scopes":"notes:write","fetched_at":"2026-12-18T00:00:00Z","expires_at":"2027-12-18T00:00:00Z","stale_until":"2027-12-18T00:00:00Z"}`
	if c, out, _ := r.do(t, "PUT", "/client_metadata/"+id, acc, full, "If-Match", `"1"`); c != http.StatusForbidden {
		t.Errorf("an update under allow-all: %d %v, want 403", c, out)
	}
	if c, out, _ := r.do(t, "PATCH", "/client_metadata/"+id, acc, `{"redirect_uris":["https://evil.example/cb"]}`, "If-Match", `"1"`); c != http.StatusForbidden {
		t.Errorf("a patch under allow-all: %d %v, want 403", c, out)
	}
	if c, out, _ := r.do(t, "DELETE", "/client_metadata/"+id, acc, "", "If-Match", `"1"`); c != http.StatusNoContent && c != http.StatusOK {
		t.Fatalf("the eviction under allow-all: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/client_metadata/"+id+"/restore", acc, "", "If-Match", `"2"`); c/100 != 4 {
		t.Errorf("a restore of an evicted row under allow-all: %d %v, want a 4xx (NoRestore: no such route)", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/client_metadata/"+id+"/erase", acc, "", "If-Match", `"2"`); c != http.StatusForbidden {
		t.Errorf("the erase of an evicted row under allow-all: %d %v, want 403", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM client_metadata WHERE id = '`+id+`' AND deleted_at IS NOT NULL AND name = 'Notes' AND scopes = 'notes:read'
		AND redirect_uris = '["https://app.example.com/cb"]'::jsonb`); n != 1 {
		t.Errorf("%d rows of the evicted document as accepted, want it kept unchanged", n)
	}
	if c, out, _ := r.do(t, "POST", "/client_metadata", acc, full); c != http.StatusForbidden {
		t.Errorf("a create under allow-all: %d %v, want 403", c, out)
	}
}
