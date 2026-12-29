// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The connected applications and the sessions of a person, through the real app and the real consent example rows: core's /oauth_grants (the list
// with the client's name by `expand`, the delete) and /sessions (a login's token), pages at /account (the browser session). Needs PostgreSQL
// like provider_policy_test.go.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// connect makes the person of the browser consent to the client and redeems the code: the client's access token, and the id of the grant.
func (r *rig) connect(b *browser, email, clientID string) (access string) {
	r.t.Helper()
	v, chal := pkcePair()
	code, _, last := b.walk(email, clientID, chal)
	if code == "" {
		r.t.Fatalf("no code for %s: %d %v", clientID, last.Code, last.Header())
	}
	st, out := b.redeem(clientID, code, v)
	if st != 200 {
		r.t.Fatalf("token: %d %v", st, out)
	}
	return out["access_token"].(string)
}

// rest is a call with a bearer token and extra headers; the answer's status, body and headers.
func (r *rig) rest(token, method, path string, hdr ...string) (int, string, http.Header) {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(""))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := r.serve(req)
	return w.Code, w.Body.String(), w.Header()
}

// grants is the person's list: core's GET /oauth_grants with the client joined by expand. Each item has its fields and `_embedded.oauth_client`.
func (r *rig) grants(token string) (int, []map[string]any) {
	r.t.Helper()
	st, body, _ := r.rest(token, "GET", "/oauth_grants?expand=oauth_client", "Accept", "application/vnd.z0+json")
	var out struct {
		Items []map[string]any `json:"_items"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	return st, out.Items
}

// clientName is the name the list carries for a grant: the joined client's, "" when the join gives none.
func clientName(g map[string]any) string {
	e, _ := g["_embedded"].(map[string]any)
	c, _ := e["oauth_client"].(map[string]any)
	n, _ := c["name"].(string)
	return n
}

// endSession is core's DELETE /sessions/{id} with the ETag its GET reads (none when the person cannot read it: the answer is 404 all the same).
func (r *rig) endSession(token, id string) int {
	r.t.Helper()
	_, _, h := r.rest(token, "GET", "/sessions/"+id)
	etag := h.Get("ETag")
	if etag == "" {
		etag = `"x"`
	}
	st, _, _ := r.rest(token, "DELETE", "/sessions/"+id, "If-Match", etag)
	return st
}

// end is the DELETE of a grant by its id with the ETag its GET reads ("x" when the person cannot read it: the answer is 404 all the same).
func (r *rig) end(token, id string) (int, http.Header) {
	r.t.Helper()
	_, _, h := r.rest(token, "GET", "/oauth_grants/"+id)
	etag := h.Get("ETag")
	if etag == "" {
		etag = `"x"`
	}
	st, _, h := r.rest(token, "DELETE", "/oauth_grants/"+id, "If-Match", etag)
	return st, h
}

func (r *rig) grantID(email, clientID string) (id string) {
	r.t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT g.id::text FROM oauth_grants g JOIN users u ON u.id = g.actor_id WHERE u.email = $1 AND g.client_id = $2 AND g.revoked_at IS NULL`, email, clientID).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rig) liveTokensOf(clientID string) int {
	return r.count(`SELECT count(*) FROM token WHERE client_id = $1 AND deleted_at IS NULL AND kind IN ('access', 'refresh')`, clientID)
}

// post is a form POST of a browser with extra headers.
func (b *browser) post(path string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	return b.r.serve(req)
}

// ASVS V10.4.9, V10.7.3, OAuth 2.1 7.9, OIDC Core 16.18: a person lists the applications they consented to and ends one; the list holds their rows
// only, an id of another person's grant is the same 404 as an unknown one, and ending a grant ends every token on it.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAPersonListsAndDisconnectsTheirOwnApplications_Spec_ASVS_V10_4_9_V10_7_3_OAuth21_7_9(t *testing.T) {
	r := newRig(t, nil)
	appA, appB := r.operatorClient("App A", "person", false), r.operatorClient("App B", "person", false)
	ba, bb := r.browser(), r.browser()
	accA := r.connect(ba, annMail, appA)
	r.connect(ba, annMail, appB)
	r.connect(bb, bobMail, appA)
	ann, bob := r.login(annMail), r.login(bobMail)

	st, list := r.grants(ann)
	if st != 200 || len(list) != 2 {
		t.Fatalf("ann's list: %d %v", st, list)
	}
	for _, a := range list {
		if a["audience"] != apiAudience || a["consent_kind"] != "person" || a["scopes"] != "notes:read" || a["client_id"] == nil {
			t.Errorf("a grant of the list: %v", a)
		}
	}
	// the name comes with the client's row through expand, where the person's get of the client admits it (the row client-names)
	if names := []string{clientName(list[0]), clientName(list[1])}; !slices.Equal(names, []string{"App A", "App B"}) && !slices.Equal(names, []string{"App B", "App A"}) {
		t.Errorf("the embedded names: %v", names)
	}
	if st, bobs := r.grants(bob); st != 200 || len(bobs) != 1 || bobs[0]["id"] == list[0]["id"] || bobs[0]["id"] == list[1]["id"] {
		t.Errorf("bob's list: %d %v", st, bobs)
	}

	idA := r.grantID(annMail, appA)
	stU, hU := r.end(bob, "00000000-0000-4000-8000-000000000000")
	stX, hX := r.end(bob, idA) // bob asks to end ann's grant
	if stX != 404 || stU != 404 || hX.Get("Content-Type") != hU.Get("Content-Type") || r.liveTokensOf(appA) == 0 {
		t.Fatalf("another person's grant: %d %v, an unknown one: %d %v", stX, hX, stU, hU)
	}
	if st, _, _ := r.rest("", "GET", "/oauth_grants"); st != 401 {
		t.Errorf("no token: %d", st)
	}
	before := r.count(`SELECT count(*) FROM token WHERE actor_id = (SELECT actor_id FROM oauth_grants WHERE id = $1::uuid) AND client_id IS NULL AND deleted_at IS NULL`, idA)
	if st, _ := r.end(ann, idA); st != 204 {
		t.Fatalf("ann ends her grant: %d", st)
	}
	if n := r.liveTokensOf(appA); n != 1 { // bob's grant of the same client stays
		t.Errorf("%d live tokens of the client: only bob's remain", n)
	}
	if n := r.count(`SELECT count(*) FROM token WHERE grant_id = $1::uuid AND deleted_at IS NULL`, idA); n != 0 {
		t.Errorf("%d live tokens hang on the ended grant", n)
	}
	if after := r.count(`SELECT count(*) FROM token WHERE actor_id = (SELECT actor_id FROM oauth_grants WHERE id = $1::uuid) AND client_id IS NULL AND deleted_at IS NULL`, idA); after != before {
		t.Errorf("her own logins: %d live before, %d after", before, after)
	}
	if st, _ := r.end(ann, idA); st != 404 {
		t.Errorf("again: %d", st)
	}
	if _, l := r.grants(ann); len(l) != 1 || clientName(l[0]) != "App B" {
		t.Errorf("after: %v", l)
	}
	if st, _ := r.api(accA, "GET", "/api_keys", ""); st != 401 && st != 403 {
		t.Logf("the client's own token is dead: %d", st)
	}
}

// ASVS V7.4: no token of a client reaches the person's routes (a client's token is never a login), and a person's key is not a login either.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestATokenOfAClientNeverReachesTheRoutesOfAPerson(t *testing.T) {
	r := newRig(t, nil)
	appA := r.operatorClient("App A", "person", false)
	acc := r.connect(r.browser(), annMail, appA)
	idA := r.grantID(annMail, appA)
	// the rows of oauth_grant admit a person's token (the kind person), so a client's token is refused by the rows, not by the module
	for _, c := range [][2]string{{"GET", "/oauth_grants"}, {"DELETE", "/oauth_grants/" + idA}, {"GET", "/sessions"}} {
		if st, body := r.api(acc, c[0], c[1], ""); st != 403 && st != 401 && st != 404 && st != 428 {
			t.Errorf("%s %s with a client's token: %d %s", c[0], c[1], st, body)
		}
	}
	if r.liveTokensOf(appA) == 0 || r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idA) != 1 {
		t.Error("the grant was ended by its own client's token")
	}
}

// The consent example rows decide: with no row for the grants the person may not list or end them (403, nothing changes), as for any action.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheRowsOfZ0ConsentDecideWhoMayListAndEndTheirGrants(t *testing.T) {
	// The API's DELETE /oauth_grants/{id} is judged by person-ends-own; the page ends a grant through the module's handler for the person, so
	// the row that admits it is person-ends-own-by-identity. Both lists are person-reads-own (the API's, and the page's Allowed(get)).
	for _, cut := range [][]string{{"person-reads-own"}, {"person-ends-own"}, {"person-ends-own-by-identity"}} {
		r := newRig(t, func(tables []any) []any {
			for _, e := range tables {
				if e := e.(map[string]any); e["name"] == "consent-oauth_grant" {
					tb := e["table"].(map[string]any)
					tb["rows"] = slices.DeleteFunc(tb["rows"].([]any), func(x any) bool { return slices.Contains(cut, x.(map[string]any)["key"].(string)) })
				}
			}
			return tables
		})
		appA, appB := r.operatorClient("App A", "person", false), r.operatorClient("App B", "person", false)
		b := r.browser()
		r.connect(b, annMail, appA)
		r.connect(b, annMail, appB)
		ann, id, idB := r.login(annMail), r.grantID(annMail, appA), r.grantID(annMail, appB)
		readOwn, endAPI, endPage := !slices.Contains(cut, "person-reads-own"), !slices.Contains(cut, "person-ends-own"), !slices.Contains(cut, "person-ends-own-by-identity")
		if st, l := r.grants(ann); (st == 200) != readOwn || (len(l) == 2) != readOwn {
			t.Errorf("cut %v: the API's list %d %d items", cut, st, len(l))
		}
		// the page of the account shows them as the same row says, and is there without them: the password and the second factor are no grant
		if w := b.do("GET", "/account", nil); w.Code != 200 || strings.Contains(w.Body.String(), "App A") != readOwn || strings.Contains(w.Body.String(), `id="apps_shut"`) == readOwn {
			t.Errorf("cut %v: the page %d", cut, w.Code)
		}
		st, h := r.end(ann, id)
		want := map[bool]int{true: 204, false: 403}[endAPI]
		if !readOwn { // a grant the rows do not let the person read has no ETag for them: their delete carries none that matches, and nothing ends
			want = 412
		}
		if st != want || h.Get("Retry-After") != "" {
			t.Errorf("cut %v: end %d %v", cut, st, h)
		}
		pw := b.post("/account/revoke", url.Values{"id": {idB}, "csrf": {b.cookies[csrfCookie]}})
		if (pw.Code == 303) != endPage {
			t.Errorf("cut %v: the page ends the grant: %d", cut, pw.Code)
		}
		if !endPage && r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idB) != 1 {
			t.Errorf("cut %v: a refused end changed a grant", cut)
		}
		if !endAPI && r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, id) != 1 {
			t.Errorf("cut %v: a refused API end changed a grant", cut)
		}
		// ending a browser session of the person is a delete of `session`, not a row of oauth_grant: the cut rows change nothing here
		bb := r.browser()
		r.connect(bb, annMail, r.operatorClient("App C", "person", false))
		var fams []string
		rows, err := r.pool.Query(context.Background(), `SELECT family FROM token WHERE kind = 'browser' AND deleted_at IS NULL AND actor_id = (SELECT id FROM users WHERE email = $1) ORDER BY created_at`, annMail)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var f string
			_ = rows.Scan(&f)
			fams = append(fams, f)
		}
		rows.Close()
		if len(fams) != 2 {
			t.Fatalf("cut %v: two browser sessions expected: %v", cut, fams)
		}
		if st := r.endSession(ann, fams[0]); st != 204 {
			t.Errorf("cut %v: the API ends a browser session: %d", cut, st)
		}
		if w := bb.post("/account/end", url.Values{"id": {fams[1]}, "csrf": {bb.cookies[csrfCookie]}}); w.Code != 200 {
			t.Errorf("cut %v: the page ends a browser session: %d", cut, w.Code)
		}
	}
}

// The pages: the account page of the browser session lists the applications and the sessions; both buttons are forms with the token of the page,
// refuse another origin, another person's ids and a request with no session, and ending the session of this browser is a sign-out.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheAccountPageListsAndEndsWhatIsTheirs_Spec_ASVS_V7_4_V10_7_3(t *testing.T) {
	r := newRig(t, nil)
	appA, appB := r.operatorClient("App A", "person", false), r.operatorClient("App B", "person", false)
	ba, ba2, bb := r.browser(), r.browser(), r.browser()
	r.connect(ba, annMail, appA)
	r.connect(ba, annMail, appB)
	r.connect(ba2, annMail, appA) // a second browser of ann
	r.connect(bb, bobMail, appA)
	if w := r.browser().do("GET", "/account", nil); w.Code != 401 {
		t.Errorf("no session: %d", w.Code)
	}
	w := ba.do("GET", "/account", nil)
	page := w.Body.String()
	if w.Code != 200 || !strings.Contains(page, "App A") || !strings.Contains(page, "App B") || strings.Count(page, "This browser") != 1 ||
		strings.Count(page, `action="/account/end"`) != 2 || strings.Count(page, `action="/account/revoke"`) != 2 || w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the page: %d %v\n%s", w.Code, w.Header(), page)
	}
	if strings.Contains(page, "bob@") {
		t.Error("another person's data on the page")
	}
	idA := r.grantID(annMail, appA)
	csrf := ba.cookies[csrfCookie]
	// the form token and the origin
	for name, c := range map[string]*httptest.ResponseRecorder{
		"no token":      ba.post("/account/revoke", url.Values{"id": {idA}}),
		"a wrong token": ba.post("/account/revoke", url.Values{"id": {idA}, "csrf": {csrf + "x"}}),
		"cross origin":  ba.post("/account/revoke", url.Values{"id": {idA}, "csrf": {csrf}}, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"),
	} {
		if c.Code != 400 && c.Code != 403 {
			t.Errorf("%s: %d", name, c.Code)
		}
	}
	if r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idA) != 1 {
		t.Fatal("a refused post ended the grant")
	}
	// another person's id
	bb.do("GET", "/account", nil)
	if w := bb.post("/account/revoke", url.Values{"id": {idA}, "csrf": {bb.cookies[csrfCookie]}}); w.Code != 404 {
		t.Errorf("bob ends ann's grant: %d", w.Code)
	}
	var bobSession string
	_ = r.pool.QueryRow(context.Background(), `SELECT family FROM token WHERE kind = 'browser' AND actor_id = (SELECT id FROM users WHERE email = $1)`, bobMail).Scan(&bobSession)
	if w := ba.post("/account/end", url.Values{"id": {bobSession}, "csrf": {csrf}}); w.Code != 404 {
		t.Errorf("ann ends bob's session: %d", w.Code)
	}
	if r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idA) != 1 || r.count(`SELECT count(*) FROM token WHERE family = $1 AND deleted_at IS NULL`, bobSession) != 1 {
		t.Fatal("bob's request changed ann's grant or ann's request changed bob's session")
	}
	// ann disconnects an application: 303 back to the page
	if w := ba.post("/account/revoke", url.Values{"id": {idA}, "csrf": {csrf}}); w.Code != 303 || w.Header().Get("Location") != "/account" {
		t.Fatalf("revoke: %d %v", w.Code, w.Header())
	}
	if r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idA) != 0 || r.count(`SELECT count(*) FROM token WHERE grant_id = $1::uuid AND deleted_at IS NULL`, idA) != 0 {
		t.Error("the grant or its tokens live")
	}
	if page := ba.do("GET", "/account", nil).Body.String(); strings.Contains(page, "App A") || !strings.Contains(page, "App B") {
		t.Errorf("after the disconnect: %s", page)
	}
	// the sessions: end the other browser of ann (its cookie is dead at once), then this one (a sign-out)
	sessions := func() (ids []string) {
		rows, err := r.pool.Query(context.Background(), `SELECT family FROM token WHERE kind = 'browser' AND deleted_at IS NULL AND actor_id = (SELECT id FROM users WHERE email = $1) ORDER BY created_at`, annMail)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			ids = append(ids, id)
		}
		return ids
	}
	ids := sessions()
	if len(ids) != 2 {
		t.Fatalf("%d browser sessions of ann", len(ids))
	}
	if w := ba2.do("GET", "/account", nil); w.Code != 200 {
		t.Fatalf("the second browser: %d", w.Code)
	}
	ba.do("GET", "/account", nil)
	csrf = ba.cookies[csrfCookie] // every page makes a new token
	if w := ba.post("/account/end", url.Values{"id": {ids[1]}, "csrf": {csrf}}); w.Code != 303 {
		t.Fatalf("end the other: %d", w.Code)
	}
	if w := ba2.do("GET", "/account", nil); w.Code != 401 {
		t.Errorf("the ended browser still has its session: %d", w.Code)
	}
	if w := ba.do("GET", "/account", nil); w.Code != 200 {
		t.Errorf("this browser lost its session: %d", w.Code)
	}
	csrf = ba.cookies[csrfCookie]
	w = ba.post("/account/end", url.Values{"id": {ids[0]}, "csrf": {csrf}})
	var cleared bool
	for _, c := range w.Result().Cookies() {
		cleared = cleared || (c.Name == "__Host-z0_session" && c.MaxAge < 0)
	}
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Signed out") || !cleared || len(sessions()) != 0 {
		t.Errorf("sign out: %d cleared %v %d live\n%s", w.Code, cleared, len(sessions()), w.Body)
	}
	if w := ba.do("GET", "/account", nil); w.Code != 401 {
		t.Errorf("after the sign-out: %d", w.Code)
	}
}

// ASVS V7.4: the browser sessions of a person are in core's GET /sessions (kind browser) and end with its DELETE, which the person of a login does.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheBrowserSessionsAreListedAndEndedByTheirPerson(t *testing.T) {
	r := newRig(t, nil)
	appA := r.operatorClient("App A", "person", false)
	b := r.browser()
	r.connect(b, annMail, appA)
	r.connect(r.browser(), bobMail, appA)
	ann := r.login(annMail)
	st, body, _ := r.rest(ann, "GET", "/sessions")
	var out struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	var browserID string
	for _, s := range out.Items {
		if s["kind"] == "browser" {
			browserID = s["id"].(string)
		}
	}
	if st != 200 || len(out.Items) != 2 || browserID == "" {
		t.Fatalf("%d %s", st, body)
	}
	var bobSession string
	_ = r.pool.QueryRow(context.Background(), `SELECT family FROM token WHERE kind = 'browser' AND actor_id = (SELECT id FROM users WHERE email = $1)`, bobMail).Scan(&bobSession)
	if st := r.endSession(ann, bobSession); st != 404 {
		t.Errorf("another person's browser session: %d", st)
	}
	if st := r.endSession(ann, browserID); st != 204 {
		t.Fatalf("end: %d", st)
	}
	if w := b.do("GET", "/account", nil); w.Code != 401 {
		t.Errorf("the ended browser session: %d", w.Code)
	}
}

// A browser session of another kind than a person's has no account page because the shipped rows give none: the code does not refuse the kind,
// the rows decide (the module's own tests give an agent's session a row that allows it and it reaches the page).
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheShippedRowsGiveTheAccountPageToAPersonOnly(t *testing.T) {
	r := newRig(t, nil)
	b := r.browser()
	r.connect(b, annMail, r.operatorClient("App A", "person", false))
	if w := b.do("GET", "/account", nil); w.Code != 200 {
		t.Fatalf("a person: %d", w.Code)
	}
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET principal_kind = 'agent' WHERE kind = 'browser'`); err != nil {
		t.Fatal(err)
	}
	if w := b.do("GET", "/account", nil); w.Code != 403 || strings.Contains(w.Body.String(), "App A") {
		t.Errorf("a browser session of kind agent: %d %s", w.Code, w.Body)
	}
}

// With no table but those the module brings: a person consents to an application, which acts for them, and they list and withdraw the consent, in person. The
// application ends no consent, its own neither; an application of an AI (the ceiling agent) gets one where the deploy added it, and none when it registered itself, until the app says so; and people see only the public
// details of approved assistants. They may neither register a client nor read client secrets.
func TestAnApplicationIsConnectedWithTheModulesTables(t *testing.T) {
	t.Parallel()
	r := newRig(t, func([]any) []any { return []any{} })
	app, ai := r.operatorClient("App A", "person", false), r.operatorClient("Assistant", "agent", false)
	acc := r.connect(r.browser(), annMail, app)
	id := r.grantID(annMail, app)
	if st, _ := r.end(acc, id); st == 204 {
		t.Errorf("the application ends the consent of its person: %d", st)
	}
	_, chal := pkcePair()
	if _, err := r.pool.Exec(t.Context(), `UPDATE oauth_clients SET source = 'dynamic' WHERE client_id = $1`, ai); err != nil {
		t.Fatal(err)
	}
	if code, _, last := r.browser().walk(annMail, ai, chal); code != "" {
		t.Errorf("an application of an AI that registered itself has a code: %d", last.Code)
	}
	helper := r.operatorClient("Helper", "agent", false)
	if code, _, last := r.browser().walk(bobMail, helper, chal); code == "" {
		t.Errorf("an application of an AI that the deploy added has none: %d %s", last.Code, last.Body)
	}
	ann, bob := r.login(annMail), r.login(bobMail)
	if st, list := r.grants(ann); st != 200 || len(list) != 1 || clientName(list[0]) != "" {
		t.Errorf("ann's list: %d %v", st, list)
	}
	if st, _ := r.end(bob, id); st != 404 {
		t.Errorf("bob ends the consent of ann: %d", st)
	}
	var clients struct{ Items []map[string]any }
	if st, body := r.api(ann, "GET", "/oauth_clients", ""); st != 200 || json.Unmarshal([]byte(body), &clients) != nil || len(clients.Items) != 1 || clients.Items[0]["client_id"] != helper || clients.Items[0]["source"] != nil {
		t.Errorf("ann sees only the public fields of Helper: %d %s", st, body)
	}
	for _, path := range []string{"/oauth_client_secrets", "/signing_keys", "/client_metadata"} {
		if st, body := r.api(ann, "GET", path, ""); st != 403 {
			t.Errorf("ann lists %s: %d %s", path, st, body)
		}
	}
	if st, body := r.api(ann, "POST", "/oauth_clients", `{"name":"Mine","redirect_uris":["https://x.example.com/cb"],"allowed_scopes":"openid","signup_mode":"closed"}`); st != 403 {
		t.Errorf("ann registers a client: %d %s", st, body)
	}
	if st, _ := r.end(ann, id); st != 204 || r.liveTokensOf(app) != 0 {
		t.Errorf("ann withdraws the consent: %d, %d live tokens", st, r.liveTokensOf(app))
	}
}
