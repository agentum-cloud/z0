package policy_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/policy"
)

// Alice is a member of team a, bob of team b: each sees only the documents of their own team.
func Example() {
	app, err := z0.New([]z0.Interface{policy.Team{}, policy.Member{}, policy.Doc{}, policy.Note{}}, z0.InMemory())
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Close()
	do := func(actor, method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), actor)))
		return w.Code, w.Body.String()
	}
	id := func(actor, path, body string) string {
		_, b := do(actor, "POST", path, body)
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(b), &rec)
		return rec.ID
	}
	a, b := id("admin", "/teams", `{"name":"a"}`), id("admin", "/teams", `{"name":"b"}`)
	id("admin", "/members", `{"user":"alice","team_id":"`+a+`"}`)
	id("admin", "/members", `{"user":"bob","team_id":"`+b+`"}`)

	code, doc := do("alice", "POST", "/docs", `{"title":"plan","team_id":"`+a+`"}`)
	fmt.Println("alice creates a doc of team a:", code)
	code, _ = do("alice", "POST", "/docs", `{"title":"plan","team_id":"`+b+`"}`)
	fmt.Println("alice creates a doc of team b:", code)
	_, list := do("alice", "GET", "/docs", "")
	fmt.Println("alice lists:", strings.Count(list, `"title"`))
	_, list = do("bob", "GET", "/docs", "")
	fmt.Println("bob lists:", strings.Count(list, `"title"`))
	code, _ = do("carol", "GET", "/docs", "")
	fmt.Println("carol, in no team, lists:", code)
	fmt.Println("the hook set the author:", strings.Contains(doc, `"author":"alice"`))
	code, _ = do("alice", "POST", "/docs", `{"title":" ","team_id":"`+a+`"}`)
	fmt.Println("alice creates a doc with a blank title:", code)
	id("alice", "/notes", `{"title":"mine","owner":"alice"}`)
	id("alice", "/notes", `{"title":"for all","owner":"alice","shared":true}`)
	_, list = do("alice", "GET", "/notes", "")
	fmt.Println("alice lists her notes:", strings.Count(list, `"title"`))
	_, list = do("bob", "GET", "/notes", "")
	fmt.Println("bob lists the shared one only:", strings.Count(list, `"title"`))
	// Output:
	// alice creates a doc of team a: 201
	// alice creates a doc of team b: 403
	// alice lists: 1
	// bob lists: 0
	// carol, in no team, lists: 403
	// the hook set the author: true
	// alice creates a doc with a blank title: 422
	// alice lists her notes: 2
	// bob lists the shared one only: 1
}
