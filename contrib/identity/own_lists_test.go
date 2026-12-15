// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// getGate is a grantAsker that answers no to the get of one grant and yes to all else.
type getGate struct{ hide string }

func (g getGate) MayManage(_ context.Context, _ z0.Principal, op z0.Op, grant map[string]any) (bool, error) {
	return op != z0.OpGet || grant["id"] != g.hide, nil
}

// RT91 test 3: for every grant the consent writes, the client that oauth_client_id names has the grant's client_id. GM3 and RT91 test 5: the page shows the
// name exactly when the get of the client is allowed, GM1: it lists the person's own grants and only those whose get is allowed.
func TestTheConsentSetsTheEdgeAndThePageListsByTheGetOfEachGrantAndClient(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.name = "Zebra Tool" })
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
	if n := countWhere(t, pool, "oauth_grants g JOIN oauth_clients c ON c.id = g.oauth_client_id", "c.client_id = g.client_id AND g.actor_id = $1", uid); n != 2 {
		t.Errorf("%d grants whose edge names their client, want 2", n)
	}
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind, oauth_client_id)
		VALUES ('00000000-0000-4000-8000-0000000000b0', 1, now(), now(), $1, $2, 'notes:read', 'https://bob.example/api', 'person', (SELECT id FROM oauth_clients WHERE client_id = $2))`, bob, c.id)
	allowed := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "oauth_client" {
			return nil
		}
		return allowed(ctx, req, p)
	}
	page := a.do("GET", "/account", nil).Body.String()
	if !strings.Contains(page, "Zebra Tool") || !strings.Contains(page, apiRes) || !strings.Contains(page, mcp) || strings.Contains(page, "00000000-0000-4000-8000-0000000000b0") {
		t.Errorf("the page of the person with a get row for the client:\n%s", page)
	}
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "oauth_client" {
			return z0.ErrForbidden
		}
		return allowed(ctx, req, p)
	}
	if page = a.do("GET", "/account", nil).Body.String(); strings.Contains(page, "Zebra Tool") || !strings.Contains(page, apiRes) {
		t.Errorf("the page with no get row for the client shows its name or loses the grant:\n%s", page)
	}
	var hidden string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE actor_id = $1 AND audience = $2`, uid, mcp).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	m.grantsBy(getGate{hide: hidden})
	if page = a.do("GET", "/account", nil).Body.String(); strings.Contains(page, hidden) || !strings.Contains(page, apiRes) {
		t.Errorf("a grant whose get is refused is listed, or the allowed one is not:\n%s", page)
	}
	if w := a.do("GET", "/account", nil); w.Code != http.StatusOK {
		t.Errorf("the page: %d", w.Code)
	}
	// GM3: a deleted client shows no name (the get of the name is without deleted records), and the name is read by the engine's get, never a SQL join.
	m.allowed = allowed
	m.grantsBy(getGate{})
	allowed = m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "oauth_client" {
			return nil
		}
		return allowed(ctx, req, p)
	}
	exec(t, pool, `UPDATE oauth_clients SET deleted_at = now() WHERE client_id = $1`, c.id)
	if page = a.do("GET", "/account", nil).Body.String(); strings.Contains(page, "Zebra Tool") || !strings.Contains(page, apiRes) {
		t.Errorf("a deleted client shows its name, or its grant is lost:\n%s", page)
	}
	if strings.Contains(grantsSQL, "oauth_clients") {
		t.Error("grantsOf joins oauth_clients in SQL: the name comes from the engine's get")
	}
}

// 18.2d-2 L1: a grant at or below the person's cut (credentials_changed_at, here) is dead though the hourly prune has not deleted it yet: the page
// does not list it, and lists the grant given after the cut.
func TestThePageListsNoGrantAtOrBelowTheCut(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	a := browse(t, m)
	if code, w := a.code(c, "ann@example.com", chal); code == "" { // the grant above the cut
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	const cut = "https://cut.example/api"
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now() - interval '1 hour', now() - interval '1 minute', $1, $2, 'notes:read', $3, 'person')`, uid, c.id, cut)
	exec(t, pool, `UPDATE users SET credentials_changed_at = (SELECT updated_at FROM oauth_grants WHERE audience = $1) WHERE id = $2`, cut, uid) // the cut at the grant
	if page := a.do("GET", "/account", nil).Body.String(); strings.Contains(page, cut) || !strings.Contains(page, apiRes) {
		t.Errorf("the page lists the grant at the cut, or not the grant after it:\n%s", page)
	}
}

// H1 (VERDICT-18.36), with the real question and the module's own rows (testdata/tables.json: identity-reads-clients is a row of the handler, no row lets a
// person get a client): the person's get of the client is asked without the mark of the module's handler, so the page has no name, and the client id shows (M1).
func TestThePageHasNoClientNameWhenOnlyTheHandlerMayGetIt(t *testing.T) {
	t.Parallel()
	tables, err := os.ReadFile("testdata/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	m, pool, _ := pm(t)
	m.allowed = z0.Allowed
	servedWith(m, z0.WithSeed(tables)) // first: a seed is taken by the first app over the database, and signed starts one
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.name = "Zebra Tool" })
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("no consent under the shipped rows: %d %s", w.Code, w.Body)
	}
	if n := countWhere(t, pool, "oauth_grants", "oauth_client_id IS NOT NULL"); n != 1 { // else the test would pass for want of an edge
		t.Fatalf("%d grants with an edge, want 1", n)
	}
	if page := a.do("GET", "/account", nil).Body.String(); strings.Contains(page, "Zebra Tool") || !strings.Contains(page, c.id) {
		t.Errorf("the page names the client a person may not get, or shows no client id:\n%s", page)
	}
}

// The grants' pattern (own-grants-end-by-identity): the page's end of a browser session is a delete of the handler identity for the person, so a row of
// `session` for $request.handler = identity and $request.kind = person admits it, and a table with no such row (here the deny row) refuses it. The real
// question, an assembled app.
func TestAHandlerRowOfSessionLetsAPersonEndTheirBrowserSession(t *testing.T) {
	t.Parallel()
	m, pool, through, first, _ := reuseApp(t, endRows(`{"key":"identity-ends","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`))
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	ag := loggedIn(t, m, through, first, "ann@example.com")
	fam := browserFamilies(t, m, ann)[0]
	if code := endOf(ag, fam); code != 200 || countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", fam) != 0 {
		t.Errorf("a row of the handler did not let the person end their session: %d", code)
	}
}
