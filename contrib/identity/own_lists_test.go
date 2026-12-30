// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// getGate is a grantAsker that answers no to the get of one grant and yes to all else.
type getGate struct{ hide string }

func (g getGate) MayManage(_ context.Context, _ z0.Principal, op z0.Op, grant map[string]any) (bool, error) {
	return op != z0.OpGet || grant["id"] != g.hide, nil
}

// For every grant the consent writes, the client that oauth_client_id names has the grant's client_id. The page shows the
// name exactly when the get of the client is allowed; it lists the person's own grants and only those whose get is allowed.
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
	m.alsoIn() // the page asks through its read-only transaction
	page := a.do("GET", "/account", nil).Body.String()
	if !strings.Contains(page, "Zebra Tool") || !strings.Contains(page, apiRes) || !strings.Contains(page, mcp) || strings.Contains(page, "00000000-0000-4000-8000-0000000000b0") {
		t.Errorf("the page of the person with a get row for the client:\n%s", page)
	}
	exec(t, pool, `UPDATE oauth_clients SET source='api',created_kind='person',created_by=$1 WHERE client_id=$2`, uid, c.id)
	if page = a.do("GET", "/account", nil).Body.String(); !strings.Contains(page, "nobody has checked who made it") {
		t.Error("no warning beside the name of a client made by a non-owner")
	}
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "oauth_client" && len(req.RequireFields) == 1 && req.RequireFields[0] == "name" {
			return nil
		}
		return allowed(ctx, req, p)
	}
	m.alsoIn()
	if page := a.do("GET", "/account", nil).Body.String(); !strings.Contains(page, "Zebra Tool") || !strings.Contains(page, "nobody has checked who made it") {
		t.Error("a client with its name visible and source hidden needs a warning")
	}
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "oauth_client" {
			return z0.ErrForbidden
		}
		return allowed(ctx, req, p)
	}
	m.alsoIn()
	if page = a.do("GET", "/account", nil).Body.String(); strings.Contains(page, "Zebra Tool") || !strings.Contains(page, "You cannot view setup instructions") || !strings.Contains(page, apiRes) {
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
	// a deleted client shows no name (the get of the name is without deleted records), and the name is read by a statement of its own after the question about the get (never a SQL join with the grants: the page is read-only, and the engine's Tx.Get needs a Do).
	m.allowed = allowed
	m.grantsBy(getGate{})
	allowed = m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "oauth_client" {
			return nil
		}
		return allowed(ctx, req, p)
	}
	m.alsoIn()
	exec(t, pool, `UPDATE oauth_clients SET deleted_at = now() WHERE client_id = $1`, c.id)
	if page = a.do("GET", "/account", nil).Body.String(); strings.Contains(page, "Zebra Tool") || !strings.Contains(page, apiRes) {
		t.Errorf("a deleted client shows its name, or its grant is lost:\n%s", page)
	}
	if strings.Contains(grantsSQL, "oauth_clients") {
		t.Error("grantsOf joins oauth_clients in SQL: the name comes from its own read, after the get question")
	}
}

// A cut deletes the person's grants in its own transaction, so the page (the live grants, with no reading of the cut) lists no
// grant of before it, and lists the grant given after it.
func TestThePageListsNoGrantAtOrBelowTheCut(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	const cut = "https://cut.example/api"
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now() - interval '1 hour', now() - interval '1 minute', $1, $2, 'notes:read', $3, 'person')`, uid, c.id, cut)
	resetOf(t, m, uid) // the stamp and its deletes
	if n := countWhere(t, pool, "oauth_grants", "audience = $1 AND deleted_at IS NULL", cut); n != 0 {
		t.Fatalf("%d grants of before the cut live", n)
	}
	_, chal := pkce()
	a := browse(t, m)
	if code, w := a.code(c, "ann@example.com", chal); code == "" { // the grant after the cut
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	if page := a.do("GET", "/account", nil).Body.String(); strings.Contains(page, cut) || !strings.Contains(page, apiRes) {
		t.Errorf("the page lists the grant at the cut, or not the grant after it:\n%s", page)
	}
}

// With the real question and the module's own rows (testdata/tables.json: identity-reads-clients is a row of the handler, no row lets a
// person get a client): the person's get of the client is asked without the mark of the module's handler, so the page has no name, and the client id shows.
func TestThePageHasNoClientNameWhenOnlyTheHandlerMayGetIt(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	askTheRows(m)
	servedWith(m) // first, on the rig's tables: a seed is taken by the first app over the database, and signed starts one
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.name = "Zebra Tool" })
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("no consent under the rig's rows: %d %s", w.Code, w.Body)
	}
	if n := countWhere(t, pool, "oauth_grants", "oauth_client_id IS NOT NULL"); n != 1 { // else the test would pass for want of an edge
		t.Fatalf("%d grants with an edge, want 1", n)
	}
	if page := a.do("GET", "/account", nil).Body.String(); strings.Contains(page, "Zebra Tool") || !strings.Contains(page, "Application name unavailable") || !strings.Contains(page, c.id) {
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
	if code := endOf(ag, fam); code != 200 || countWhere(t, pool, "token", "family = $1 AND deleted_at IS NULL", fam) != 0 {
		t.Errorf("a row of the handler did not let the person end their session: %d", code)
	}
}

// An older visible grant must survive a full batch of hidden grants. Only another visible grant warrants a notice.
func TestConnectedAppsApplyVisibilityBeforeThePageLimit(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	a := browse(t, m)
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("no code: %d", w.Code)
	}
	var visible string
	if err := pool.QueryRow(t.Context(), "SELECT id::text FROM oauth_grants WHERE actor_id = $1", uid).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		SELECT gen_random_uuid(), 1, now(), now(), $1, $2, 'notes:read', 'https://other.example/' || n, 'person' FROM generate_series(1, $3::int) AS n`, uid, c.id, maxApps)
	allowed := m.allowed
	hide := true
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "oauth_grant" && req.Op == z0.OpGet && hide && req.Old["id"] != visible {
			return z0.ErrForbidden
		}
		return allowed(ctx, req, p)
	}
	m.alsoIn()
	page := a.do("GET", "/account", nil).Body.String()
	if !strings.Contains(page, visible) || strings.Contains(page, "other.example") || strings.Contains(page, `id="more_apps"`) || strings.Contains(page, `id="no_apps"`) {
		t.Error("the page must show only the older visible grant")
	}
	hide = false
	page = a.do("GET", "/account", nil).Body.String()
	if !strings.Contains(page, `id="more_apps"`) || strings.Count(page, "action=\"/account/revoke\"") != maxApps {
		t.Error("the page must mark a truncated list of visible grants")
	}
}

func TestConnectedAppsFailingToReadGrantsIsNotAnEmptyList(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := browse(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("no code: %d", w.Code)
	}
	allowed := m.allowed
	for _, op := range []z0.Op{z0.OpList, z0.OpGet} {
		m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
			if req.Resource == "oauth_grant" && req.Op == op {
				return errors.New("grant read failed")
			}
			return allowed(ctx, req, p)
		}
		m.alsoIn()
		w := a.do("GET", "/account", nil)
		page := w.Body.String()
		if strings.Contains(page, `id="no_apps"`) || strings.Contains(page, "grant read failed") || strings.Contains(page, `action="/account/revoke"`) {
			t.Errorf("unexpected account contents for a failed %s", op)
		}
		if op == z0.OpList && (w.Code != http.StatusOK || !strings.Contains(page, `id="apps_unavailable"`) || !strings.Contains(page, `id="sessions"`)) {
			t.Error("a failed list check must leave the rest of the account available")
		}
		if op == z0.OpGet && w.Code != http.StatusServiceUnavailable {
			t.Errorf("a failed grant lookup: %d", w.Code)
		}
	}
}
