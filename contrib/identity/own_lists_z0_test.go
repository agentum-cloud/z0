// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Story 18.36 (the person's own lists and ends; law Z0laws/OwnLists.lean, round table 91): the list of grants is core's GET /oauth_grants, and the name of
// the client comes through the edge oauth_client (?expand=oauth_client), gated by the client's own get row.

// clientNames is the example row `client-names`: a person reads the name, the id and the source of a client.
const clientNames = `{"key":"client-names","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow","fields":["name","client_id","source"]}}`

const (
	halJSON = "application/vnd.z0+json"
	// ownGrantsNoEdge is ownGrants whose get and list leave the edge out of the fields.
	ownGrantsNoEdge = `{"key":"own-grants-no-edge","when":{"all":[{"field":"$request.action","in":["get","list","delete"]},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow","fields":["actor_id","client_id","scopes","audience","consent_kind"]}}`
)

// edge sets the edge of the grant gid to the client row of clientID, as the consent write does.
func (l *leaving) edge(t *testing.T, gid, clientID string) {
	t.Helper()
	l.r.exec(t, `UPDATE oauth_grants SET oauth_client_id = (SELECT id FROM oauth_clients WHERE client_id = $1) WHERE id = $2::uuid`, clientID, gid)
}

// listed is GET /oauth_grants?expand=oauth_client as token: the client id and the embedded name ("" when the member is absent) of each item.
func (l *leaving) listed(t *testing.T, token string) map[string]string {
	t.Helper()
	c, out, _ := l.r.do(t, "GET", "/oauth_grants?expand=oauth_client", token, "", "Accept", halJSON)
	if c != 200 {
		t.Fatalf("GET /oauth_grants: %d %v", c, out)
	}
	got := map[string]string{}
	for _, it := range out["_items"].([]any) {
		m := it.(map[string]any)
		name := ""
		if e, ok := m["_embedded"].(map[string]any); ok {
			if cl, ok := e["oauth_client"].(map[string]any); ok {
				name, _ = cl["name"].(string)
			}
		}
		got[m["id"].(string)] = name
	}
	return got
}

// RT91 tests 1 and 2, and GM1 of the API: the person's list holds their own grants only; the name is embedded where the client's get row admits it, and is
// absent (the client id still shows) for a client no row admits, a document client (no row) and a row whose fields leave the edge out.
func TestTheListOfGrantsCarriesTheClientNameThroughTheEdge(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	gid, _, _ := l.grant(t, l.ann)
	bobs, _, _ := l.grant(t, l.bob)
	l.edge(t, gid, l.client)
	l.edge(t, bobs, l.client)
	if got := l.listed(t, l.annTok); len(got) != 1 || got[gid] != "" {
		t.Errorf("no get row for the client: %v, want the person's own grant and no name", got)
	}
	setTable(t, l.r.srv.URL, "oauth_client", rowsTable("", seededClientRows, clientNames))
	if got := l.listed(t, l.annTok); len(got) != 1 || got[gid] != "Tool" {
		t.Errorf("a get row that admits the client: %v, want only %s named Tool", got, gid)
	}
	c, out, _ := l.r.do(t, "GET", "/oauth_grants/"+bobs, l.annTok, "", "Accept", halJSON)
	if c != http.StatusNotFound {
		t.Errorf("another person's grant: %d %v, want 404", c, out)
	}
	l.r.exec(t, `UPDATE oauth_grants SET client_id = 'https://cimd.example/meta', oauth_client_id = NULL WHERE id = $1::uuid`, gid)
	if got := l.listed(t, l.annTok); got[gid] != "" {
		t.Errorf("a document client shows the name %q", got[gid])
	}
	l.edge(t, gid, l.client)
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", ownGrantsNoEdge, moduleEndsGrants))
	if got := l.listed(t, l.annTok); len(got) != 1 || got[gid] != "" {
		t.Errorf("a row whose fields leave out the edge: %v, want no name", got)
	}
}

// RT91 test 3 (the edge is Immutable) and test 4 (a client with live grants is still deleted, no 409 referenced: the edge is a cascade since G5e, which
// ends the grants with the client, each judged by the rows of oauth_grant).
func TestTheEdgeOfAGrantIsImmutableAndNoReferenceStopsTheClientsDelete(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	gid, _, _ := l.grant(t, l.ann)
	l.edge(t, gid, l.client)
	patch := `{"key":"own-patch","when":{"all":[{"field":"$request.action","in":["get","patch"]},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", ownGrants, patch, moduleEndsGrants))
	_, _, h := l.r.do(t, "GET", "/oauth_grants/"+gid, l.annTok, "")
	c, out, _ := l.r.do(t, "PATCH", "/oauth_grants/"+gid, l.annTok, `{"oauth_client_id":"00000000-0000-4000-8000-000000000001"}`, "If-Match", h.Get("ETag"))
	if c != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out), "immutable") {
		t.Errorf("a PATCH of the edge: %d %v, want 400 immutable", c, out)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants g JOIN oauth_clients c ON c.id = g.oauth_client_id WHERE c.client_id = g.client_id AND g.id = '`+gid+`'`); n != 1 {
		t.Errorf("the edge of the grant does not name its client: %d", n)
	}
	// RT91 test 4 (no 409 referenced, the grants end with the client) is client_delete_z0_test.go: its grants are made by the consent, so they carry the edge.
}

// GM4 for the session: one endSession for the API and the page. A stale request ends nothing: another family of the person is 403, another person's id and
// an absent id are the same 404 (status and body), whatever the freshness.
func TestEndSessionAnswersStaleOwnAs403AndAnotherPersonsAsAbsent(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	family := func(user string) string {
		var fam string
		if err := l.r.pool.QueryRow(t.Context(), `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind)
			VALUES (sha256(convert_to(gen_random_uuid()::text, 'UTF8')), gen_random_uuid(), 'access', gen_random_uuid(), $1::uuid, '{notes:read}', ARRAY[$2], now() - interval '1 hour', '{pwd}', now() + interval '1 hour', 'person') RETURNING family::text`, user, rsAddr).Scan(&fam); err != nil {
			t.Fatal(err)
		}
		return fam
	}
	own, others := family(l.ann), family(l.bob)
	// the record of each family (id = family): the end is core's delete of it
	l.r.exec(t, `INSERT INTO sessions (id, version, created_at, updated_at, user_id, kind) VALUES ($1, 1, now(), now(), $2, 'login'), ($3, 1, now(), now(), $4, 'login')`, own, l.ann, others, l.bob)
	l.r.exec(t, `UPDATE identity.token SET auth_time = now() - interval '1 hour' WHERE actor = $1::uuid`, l.ann) // the login of the caller is stale
	status := func(id string) (int, string) {
		var hdr []string
		if _, _, h := l.r.do(t, "GET", "/sessions/"+id, l.annTok, ""); h.Get("ETag") != "" {
			hdr = []string{"If-Match", h.Get("ETag")}
		}
		c, out, _ := l.r.do(t, "DELETE", "/sessions/"+id, l.annTok, "", hdr...)
		d, _ := out["detail"].(string)
		return c, d
	}
	if c, _ := status(own); c != http.StatusUnauthorized { // the step-up challenge of callerTx (staleLogin); the page says 403
		t.Errorf("stale, own other family: %d, want 401", c)
	}
	if n := l.r.count(t, `SELECT count(*) FROM identity.token WHERE family = '`+own+`' AND revoked_at IS NULL`); n != 1 {
		t.Errorf("a refused end changed the family: %d live", n)
	}
	c1, d1 := status(others)
	c2, d2 := status("00000000-0000-4000-8000-000000000002")
	if c1 != http.StatusNotFound || c2 != http.StatusNotFound || d1 != d2 {
		t.Errorf("stale, another person's id: %d %q; absent: %d %q; want the same 404", c1, d1, c2, d2)
	}
	if n := l.r.count(t, `SELECT count(*) FROM identity.token WHERE family = '`+others+`' AND revoked_at IS NULL`); n != 1 {
		t.Errorf("another person's session changed: %d live", n)
	}
}
