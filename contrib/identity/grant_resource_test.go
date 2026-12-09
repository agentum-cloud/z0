// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// scripted is the consent double that answers from a list (the last answer repeats) and keeps what it was asked and when.
type scripted struct {
	*asker
	mu    sync.Mutex
	say   []bool
	asked []askedOf
}

type askedOf struct {
	user, client, scopes, aud string
	at                        time.Time
}

func (s *scripted) MayConsent(_ context.Context, bs bsession, c client, scopes, aud []string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, askedOf{bs.actor, c.id, strings.Join(scopes, " "), strings.Join(aud, " "), at})
	return s.say[min(len(s.asked), len(s.say))-1], nil
}

func (s *scripted) questions() []askedOf {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]askedOf(nil), s.asked...)
}

// browse is an agent that goes through the assembled app.
func browse(t *testing.T, m *Module) *agent {
	a := newAgent(t, m)
	a.through = served(m)
	return a
}

// grants are the live grants as "<client> <audience> <scopes>", by the client and the audience.
func grants(t *testing.T, pool *pgxpool.Pool, actor string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT client_id || ' ' || audience || ' ' || scopes FROM oauth_grants WHERE actor = $1 AND revoked_at IS NULL AND deleted_at IS NULL ORDER BY client_id, audience`, actor)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// The review's repro (P1): (notes:read, the API) and (notes:write, /mcp) consented; (notes:write, the API) is no pair the user gave, so it is
// asked, and what it makes is a grant of its own resource. The token has the scope for the API only.
func TestConsentScopeStaysWithItsResource(t *testing.T) {
	t.Parallel()
	// the two ways round: a lookup of the grant of the pair that takes the first row it finds (the API's, by the order of the index) is
	// right in one and wrong in the other
	t.Run("read for the API, write for /mcp, write asked for the API", func(t *testing.T) {
		t.Parallel()
		scopeStaysWithItsResource(t, "notes:read", "notes:write", false)
	})
	t.Run("write for the API, read for /mcp, write asked for /mcp", func(t *testing.T) {
		t.Parallel()
		scopeStaysWithItsResource(t, "notes:write", "notes:read", true)
	})
}

// scopeStaysWithItsResource consents to apiScope for the API and mcpScope for /mcp, then asks notes:write for /mcp (askMCP) or the API.
func scopeStaysWithItsResource(t *testing.T, apiScope, mcpScope string, askMCP bool) {
	m, pool, ask := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := browse(t, m)
	v, chal := pkce()
	mcp := m.cfg.Resource + "/mcp"
	for i, step := range [][]string{{"scope", apiScope}, {"scope", mcpScope, "resource", mcp}} {
		if code, w := a.code(c, "ann@example.com", chal, step...); code == "" {
			t.Fatalf("step %d: no code: %d %v", i+1, w.Code, w.Header())
		}
	}
	target, extra := apiRes, []string{"scope", "notes:write"}
	if askMCP {
		target, extra = mcp, append(extra, "resource", mcp)
	}
	asked := ask.n.Load()
	w := a.do("GET", authz(c, chal, extra...), nil)
	if !strings.HasPrefix(w.Header().Get("Location"), "/consent") {
		t.Fatalf("step 3 got no consent page, but %d %s: a scope of another resource covered it", w.Code, w.Header().Get("Location"))
	}
	if n := countWhere(t, pool, "identity.token", "kind = 'code' AND actor = $1::uuid", uid); n != 2 {
		t.Errorf("%d codes before the approval, want the 2 of steps 1 and 2", n)
	}
	w = a.consent(reqID(w), "approve")
	back, _ := url.Parse(w.Header().Get("Location"))
	st, out, _ := a.token(exchange(back.Query().Get("code"), v, c))
	if st != 200 || ask.n.Load() != asked+1 {
		t.Fatalf("after the approval: %d %v, %d questions more", st, out, ask.n.Load()-asked)
	}
	p, err := m.Verify(context.Background(), out["access_token"].(string))
	if err != nil || strings.Join(p.Scopes, " ") != "notes:write" || strings.Join(p.Audience, " ") != target {
		t.Errorf("the token: %+v %v, want notes:write for %s only", p, err, target)
	}
	want := []string{c.id + " " + apiRes + " " + apiScope, c.id + " " + mcp + " " + mcpScope} // the consented pairs, and write added where it was asked
	if askMCP {
		want[1] = c.id + " " + mcp + " notes:read notes:write"
	} else {
		want[0] = c.id + " " + apiRes + " notes:read notes:write"
	}
	if got := grants(t, pool, uid); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the grants:\n%q\nwant\n%q", got, want)
	}
}

// A row of another person, or of another client, never covers a request: two users and two clients on one resource.
func TestARowOfAnotherActorOrClientNeverCovers(t *testing.T) {
	t.Parallel()
	m, pool, ask := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	signed(t, m, "bob@example.com", goodPassword, true)
	one, two := newClient(t, pool, nil), newClient(t, pool, nil)
	_, chal := pkce()
	if code, w := browse(t, m).code(one, "ann@example.com", chal); code == "" {
		t.Fatalf("ann for one: %d %v", w.Code, w.Header())
	}
	for name, tc := range map[string]struct {
		mail    string
		c       cfx
		covered bool
	}{
		"the same person and client": {"ann@example.com", one, true},
		"another person":             {"bob@example.com", one, false},
		"another client":             {"ann@example.com", two, false},
	} {
		before := ask.n.Load()
		code, w := browse(t, m).code(tc.c, tc.mail, chal)
		if code == "" {
			t.Fatalf("%s: no code: %d %v", name, w.Code, w.Header())
		}
		if asked := ask.n.Load() - before; (asked == 0) != tc.covered {
			t.Errorf("%s: %d questions, the row of ann for one covers it: %v", name, asked, tc.covered)
		}
	}
}

// The consent question is put inside every run of the transaction that writes the grant: a run that failed with 40001 is run again from the
// start, and the second run asks again, so a table that refuses by then writes nothing.
func TestConsentAskedOnEveryRun(t *testing.T) {
	t.Parallel()
	m, pool, base := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	s := &scripted{asker: base, say: []bool{true, false}}
	m.consent = s
	c := newClient(t, pool, nil)
	exec(t, pool, `CREATE SEQUENCE force_40001`)
	exec(t, pool, `CREATE FUNCTION force_40001() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF nextval('force_40001') = 1 THEN RAISE EXCEPTION 'forced' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`)
	exec(t, pool, `CREATE TRIGGER force_40001 BEFORE INSERT ON oauth_grants FOR EACH ROW EXECUTE FUNCTION force_40001()`)
	_, chal := pkce()
	code, w := browse(t, m).code(c, "ann@example.com", chal)
	qs := s.questions()
	if code != "" || w.Code != http.StatusForbidden || len(qs) != 2 {
		t.Fatalf("code %q, %d, %d questions, want no code, 403 and 2 questions", code, w.Code, len(qs))
	}
	if qs[0].at.IsZero() || qs[1].at.IsZero() || qs[1].at.Before(qs[0].at) {
		t.Errorf("the instants of the two runs: %v, %v", qs[0].at, qs[1].at)
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Errorf("the refusing run wrote %q", got)
	}
}

// The question is put with the record the statement writes: the scopes consented before for the resource and the new ones, so a row that
// refuses the union refuses the second consent although each part alone is allowed (the rows of oauth_grant, through the real engine).
func TestConsentAskedWithTheMergedRecord(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	m.consent = allowedConsent{}
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	signed(t, m, "bob@example.com", goodPassword, true)
	rows := []string{
		`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`,
		`{"key":"no-both","when":{"field":"scopes","eq":"notes:read notes:write"},"then":{"effect":"deny"}}`,
	}
	h := servedWithRows(t, m, "oauth_grant", rows...)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	ask := func(mail string, scope string) (string, *agent) {
		a := newAgent(t, m)
		a.through = h
		code, w := a.code(c, mail, chal, "scope", scope)
		if code == "" && w.Code != http.StatusForbidden {
			t.Fatalf("%s %s: %d %s", mail, scope, w.Code, w.Header().Get("Location"))
		}
		return code, a
	}
	if code, _ := ask("ann@example.com", "notes:read"); code == "" {
		t.Fatal("notes:read alone was refused")
	}
	if code, _ := ask("bob@example.com", "notes:write"); code == "" {
		t.Fatal("notes:write alone was refused")
	}
	if code, _ := ask("ann@example.com", "notes:write"); code != "" {
		t.Error("notes:write was allowed on top of notes:read: the question was not about the union")
	}
	if got := grants(t, pool, ann); len(got) != 1 || got[0] != c.id+" "+apiRes+" notes:read" {
		t.Errorf("the grants of ann: %q", got)
	}
}

// servedWithRows is served(m) with the table of resource res in force, made of rows.
func servedWithRows(t *testing.T, m *Module, res string, rows ...string) http.Handler {
	t.Helper()
	seed := `[{"name":"` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
	if m.provider() && res != "signing_key" { // the module's own rows of the signing keys: the start of a provider's app refuses without them
		seed += "," + keysEntry(moduleKeysActions)
	}
	seed += "]"
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	app, err := z0.New(m.Resources(), append(m.Options(), z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"),
		z0.WithDecisionTables(nil, "notes:read", "notes:write"), z0.WithSeed([]byte(seed)))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "example.com" {
			r.Host = "localhost"
		}
		app.ServeHTTP(w, r)
	})
}

// One live grant for a person, a client and a resource: the index refuses a second, lets a revoked one stand beside it, and lets another
// resource have its own.
func TestGrantPerResourceIndex(t *testing.T) {
	t.Parallel()
	_, pool, _ := pm(t)
	ctx := context.Background()
	put := func(actor, client, aud string, revoked bool) error {
		_, err := pool.Exec(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor, client_id, scopes, audience, consent_kind, revoked_at)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'notes:read', $3, 'person', CASE WHEN $4 THEN now() END)`, actor, client, aud, revoked)
		return err
	}
	if err := put("a", "c", "r1", false); err != nil {
		t.Fatal(err)
	}
	err := put("a", "c", "r1", false)
	if pe, ok := err.(*pgconn.PgError); !ok || pe.Code != "23505" {
		t.Errorf("a second live row of one (person, client, resource): %v, want 23505", err)
	}
	for name, args := range map[string][]any{
		"another resource": {"a", "c", "r2", false}, "another client": {"a", "d", "r1", false}, "another person": {"b", "c", "r1", false},
		"a revoked row": {"a", "c", "r1", true}, "two revoked rows": {"a", "c", "r1", true},
	} {
		if err := put(args[0].(string), args[1].(string), args[2].(string), args[3].(bool)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The migration: a grant of one resource stays live, a grant of several is revoked with every token hung on it (the trigger of the
// grant), and the unique index of the pair is replaced by the one of the resource.
func TestGrantMigrationSplitsNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	ctx := context.Background()
	// the schema as it was: the one live grant of a pair
	exec(t, pool, `DROP INDEX oauth_grants_actor_client_id_audience_key`)
	exec(t, pool, `CREATE UNIQUE INDEX oauth_grants_one_live ON oauth_grants (actor, client_id) WHERE revoked_at IS NULL AND deleted_at IS NULL`)
	var one, many string
	for aud, id := range map[string]*string{"https://a.example": &one, "https://a.example https://a.example/mcp": &many} {
		if err := pool.QueryRow(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor, client_id, scopes, audience, consent_kind)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'notes:read', $3, 'person') RETURNING id::text`, uid, "c-"+aud[len(aud)-3:], aud).Scan(id); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id, grant_id)
			VALUES (sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), 'access', gen_random_uuid(), $1::uuid, '{}', '{}', now(), '{pwd}', now() + interval '1 hour', 'person', 'x', $2::uuid)`, uid, *id)
	}
	for _, f := range []string{"20261219000000_identity_grant_per_resource_data.sql", "20261219000001_identity_oauth_grants_resource_index.sql", "20261219000002_identity_oauth_grants_resource_drop.sql"} {
		b, err := os.ReadFile("migrations/" + f)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, pool, string(b))
	}
	live := func(id string) (n int) {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	tokens := func(id string) (n int) {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM identity.token WHERE grant_id = $1::uuid AND revoked_at IS NULL`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if live(one) != 1 || tokens(one) != 1 {
		t.Errorf("the grant of one resource: live %d, tokens %d, want both kept", live(one), tokens(one))
	}
	if live(many) != 0 || tokens(many) != 0 {
		t.Errorf("the grant of two resources: live %d, tokens %d, want both ended", live(many), tokens(many))
	}
	var idx int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_index WHERE indexrelid IN (to_regclass('oauth_grants_one_live'), to_regclass('oauth_grants_actor_client_id_audience_key')) AND indisvalid`).Scan(&idx); err != nil || idx != 1 {
		t.Errorf("%d of the two indexes are there, want only the new one (%v)", idx, err)
	}
}

// RevokeGrant ends the grants of the person for the client, every resource's, with their tokens; another client's stays.
func TestRevokeGrantEndsEveryResource(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c, other := newClient(t, pool, nil), newClient(t, pool, nil)
	_, chal := pkce()
	mcp := m.cfg.Resource + "/mcp"
	a := browse(t, m)
	for _, tc := range []struct {
		c   cfx
		res string
	}{{c, ""}, {c, mcp}, {other, ""}} {
		extra := []string{"scope", "notes:read"}
		if tc.res != "" {
			extra = append(extra, "resource", tc.res)
		}
		if code, w := a.code(tc.c, "ann@example.com", chal, extra...); code == "" {
			t.Fatalf("no code: %d %v", w.Code, w.Header())
		}
	}
	if n := len(grants(t, pool, uid)); n != 3 {
		t.Fatalf("%d grants, want 3", n)
	}
	if found, err := m.RevokeGrant(appCtx(m), uid, c.id); !found || err != nil {
		t.Fatalf("RevokeGrant: %v %v", found, err)
	}
	if got := grants(t, pool, uid); len(got) != 1 || !strings.HasPrefix(got[0], other.id+" ") {
		t.Errorf("after the revoke: %q, want the other client's grant alone", got)
	}
	if n := countWhere(t, pool, "identity.token", "kind = 'code' AND client_id = $1 AND revoked_at IS NULL", c.id); n != 0 {
		t.Errorf("%d live codes of the revoked client", n)
	}
}

// A grant id seen before another consent of the same resource is still the grant: the row is the one of the key, so ending the old id
// ends the scopes of both consents with every token.
func TestUnconsentOfAnOlderGrantIdRevokesTheKeysRow(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	a := browse(t, m)
	if code, w := a.code(c, "ann@example.com", chal, "scope", "notes:read"); code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	seen := appsOfActor(t, m, uid)
	if len(seen) != 1 {
		t.Fatalf("%d apps", len(seen))
	}
	if code, w := a.code(c, "ann@example.com", chal, "scope", "notes:write"); code == "" {
		t.Fatalf("no second code: %d %v", w.Code, w.Header())
	}
	if now := appsOfActor(t, m, uid); len(now) != 1 || now[0].ID != seen[0].ID || strings.Join(now[0].Scopes, " ") != "notes:read notes:write" {
		t.Fatalf("the grant after the second consent: %+v, before %+v", now, seen)
	}
	if found, err := personWithdraw(appCtx(m), m, uid, "", seen[0].ID); !found || err != nil {
		t.Fatalf("withdraw of the older id: %v %v", found, err)
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Errorf("the row of the key lives: %q", got)
	}
	if n := countWhere(t, pool, "identity.token", "kind = 'code' AND revoked_at IS NULL"); n != 0 {
		t.Errorf("%d codes of the grant live", n)
	}
}

func appsOfActor(t *testing.T, m *Module, actor string) (out []app) {
	t.Helper()
	if err := m.serializable(context.Background(), true, func(tx pgx.Tx) (e error) { out, e = appsOf(context.Background(), tx, actor); return e }); err != nil {
		t.Fatal(err)
	}
	return out
}

// GET /apps and the account page list one row for each grant, which has the resource it is for.
func TestAppsOneRowPerResource(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	a := browse(t, m)
	mcp := m.cfg.Resource + "/mcp"
	for _, res := range []string{"", mcp} {
		extra := []string{"scope", "notes:read"}
		if res != "" {
			extra = append(extra, "resource", res)
		}
		if code, w := a.code(c, "ann@example.com", chal, extra...); code == "" {
			t.Fatalf("no code: %d %v", w.Code, w.Header())
		}
	}
	apps := appsOfActor(t, m, uid)
	if len(apps) != 2 || apps[0].Resource == apps[1].Resource {
		t.Fatalf("the apps: %+v, want two rows of two resources", apps)
	}
	b, _ := json.Marshal(apps[0])
	if !strings.Contains(string(b), `"resource":"`+apps[0].Resource+`"`) {
		t.Errorf("the JSON of a row has no resource: %s", b)
	}
	if page := a.do("GET", "/account", nil).Body.String(); !strings.Contains(page, apiRes) || !strings.Contains(page, mcp) {
		t.Errorf("the account page does not show both resources:\n%s", page)
	}
}
