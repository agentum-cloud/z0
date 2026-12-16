// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"io/fs"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

// New refuses a database that has the function identity.session_settle but not its trigger on identity.token (G5e delta L-d3): without the
// trigger a refresh no longer raises the session's record, and a revoke leaves an ended family's record listed.
func TestNewRefusesADatabaseWithoutTheSessionSettleTrigger(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test drops a trigger and makes it again
	r := newTokRig(t)
	ctx := context.Background()
	start := func() error {
		m, err := identity.New(ctx, r.pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))
		if err == nil {
			m.Close()
		}
		return err
	}
	r.exec(t, `DROP TRIGGER token_session_settle ON identity.token`)
	if err := start(); err == nil || !strings.Contains(err.Error(), "20270103000000_identity_predicates.sql") {
		t.Fatalf("New with the function and no trigger: %v, want a refusal naming the file", err)
	}
	r.exec(t, `CREATE TRIGGER token_session_settle AFTER INSERT OR UPDATE OF revoked_at, expires_at, used_at ON identity.token FOR EACH ROW
		WHEN (NEW.client_id IS NULL AND NEW.kind IN ('access', 'refresh', 'browser')) EXECUTE FUNCTION identity.session_settle()`)
	if err := start(); err != nil {
		t.Fatalf("New with the trigger back: %v", err)
	}
}

// The upgrade of the provider's four files over the schema of the release before it, with tokens live in it: the new columns are NULL for
// the old rows, the old access token still verifies, the old refresh token still rotates, a new login works, and the unique index of live grants
// is in place, and the cache of the client metadata documents exists and is empty.
func TestTheProviderMigrationsKeepTheLiveTokensOfTheOldSchema(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test puts an older schema back
	r := newTokRig(t)
	ctx := context.Background()
	_, tk := r.user(t, "old@example.com")
	acc, ref := s(tk, "access_token"), s(tk, "refresh_token")
	// the schema as the release before the provider left it
	for _, q := range []string{`ALTER TABLE public.oauth_grants DROP CONSTRAINT oauth_grants_actor_id_fkey`, `ALTER TABLE public.oauth_grants ALTER COLUMN actor_id TYPE text`, `ALTER TABLE public.oauth_grants RENAME COLUMN actor_id TO actor`, // the actor was a text column then, with no edge: the files below name it so
		`ALTER INDEX public.oauth_grants_actor_id_client_id_audience_key RENAME TO oauth_grants_actor_client_id_audience_key`, `ALTER INDEX public.oauth_grants_actor_id_created_at_id_idx RENAME TO oauth_grants_actor_created_at_id_idx`,
		`DROP INDEX identity.token_grant`, `DROP INDEX public.oauth_grants_actor_client_id_audience_key`, `DROP TRIGGER oauth_clients_deleted ON public.oauth_clients`, `DROP TRIGGER oauth_clients_removed ON public.oauth_clients`, `DROP FUNCTION identity.client_deleted()`, `DROP TABLE identity.auth_request`, `DROP TABLE public.client_metadata`, `DROP TABLE identity.registration`,
		`ALTER TABLE identity.token DROP COLUMN redirect_uri, DROP COLUMN code_challenge, DROP COLUMN nonce`, `ALTER TABLE public.oauth_clients DROP COLUMN id_token_alg, DROP COLUMN post_logout_redirect_uris`} {
		r.exec(t, q)
	}
	if _, err := identity.New(ctx, r.pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32))); err == nil || !strings.Contains(err.Error(), "identity.Migrations()") {
		t.Fatalf("New on the old schema: %v", err)
	}
	for _, f := range []string{"20261204000000_identity_provider.sql", "20261204000001_identity_token_grant_index.sql", "20261204000002_identity_oauth_grants_index.sql", "20261205000000_identity_client_metadata.sql", "20261206000000_identity_oidc.sql", "20261207000000_identity_logout.sql", "20261215000000_identity_acr.sql",
		"20261219000000_identity_grant_per_resource_data.sql", "20261219000001_identity_oauth_grants_resource_index.sql", "20261219000002_identity_oauth_grants_resource_drop.sql", "20270102000000_identity_client_metadata_resource.sql"} {
		sql, err := fs.ReadFile(identity.Migrations(), f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if _, err := identity.New(ctx, r.pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32))); err == nil || !strings.Contains(err.Error(), "id_token_alg") {
		t.Fatalf("New with no id_token_alg column: %v", err)
	}
	r.exec(t, `ALTER TABLE public.oauth_clients ADD COLUMN id_token_alg text NULL, ADD COLUMN post_logout_redirect_uris jsonb NULL`) // what z0 migrate diff writes for the new members of OAuthClient
	edges, err := fs.ReadFile(identity.Migrations(), "20270101000003_identity_edges.sql")                                            // the actor of a grant becomes an edge (the file names the old column, as the files above)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, string(edges)); err != nil {
		t.Fatalf("the edges file: %v", err)
	}
	// the trigger function of the file 20261204000000 still ends the grants of a deleted client in SQL: no row of the application judges that
	const clientFile = "20261221000000_identity_client_deleted_tokens.sql"
	if _, err := identity.New(ctx, r.pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32))); err == nil || !strings.Contains(err.Error(), clientFile) {
		t.Fatalf("New with the trigger of a client's delete that ends grants: %v, want a refusal naming %s", err, clientFile)
	}
	sql, err := fs.ReadFile(identity.Migrations(), clientFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("%s: %v", clientFile, err)
	}
	m, err := identity.New(ctx, r.pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("New after the files: %v", err)
	}
	m.Close()
	if p, err := r.m.Verify(ctx, acc); err != nil || p.Actor == "" {
		t.Fatalf("the old access token: %+v %v", p, err)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE redirect_uri IS NOT NULL OR code_challenge IS NOT NULL OR nonce IS NOT NULL`); n != 0 {
		t.Errorf("%d old rows have a value in a new column", n)
	}
	if c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+url.QueryEscape(ref)); c != 200 || s(out, "refresh_token") == "" || s(out, "refresh_token") == ref {
		t.Errorf("the old refresh token: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/auth/login", "", `{"email":"old@example.com","password":"correct horse battery"}`); c != 200 {
		t.Errorf("a login after the upgrade: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('token_grant', 'oauth_grants_actor_id_client_id_audience_key')`); n != 2 {
		t.Errorf("%d of the two indexes", n)
	}
	if n := r.count(t, `SELECT count(*) FROM client_metadata`); n != 0 {
		t.Errorf("%d rows in the new cache", n)
	}
}
