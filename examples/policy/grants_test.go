package policy_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/policy"
)

// grants is an app of the example over a database of its own, its tables those of policy.Seed.
type grants struct {
	t   *testing.T
	app *z0.App
}

func newGrants(t *testing.T) grants {
	t.Helper()
	pg, drop, err := pgOption("testdata/grants_schema.sql")
	t.Cleanup(drop) // registered first, so it runs after the app is closed
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New([]z0.Interface{policy.Doc{}, policy.Grant{}}, pg, z0.WithSeed(policy.Seed))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return grants{t, app}
}

// do sends one request as actor; a write to a record or a move carries the ETag the actor reads first.
func (g grants) do(actor, method, path, body string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if method != "GET" && strings.Count(path, "/") >= 2 {
		rec := path
		if method == "POST" {
			rec = path[:strings.LastIndex(path, "/")]
		}
		get := httptest.NewRequest("GET", rec, nil)
		get.Host = "localhost"
		w := httptest.NewRecorder()
		g.app.ServeHTTP(w, get.WithContext(z0.WithActor(req.Context(), actor)))
		req.Header.Set("If-Match", w.Header().Get("ETag"))
	}
	w := httptest.NewRecorder()
	g.app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), actor)))
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func (g grants) must(code int, actor, method, path, body string) map[string]any {
	g.t.Helper()
	c, m := g.do(actor, method, path, body)
	if c != code {
		g.t.Fatalf("%s %s as %s: %d %v, want %d", method, path, actor, c, m, code)
	}
	return m
}

func (g grants) grant(actor, doc, grantee, parent string) string {
	g.t.Helper()
	body := `{"doc_id":"` + doc + `","grantee":"` + grantee + `"`
	if parent != "" {
		body += `,"parent_id":"` + parent + `"`
	}
	id, _ := g.must(201, actor, "POST", "/grants", body+`}`)["id"].(string)
	return id
}

// TestRevokeCutsChildGrants: ann grants her doc to bob, bob grants it on to carol; after ann revokes bob's grant neither bob's nor carol's
// (the child, by path) admits any more, while dan, granted by ann directly, still reads it.
func TestRevokeCutsChildGrants(t *testing.T) {
	t.Parallel()
	g := newGrants(t)
	doc, _ := g.must(201, "ann", "POST", "/docs", `{"title":"plan"}`)["id"].(string)
	bob := g.grant("ann", doc, "bob", "")
	g.grant("bob", doc, "carol", bob)
	g.grant("ann", doc, "dan", "")
	for _, who := range []string{"ann", "bob", "carol", "dan"} {
		g.must(200, who, "GET", "/docs/"+doc, "")
	}
	if c, m := g.do("carol", "GET", "/docs/"+doc, ""); c != 200 {
		t.Fatalf("carol before the revoke: %d %v", c, m)
	}
	g.must(200, "ann", "POST", "/grants/"+bob+"/revoke", `{}`)
	for _, who := range []string{"bob", "carol"} {
		if c, m := g.do(who, "GET", "/docs/"+doc, ""); c != 404 {
			t.Errorf("%s after the revoke: %d %v", who, c, m)
		}
		if _, m := g.do(who, "GET", "/docs", ""); len(m["items"].([]any)) != 0 {
			t.Errorf("%s lists after the revoke: %v", who, m)
		}
	}
	g.must(200, "dan", "GET", "/docs/"+doc, "")
	if c, _ := g.do("carol", "POST", "/grants", `{"doc_id":"`+doc+`","grantee":"eve","parent_id":"`+bob+`"}`); c != 403 {
		t.Errorf("a grant made from a revoked one: %d", c)
	}
}

// TestGrantDeleteRefused: a grant is revoked, never deleted: a delete and a restore of one are refused by the deny row, even for who made it.
func TestGrantDeleteRefused(t *testing.T) {
	t.Parallel()
	g := newGrants(t)
	doc, _ := g.must(201, "ann", "POST", "/docs", `{"title":"plan"}`)["id"].(string)
	id := g.grant("ann", doc, "bob", "")
	for _, c := range []struct{ method, path string }{{"DELETE", "/grants/" + id}, {"POST", "/grants/" + id + "/restore"}} {
		if code, m := g.do("ann", c.method, c.path, ""); code != 403 || m["row"] != "never-deleted" {
			t.Errorf("%s %s: %d %v", c.method, c.path, code, m)
		}
	}
	g.must(200, "bob", "GET", "/docs/"+doc, "")
}
