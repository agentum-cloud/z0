package flow_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// A person drafts a change of the policy (the admin may create orders), another approves and activates it, and the answer changes: the people of the
// example are persons, so the lock-out test of the seed was not a fiction.
func TestThePeopleOfTheExampleCanChangeThePolicy(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		const body = `{"number":"PO-7","total":1}`
		if c, out := e.do("ada", "POST", "/orders", body); c != 403 {
			t.Fatalf("ada creates before the change: %d %s", c, out)
		}
		seed, err := os.ReadFile("policy/seed.json")
		if err != nil {
			t.Fatal(err)
		}
		var whole map[string]any
		if err := json.Unmarshal(seed, &whole); err != nil {
			t.Fatal(err)
		}
		orders := whole["tables"].([]any)[0].(map[string]any)
		orders["rows"] = append(orders["rows"].([]any), map[string]any{"key": "admin-creates", "then": map[string]any{"effect": "allow"},
			"when": map[string]any{"all": []any{map[string]any{"field": "$request.action", "eq": "create"}, map[string]any{"field": "$actor.id", "eq": "ada"}}}})
		draft, _ := json.Marshal(map[string]any{"title": "the admin creates", "reason": "a trial", "document": whole})
		c, out := e.do("mona", "POST", "/policy_versions", string(draft))
		var v struct{ ID string }
		if c != 201 || json.Unmarshal([]byte(out), &v) != nil {
			t.Fatalf("draft: %d %s", c, out)
		}
		move := func(who, name string) int {
			req := httptest.NewRequest("GET", "/policy_versions/"+v.ID, nil)
			req.Host = "localhost"
			req.Header.Set("Authorization", "Bearer "+who)
			w := httptest.NewRecorder()
			e.app.ServeHTTP(w, req)
			body := `{}`
			if name == "activate" {
				body = `{"acknowledge":["widens"]}` // the trial widens who creates: the person who activates acknowledges it
			}
			c, out := e.do(who, "POST", "/policy_versions/"+v.ID+"/"+name, body, "If-Match", w.Header().Get("ETag"))
			if c != 200 {
				t.Logf("%s: %s", name, out)
			}
			return c
		}
		if c := move("mona", "check"); c != 200 {
			t.Fatalf("check: %d", c)
		}
		if c, out := e.do("ada", "POST", "/policy_approvals", `{"policy_version_id":"`+v.ID+`","reason":"read it"}`); c != 201 {
			t.Fatalf("approve: %d %s", c, out)
		}
		if c := move("ada", "activate"); c != 200 {
			t.Fatalf("activate: %d", c)
		}
		if c, out := e.do("ada", "POST", "/orders", body); c != 201 || !strings.Contains(out, "PO-7") {
			t.Errorf("ada creates after the change: %d %s", c, out)
		}
	})
}
