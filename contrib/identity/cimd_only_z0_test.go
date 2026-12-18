// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// Law: ModuleWrite.only_write_by_handler (round table 99 (b)). The module's handler claims the create and the erase of a cache row (z0.Handler.Only), so
// a table that admits every action admits neither: the erase of an evicted row is 403 and the row stays as the record of the last accepted document,
// a create is 403, and the eviction (the delete) is the rows', which allow it.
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
	if c, out, _ := r.do(t, "DELETE", "/client_metadata/"+id, acc, "", "If-Match", `"1"`); c != http.StatusNoContent && c != http.StatusOK {
		t.Fatalf("the eviction under allow-all: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/client_metadata/"+id+"/erase", acc, "", "If-Match", `"2"`); c != http.StatusForbidden {
		t.Errorf("the erase of an evicted row under allow-all: %d %v, want 403", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM client_metadata WHERE id = '`+id+`' AND deleted_at IS NOT NULL`); n != 1 {
		t.Errorf("%d rows of the evicted document, want it kept", n)
	}
	body := `{"url":"https://meta.example.com/other.json","name":"x","redirect_uris":[],"post_logout_redirect_uris":[],"scopes":"","fetched_at":"2026-12-18T00:00:00Z","expires_at":"2026-12-18T00:00:00Z","stale_until":"2026-12-18T00:00:00Z"}`
	if c, out, _ := r.do(t, "POST", "/client_metadata", acc, body); c != http.StatusForbidden {
		t.Errorf("a create under allow-all: %d %v, want 403", c, out)
	}
}
