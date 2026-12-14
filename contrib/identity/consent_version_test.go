// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
)

// versionOwner owns the decision tables of the app ownedGrantApp makes and "the-owner" is its bearer.
const versionOwner = "00000000-0000-4000-8000-00000000000a"

// ownedGrantApp is the app of served(m) with the shipped table of oauth_grant, whose decision tables an owner (the bearer "the-owner") manages
// through the API: a version can be put in force while a request runs.
func ownedGrantApp(t *testing.T, m *Module) http.Handler {
	t.Helper()
	verify := func(_ context.Context, tok string) (z0.Principal, error) {
		if tok == "the-owner" {
			return z0.Principal{Actor: versionOwner, Kind: z0.KindPerson, Audience: []string{m.cfg.Resource}}, nil
		}
		return z0.Principal{}, z0.ErrInvalidToken
	}
	app, err := z0.New(m.Resources(), append([]z0.Option{m.Plugin()}, z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"),
		z0.WithSeed([]byte(grantSeed)))...)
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

// putVersion puts a new version of the table of res in force through h, as the owner: add it, then activate it.
func putVersion(t *testing.T, h http.Handler, res, table string) {
	t.Helper()
	var etag string // the If-Match of an activation: the ETag the decision had when last read
	call := func(method, path, body string) map[string]any {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer the-owner")
		if strings.HasSuffix(path, "/activate") {
			req.Header.Set("If-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 && w.Code != 201 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if method == "GET" {
			etag = w.Header().Get("ETag")
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	ds, _ := call("GET", "/decisions?resource="+res, "")["items"].([]any)
	if len(ds) != 1 {
		t.Fatalf("the decision of %s: %v", res, ds)
	}
	d, _ := ds[0].(map[string]any)["id"].(string)
	v, _ := call("POST", "/decision_versions", `{"decision_id":"`+d+`","table":`+table+`}`)["id"].(string)
	call("GET", "/decisions/"+d, "")
	call("POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`)
}

// The consent question is the row of the write, read in the transaction that writes: a run that failed with 40001 is run again, and a version put
// in force between the two runs is the one that judges the second. Where the rows now refuse the person's consent, the consent is refused (403)
// and no grant is written, though the first run was allowed.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAVersionPutInForceBetweenTwoRunsOfTheConsentRefuses(t *testing.T) {
	m, pool, ask := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	h := ownedGrantApp(t, m)
	exec(t, pool, `CREATE SEQUENCE force_40001`)
	exec(t, pool, `CREATE FUNCTION force_40001() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF nextval('force_40001') = 1 THEN RAISE EXCEPTION 'forced' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`)
	exec(t, pool, `CREATE TRIGGER force_40001 BEFORE INSERT ON oauth_grants FOR EACH ROW EXECUTE FUNCTION force_40001()`)
	var runs atomic.Int32
	m.Spy(func(req z0.Request, who z0.Principal) {
		ask.heard(req, who)
		// the first run asked and is about to write: the version is committed now, before the 40001 of its write, so the run again begins after it
		if req.Resource == "oauth_grant" && runs.Add(1) == 1 {
			putVersion(t, h, "oauth_grant", refusesConsent)
		}
	})
	a := newAgent(t, m)
	a.through = h
	_, chal := pkce()
	out := logInto(t)
	code, w := a.code(c, "ann@example.com", chal)
	if code != "" || w.Code != http.StatusForbidden {
		t.Errorf("the consent after the version that refuses it: code %q, %d, want no code and 403", code, w.Code)
	}
	var fired int64
	if err := pool.QueryRow(context.Background(), `SELECT last_value FROM force_40001`).Scan(&fired); err != nil || fired != 1 {
		// 1: the INSERT of the first run raised the 40001 and the run again was refused before it wrote (0: the first run was refused, 2: the run again wrote)
		t.Errorf("%d INSERTs of the grant were tried, want 1: %v", fired, err)
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Errorf("the grants after the refused run again: %q", got)
	}
	if got := out.String(); !strings.Contains(got, "oauth_grant") {
		t.Errorf("the refusal is not logged:\n%s", got)
	}
}

// The control of the test above: the same version, in force before the consent begins, refuses it.
func TestAVersionInForceBeforeTheConsentRefuses(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	h := ownedGrantApp(t, m)
	putVersion(t, h, "oauth_grant", refusesConsent)
	a := newAgent(t, m)
	a.through = h
	_, chal := pkce()
	code, w := a.code(c, "ann@example.com", chal)
	if code != "" || w.Code != http.StatusForbidden {
		t.Errorf("the consent under the version that refuses it: code %q, %d, want no code and 403", code, w.Code)
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Errorf("the grants after the refusal: %q", got)
	}
}

// refusesConsent is the table of oauth_grant of the shipped seed without the row that lets a person consent: the person's own delete and the
// module's remain.
const refusesConsent = `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
	`{"key":"own-delete","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` + moduleRow + `]}`
