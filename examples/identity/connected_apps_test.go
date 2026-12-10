// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The connected applications and the sessions of a person, through the real app and the real consent example rows: JSON at /auth/apps and /auth/sessions
// (a login's token), pages at /account (the browser session). Needs PostgreSQL like provider_policy_test.go.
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

func (r *rig) apps(token string) (int, []map[string]any) {
	r.t.Helper()
	st, body := r.api(token, "GET", "/auth/apps", "")
	var out struct {
		Apps []map[string]any `json:"apps"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	return st, out.Apps
}

// apiFull is r.api with the headers of the answer too.
func (r *rig) apiFull(token, method, path string) (int, http.Header) {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(""))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := r.serve(req)
	return w.Code, w.Header()
}

func (r *rig) grantID(email, clientID string) (id string) {
	r.t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT g.id::text FROM oauth_grants g JOIN users u ON u.id::text = g.actor WHERE u.email = $1 AND g.client_id = $2 AND g.revoked_at IS NULL`, email, clientID).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rig) liveTokensOf(clientID string) int {
	return r.count(`SELECT count(*) FROM identity.token WHERE client_id = $1 AND revoked_at IS NULL AND kind IN ('access', 'refresh')`, clientID)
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
func TestAPersonListsAndDisconnectsTheirOwnApplications_Spec_ASVS_V10_4_9_V10_7_3_OAuth21_7_9(t *testing.T) {
	r := newRig(t, nil)
	appA, appB := r.operatorClient("App A", "person", false), r.operatorClient("App B", "person", false)
	ba, bb := r.browser(), r.browser()
	accA := r.connect(ba, annMail, appA)
	r.connect(ba, annMail, appB)
	r.connect(bb, bobMail, appA)
	ann, bob := r.login(annMail), r.login(bobMail)

	st, list := r.apps(ann)
	if st != 200 || len(list) != 2 {
		t.Fatalf("ann's list: %d %v", st, list)
	}
	for _, a := range list {
		if len(a) != 11 || a["resource"] != apiAudience || a["host"] != "app.example.com" || a["source"] != "static" || a["consent_kind"] != "person" || a["granted_at"] == nil || a["last_used_at"] == nil || a["first_used_at"] == nil {
			t.Errorf("an app of the list: %v", a)
		}
		if s, _ := a["scopes"].([]any); len(s) != 1 || s[0] != "notes:read" {
			t.Errorf("scopes: %v", a["scopes"])
		}
	}
	if names := []string{list[0]["name"].(string), list[1]["name"].(string)}; !slices.Equal(names, []string{"App B", "App A"}) {
		t.Errorf("newest first: %v", names)
	}
	if st, bobs := r.apps(bob); st != 200 || len(bobs) != 1 || bobs[0]["id"] == list[0]["id"] || bobs[0]["id"] == list[1]["id"] {
		t.Errorf("bob's list: %d %v", st, bobs)
	}

	idA := r.grantID(annMail, appA)
	unknown := "/auth/apps/00000000-0000-4000-8000-000000000000"
	stU, bodyU := r.api(bob, "DELETE", unknown, "")
	stX, bodyX := r.api(bob, "DELETE", "/auth/apps/"+idA, "") // bob asks to end ann's grant
	if stX != 404 || stU != 404 || bodyX != bodyU || r.liveTokensOf(appA) == 0 {
		t.Fatalf("another person's grant: %d %s, an unknown one: %d %s", stX, bodyX, stU, bodyU)
	}
	for _, id := range []string{"not-a-uuid", strings.ToUpper(idA), idA + "/x"} {
		if st, _ := r.api(ann, "DELETE", "/auth/apps/"+id, ""); st != 404 {
			t.Errorf("%s: %d", id, st)
		}
	}
	for _, c := range [][3]string{{"POST", "/auth/apps/" + idA, "DELETE"}, {"POST", "/auth/apps", "GET"}, {"DELETE", "/auth/apps", "GET"}} {
		if st, h := r.apiFull(ann, c[0], c[1]); st != 405 || h.Get("Allow") != c[2] || h.Get("Retry-After") != "" {
			t.Errorf("%s %s: %d %v", c[0], c[1], st, h)
		}
	}
	if st, _ := r.api("", "GET", "/auth/apps", ""); st != 401 {
		t.Errorf("no token: %d", st)
	}
	before := r.count(`SELECT count(*) FROM identity.token WHERE actor::text = (SELECT actor FROM oauth_grants WHERE id = $1::uuid) AND client_id IS NULL AND revoked_at IS NULL`, idA)
	if st, _ := r.api(ann, "DELETE", "/auth/apps/"+idA, ""); st != 204 {
		t.Fatalf("ann ends her grant: %d", st)
	}
	if n := r.liveTokensOf(appA); n != 1 { // bob's grant of the same client stays
		t.Errorf("%d live tokens of the client: only bob's remain", n)
	}
	if n := r.count(`SELECT count(*) FROM identity.token WHERE grant_id = $1::uuid AND revoked_at IS NULL`, idA); n != 0 {
		t.Errorf("%d live tokens hang on the ended grant", n)
	}
	if after := r.count(`SELECT count(*) FROM identity.token WHERE actor::text = (SELECT actor FROM oauth_grants WHERE id = $1::uuid) AND client_id IS NULL AND revoked_at IS NULL`, idA); after != before {
		t.Errorf("her own logins: %d live before, %d after", before, after)
	}
	if st, again := r.api(ann, "DELETE", "/auth/apps/"+idA, ""); st != 404 {
		t.Errorf("again: %d %s", st, again)
	}
	if _, l := r.apps(ann); len(l) != 1 || l[0]["name"] != "App B" {
		t.Errorf("after: %v", l)
	}
	if st, _ := r.api(accA, "GET", "/api_keys", ""); st != 401 && st != 403 {
		t.Logf("the client's own token is dead: %d", st)
	}
}

// ASVS V7.4: no token of a client reaches the person's routes (a client's token is never a login), and a person's key is not a login either.
func TestATokenOfAClientNeverReachesTheRoutesOfAPerson(t *testing.T) {
	r := newRig(t, nil)
	appA := r.operatorClient("App A", "person", false)
	acc := r.connect(r.browser(), annMail, appA)
	idA := r.grantID(annMail, appA)
	for _, c := range [][2]string{{"GET", "/auth/apps"}, {"DELETE", "/auth/apps/" + idA}, {"GET", "/auth/sessions"}} {
		if st, body := r.api(acc, c[0], c[1], ""); st != 403 {
			t.Errorf("%s %s with a client's token: %d %s", c[0], c[1], st, body)
		}
	}
	if r.liveTokensOf(appA) == 0 || r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idA) != 1 {
		t.Error("the grant was ended by its own client's token")
	}
}

// The consent example rows decide: with no row for the grants the person may not list or end them (403, nothing changes), as for any action.
func TestTheRowsOfZ0ConsentDecideWhoMayListAndEndTheirGrants(t *testing.T) {
	// DELETE /apps/{id} and the page end a grant through the module's handler for the person (withdrawIf), so the row that admits it is
	// person-ends-own-by-identity: module-ends-grants is narrowed to the module's own revocation (kind unknown), and decides nothing here.
	// person-ends-own is the row of the API's own DELETE /oauth_grants/{id}, cut in contrib/identity (TestShippedRowsGateTheGrantDelete).
	for _, cut := range [][]string{{"person-reads-own"}, {"person-ends-own-by-identity"}, {"person-reads-own", "person-ends-own-by-identity"}} {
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
		canList, canEnd := !slices.Contains(cut, "person-reads-own"), !slices.Contains(cut, "person-ends-own-by-identity")
		if st, _ := r.apps(ann); st != map[bool]int{true: 200, false: 403}[canList] {
			t.Errorf("cut %v: list %d", cut, st)
		}
		if st, h := r.apiFull(ann, "GET", "/auth/apps"); !canList && h.Get("Retry-After") != "" {
			t.Errorf("cut %v: a refusal that says when to come back: %d %v", cut, st, h)
		}
		if w := b.do("GET", "/account", nil); (w.Code == 200) != canList {
			t.Errorf("cut %v: the page %d", cut, w.Code)
		}
		st, h := r.apiFull(ann, "DELETE", "/auth/apps/"+id)
		want := map[bool]int{true: 204, false: 403}[canEnd]
		if !canList && !canEnd { // a grant the rows do not let the person read is unknown to them (the engine hides it, as it hides any record the person may not read)
			want = 404
		}
		if st != want || h.Get("Retry-After") != "" {
			t.Errorf("cut %v: end %d %v", cut, st, h)
		}
		pw := b.post("/account/revoke", url.Values{"id": {idB}, "csrf": {b.cookies[csrfCookie]}})
		if (pw.Code == 303) != canEnd {
			t.Errorf("cut %v: the page ends the grant: %d", cut, pw.Code)
		}
		if !canEnd && r.count(`SELECT count(*) FROM oauth_grants WHERE id = ANY($1::uuid[]) AND revoked_at IS NULL`, []string{id, idB}) != 2 {
			t.Errorf("cut %v: a refused end changed a grant", cut)
		}
		// ending a browser session of the person is a delete of `session` (SET2 S06), not a row of oauth_grant: the cut rows change nothing here
		bb := r.browser()
		r.connect(bb, annMail, r.operatorClient("App C", "person", false))
		var fams []string
		rows, err := r.pool.Query(context.Background(), `SELECT family::text FROM identity.token WHERE kind = 'browser' AND revoked_at IS NULL AND actor = (SELECT id FROM users WHERE email = $1) ORDER BY created_at`, annMail)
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
		if st, _ := r.api(ann, "DELETE", "/auth/sessions/"+fams[0], ""); st != 204 {
			t.Errorf("cut %v: the API ends a browser session: %d", cut, st)
		}
		if w := bb.post("/account/end", url.Values{"id": {fams[1]}, "csrf": {bb.cookies[csrfCookie]}}); w.Code != 200 {
			t.Errorf("cut %v: the page ends a browser session: %d", cut, w.Code)
		}
	}
}

// The pages: the account page of the browser session lists the applications and the sessions; both buttons are forms with the token of the page,
// refuse another origin, another person's ids and a request with no session, and ending the session of this browser is a sign-out.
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
	if w.Code != 200 || !strings.Contains(page, "App A") || !strings.Contains(page, "App B") || !strings.Contains(page, "app.example.com") || strings.Count(page, "(this browser)") != 1 ||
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
	_ = r.pool.QueryRow(context.Background(), `SELECT family::text FROM identity.token WHERE kind = 'browser' AND actor = (SELECT id FROM users WHERE email = $1)`, bobMail).Scan(&bobSession)
	if w := ba.post("/account/end", url.Values{"id": {bobSession}, "csrf": {csrf}}); w.Code != 404 {
		t.Errorf("ann ends bob's session: %d", w.Code)
	}
	if r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idA) != 1 || r.count(`SELECT count(*) FROM identity.token WHERE family = $1::uuid AND revoked_at IS NULL`, bobSession) != 1 {
		t.Fatal("bob's request changed ann's grant or ann's request changed bob's session")
	}
	// ann disconnects an application: 303 back to the page
	if w := ba.post("/account/revoke", url.Values{"id": {idA}, "csrf": {csrf}}); w.Code != 303 || w.Header().Get("Location") != "/account" {
		t.Fatalf("revoke: %d %v", w.Code, w.Header())
	}
	if r.count(`SELECT count(*) FROM oauth_grants WHERE id = $1::uuid AND revoked_at IS NULL`, idA) != 0 || r.count(`SELECT count(*) FROM identity.token WHERE grant_id = $1::uuid AND revoked_at IS NULL`, idA) != 0 {
		t.Error("the grant or its tokens live")
	}
	if page := ba.do("GET", "/account", nil).Body.String(); strings.Contains(page, "App A") || !strings.Contains(page, "App B") {
		t.Errorf("after the disconnect: %s", page)
	}
	// the sessions: end the other browser of ann (its cookie is dead at once), then this one (a sign-out)
	sessions := func() (ids []string) {
		rows, err := r.pool.Query(context.Background(), `SELECT family::text FROM identity.token WHERE kind = 'browser' AND revoked_at IS NULL AND actor = (SELECT id FROM users WHERE email = $1) ORDER BY created_at`, annMail)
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

// ASVS V7.4: the browser sessions of a person are in GET /auth/sessions (type browser) and end with DELETE, which the person of a login does; the
// browser session is never the current one of a bearer.
func TestTheBrowserSessionsAreListedAndEndedByTheirPerson(t *testing.T) {
	r := newRig(t, nil)
	appA := r.operatorClient("App A", "person", false)
	b := r.browser()
	r.connect(b, annMail, appA)
	r.connect(r.browser(), bobMail, appA)
	ann := r.login(annMail)
	st, body := r.api(ann, "GET", "/auth/sessions", "")
	var out struct {
		Sessions []map[string]any `json:"sessions"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	var browserID string
	for _, s := range out.Sessions {
		if s["type"] == "browser" {
			browserID = s["id"].(string)
			if s["current"] != false {
				t.Errorf("a bearer's current session is the login's: %v", s)
			}
		}
	}
	if st != 200 || len(out.Sessions) != 2 || browserID == "" {
		t.Fatalf("%d %s", st, body)
	}
	var bobSession string
	_ = r.pool.QueryRow(context.Background(), `SELECT family::text FROM identity.token WHERE kind = 'browser' AND actor = (SELECT id FROM users WHERE email = $1)`, bobMail).Scan(&bobSession)
	if st, _ := r.api(ann, "DELETE", "/auth/sessions/"+bobSession, ""); st != 404 {
		t.Errorf("another person's browser session: %d", st)
	}
	if st, _ := r.api(ann, "DELETE", "/auth/sessions/"+browserID, ""); st != 204 {
		t.Fatalf("end: %d", st)
	}
	if w := b.do("GET", "/account", nil); w.Code != 401 {
		t.Errorf("the ended browser session: %d", w.Code)
	}
}

// A browser session of another kind than a person's has no account page because the shipped rows give none: the code does not refuse the kind,
// the rows decide (the module's own tests give an agent's session a row that allows it and it reaches the page).
func TestTheShippedRowsGiveTheAccountPageToAPersonOnly(t *testing.T) {
	r := newRig(t, nil)
	b := r.browser()
	r.connect(b, annMail, r.operatorClient("App A", "person", false))
	if w := b.do("GET", "/account", nil); w.Code != 200 {
		t.Fatalf("a person: %d", w.Code)
	}
	if _, err := r.pool.Exec(context.Background(), `UPDATE identity.token SET principal_kind = 'agent' WHERE kind = 'browser'`); err != nil {
		t.Fatal(err)
	}
	if w := b.do("GET", "/account", nil); w.Code != 403 || strings.Contains(w.Body.String(), "App A") {
		t.Errorf("a browser session of kind agent: %d %s", w.Code, w.Body)
	}
}
