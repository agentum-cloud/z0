package policy_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/policy"
)

// Ann grants her doc to bob, who grants it on to carol; when ann revokes bob's grant, carol's, made from it, goes too.
func Example() {
	pg, drop, err := pgOption("testdata/grants_schema.sql")
	defer drop()
	if err != nil {
		fmt.Println(err)
		return
	}
	app, err := z0.New([]z0.Interface{policy.Doc{}, policy.Grant{}}, pg, z0.WithSeed(policy.Seed))
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Close()
	do := func(actor, method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		if method == "DELETE" || method == "POST" && strings.Count(path, "/") == 3 { // a delete and a move need the ETag of their record
			rec := path
			if method == "POST" {
				rec = path[:strings.LastIndex(path, "/")]
			}
			get := httptest.NewRequest("GET", rec, nil)
			get.Host = "localhost"
			w := httptest.NewRecorder()
			app.ServeHTTP(w, get.WithContext(z0.WithActor(req.Context(), actor)))
			req.Header.Set("If-Match", w.Header().Get("ETag"))
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), actor)))
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}
	_, d := do("ann", "POST", "/docs", `{"title":"plan"}`)
	doc := d["id"].(string)
	code, g := do("ann", "POST", "/grants", `{"doc_id":"`+doc+`","grantee":"bob"}`)
	fmt.Println("ann grants her doc to bob:", code)
	bob := g["id"].(string)
	code, _ = do("bob", "POST", "/grants", `{"doc_id":"`+doc+`","grantee":"carol","parent_id":"`+bob+`"}`)
	fmt.Println("bob grants it on to carol:", code)
	code, _ = do("carol", "POST", "/grants", `{"doc_id":"`+doc+`","grantee":"eve"}`)
	fmt.Println("carol grants it as if she owned it:", code)
	code, _ = do("carol", "GET", "/docs/"+doc, "")
	fmt.Println("carol reads it:", code)
	code, _ = do("ann", "POST", "/grants/"+bob+"/revoke", `{}`)
	fmt.Println("ann revokes bob's grant:", code)
	code, _ = do("carol", "GET", "/docs/"+doc, "")
	fmt.Println("carol reads it:", code)
	code, _ = do("ann", "DELETE", "/grants/"+bob, "")
	fmt.Println("ann deletes the grant:", code)
	// Output:
	// ann grants her doc to bob: 201
	// bob grants it on to carol: 201
	// carol grants it as if she owned it: 403
	// carol reads it: 200
	// ann revokes bob's grant: 200
	// carol reads it: 404
	// ann deletes the grant: 403
}
