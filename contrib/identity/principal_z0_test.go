// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// rotate presents a refresh token at /auth/token and returns the new pair, nil when it was refused.
func (r *tokRig) rotate(t *testing.T, refresh string) map[string]any {
	t.Helper()
	c, b, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+refresh)
	if c != 200 {
		return nil
	}
	return b
}

func (r *tokRig) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := r.pool.Exec(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

// The migration of the token row on a database that holds live tokens: the access and the refresh token verify and rotate as before,
// as a person's, and a key is untouched.
func TestTheTokenPrincipalMigrationKeepsLiveTokensAndKeys(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	_, tk := r.user(t, "mig@example.com")
	acc, ref := s(tk, "access_token"), s(tk, "refresh_token")
	key := s(r.mint(t, acc, mintBodyOf("agent"), 201), "key")
	revertTokenPrincipal(t, r.pool)
	for _, f := range []string{"20261203000000_identity_token_principal.sql", "20261203000001_identity_token_validate.sql", "20261203000002_identity_token_expires_index.sql"} {
		sql, err := fs.ReadFile(identity.Migrations(), f)
		if err != nil {
			t.Fatal(err)
		}
		r.exec(t, string(sql))
	}
	if p, err := r.m.Verify(ctx, acc); err != nil || p.Kind != z0.KindPerson || p.Via != "" || p.Actor == "" {
		t.Fatalf("the access token after the migration: %+v %v", p, err)
	}
	if p, err := r.m.Verify(ctx, key); err != nil || p.Kind != z0.KindAgent || p.Via == "" {
		t.Fatalf("the key after the migration: %+v %v", p, err)
	}
	next := r.rotate(t, ref)
	if next == nil {
		t.Fatal("the refresh token no longer rotates")
	}
	if p, err := r.m.Verify(ctx, s(next, "access_token")); err != nil || p.Kind != z0.KindPerson {
		t.Fatalf("the rotated access token: %+v %v", p, err)
	}
}

// A login writes the kind person and no via, client or grant; the Principal reads both from the row; a refresh passes them on (a family hung on a grant is judged again by the client and the grant: see the provider tests).
func TestAnAccessTokenIsForTheKindItsRowStores(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	_, tk := r.user(t, "kind@example.com")
	acc, ref := s(tk, "access_token"), s(tk, "refresh_token")
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE principal_kind = 'person' AND via IS NULL AND client_id IS NULL AND grant_id IS NULL`); n != 2 {
		t.Fatalf("a login wrote %d rows of a person with nothing else, want 2", n)
	}
	r.exec(t, `UPDATE identity.token SET principal_kind = 'agent', via = 'client-1'
		WHERE family = (SELECT family FROM identity.token LIMIT 1)`)
	if p, err := r.m.Verify(ctx, acc); err != nil || p.Kind != z0.KindAgent || p.Via != "client-1" {
		t.Fatalf("an agent's token: %+v %v", p, err)
	}
	next := r.rotate(t, ref)
	if next == nil {
		t.Fatal("rotation refused")
	}
	if p, err := r.m.Verify(ctx, s(next, "access_token")); err != nil || p.Kind != z0.KindAgent || p.Via != "client-1" {
		t.Fatalf("the rotated token lost who it is for: %+v %v", p, err)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE principal_kind = 'agent' AND via = 'client-1' AND client_id IS NULL AND grant_id IS NULL`); n != 4 {
		t.Errorf("%d rows carry the kind, via, client and grant, want the two of the login and the two of the rotation", n)
	}
	r.exec(t, `UPDATE identity.token SET principal_kind = 'service'`)
	if p, err := r.m.Verify(ctx, acc); err != nil || p.Kind != z0.KindService {
		t.Fatalf("a service's token: %+v %v", p, err)
	}
}

// A kind that is not person, agent or service fails closed: the token is refused as invalid, the system's word and the empty one included.
func TestAnAccessTokenOfAnUnknownKindIsRefused(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "bad@example.com")
	acc := s(tk, "access_token")
	for _, k := range []string{"system", "", "root", "Person", "person "} {
		r.exec(t, `UPDATE identity.token SET principal_kind = $1`, k)
		if _, err := r.m.Verify(context.Background(), acc); !errors.Is(err, z0.ErrInvalidToken) {
			t.Errorf("kind %q: %v, want invalid token", k, err)
		}
		if c, _, _ := r.do(t, "GET", "/notes", acc, ""); c != http.StatusUnauthorized {
			t.Errorf("kind %q: the API answers %d, want 401", k, c)
		}
	}
}

// Prune deletes expired tokens only: a live family keeps its live pair and, until they expire, its used refresh tokens (their reuse is still
// seen), and an old rotation that has expired goes although its family lives. Nothing alive is ever deleted.
func TestPruneDeletesExpiredTokensAndNothingAlive(t *testing.T) {
	t.Parallel()
	r := newTokRig(t, identity.WithReuseGrace(0))
	ctx := context.Background()
	_, tk := r.user(t, "prune@example.com")
	first := s(tk, "refresh_token")
	second := r.rotate(t, first)
	third := r.rotate(t, s(second, "refresh_token"))
	if second == nil || third == nil {
		t.Fatal("rotation refused")
	}
	if n, err := r.m.Prune(ctx); err != nil || n != 0 {
		t.Fatalf("a prune of live tokens deleted %d (%v)", n, err)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token`); n != 6 {
		t.Fatalf("%d rows, want 6", n)
	}
	// the first pair expires (its refresh token was used): it goes, and the live ones stay
	r.exec(t, `UPDATE identity.token SET expires_at = now() - interval '1 second' WHERE digest IN (SELECT digest FROM identity.token ORDER BY created_at LIMIT 2)`)
	if n, err := r.m.Prune(ctx); err != nil || n != 2 {
		t.Fatalf("pruned %d (%v), want the 2 expired rows", n, err)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token`); n != 4 {
		t.Fatalf("%d rows, want 4: the live family kept every old rotation or lost a live row", n)
	}
	if _, err := r.m.Verify(ctx, s(third, "access_token")); err != nil {
		t.Fatalf("a live access token was pruned: %v", err)
	}
	// the used refresh token that has not expired is still seen when it is presented again: the family is revoked
	if r.rotate(t, s(second, "refresh_token")) != nil {
		t.Fatal("a used refresh token rotated")
	}
	if _, err := r.m.Verify(ctx, s(third, "access_token")); err == nil {
		t.Fatal("the reuse of a rotated token did not revoke its family: the prune removed the evidence")
	}
}

// A rotation that races the prune: every rotation is answered, and no live row is ever deleted (the rows alive at the end are exactly the
// ones the rotations wrote).
func TestPruneRacingRotationsDeletesNoLiveToken(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	_, tk := r.user(t, "race@example.com")
	// dead rows to give the prune something to do all along
	r.exec(t, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at)
		SELECT sha256(g::text::bytea), gen_random_uuid(), 'access', gen_random_uuid(), (SELECT id FROM users LIMIT 1), '{}', '{}', now(), '{}', now() - interval '1 second'
		FROM generate_series(1, 300) g`)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := r.m.Prune(ctx); err != nil {
				t.Errorf("prune: %v", err)
				return
			}
		}
	}()
	cur := tk
	const rotations = 25
	for i := 0; i < rotations; i++ {
		next := r.rotate(t, s(cur, "refresh_token"))
		if next == nil {
			t.Fatalf("rotation %d was refused", i)
		}
		cur = next
	}
	close(stop)
	wg.Wait()
	if n, err := r.m.Prune(ctx); err != nil || n < 0 {
		t.Fatal(n, err)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE expires_at > now()`); n != 2*(rotations+1) {
		t.Errorf("%d live rows, want %d: a live token was deleted", n, 2*(rotations+1))
	}
	if _, err := r.m.Verify(ctx, s(cur, "access_token")); err != nil {
		t.Errorf("the newest access token: %v", err)
	}
}

// The lifetimes are settings whose defaults are the options, and a stored value wins: an override row read at the start sets the life of
// the next access token, with no option changed.
func TestTheLifetimesAreSettingsWithTheOptionsAsDefaults(t *testing.T) {
	t.Parallel()
	pool := identity.NewDB(t, nil)
	ctx := context.Background()
	for _, q := range []string{
		`CREATE TABLE overrides (id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
			created_by text, created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text, key text NOT NULL, value text NOT NULL, status text NOT NULL)`,
		`CREATE UNIQUE INDEX overrides_key_key ON overrides (key) WHERE (deleted_at IS NULL)`,
		`CREATE TABLE z0_operator_log (id uuid PRIMARY KEY, at timestamptz NOT NULL, actor text NOT NULL, kind text NOT NULL, action text NOT NULL, key text NOT NULL,
			old_digest text, new_digest text, reason text NOT NULL, request_id text)`,
		`CREATE INDEX z0_operator_log_at_idx ON z0_operator_log (at, id)`,
		`INSERT INTO overrides (id, version, created_at, updated_at, key, value, status) VALUES (gen_random_uuid(), 1, now(), now(), 'identity.token.access_ttl', '120000', 'active')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	m, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true}, identity.WithAccessTTL(10*time.Minute), identity.WithRefreshTTL(48*time.Hour, 96*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := z0.New(append(m.Resources(), Override{}), append(m.Options(), z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()), z0.WithSettingsResource("overrides"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	post := func(path, body string) (int, string) {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if c, b := post("/auth/signup", `{"email":"set@example.com","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c, b)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET email_verified_at = now()`); err != nil {
		t.Fatal(err)
	}
	if c, b := post("/auth/login", `{"email":"set@example.com","password":"correct horse battery"}`); c != 200 || !strings.Contains(b, `"expires_in":120,`) {
		t.Fatalf("the stored access life is 120 s: %d %s", c, b)
	}
	// the options still decide what no row overrides: the refresh token's idle life is 48 hours
	var idle float64
	if err := pool.QueryRow(ctx, `SELECT extract(epoch FROM expires_at - created_at) FROM identity.token WHERE kind = 'refresh'`).Scan(&idle); err != nil || idle < 47*3600 || idle > 48*3600+60 {
		t.Fatalf("the refresh life is %v s (%v), want the 48 hours of the option", idle, err)
	}
}

// Override is the resource of the settings the app stores (the shape core reads, as contrib/settings declares it).
type Override struct{ z0.Schema }

func (Override) Fields() []z0.Field {
	return []z0.Field{z0.String("key").MaxLen(100).Unique(), z0.String("value").MaxLen(100), z0.Enum("status").Values("active", "off").Default("active")}
}
