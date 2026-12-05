package flow_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

// A person drafts a new version of the table of orders (the admin may create orders), another approves and activates it, and the answer changes:
// the owners of the example are persons, so the example can change its policy.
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
		type seeded struct {
			Resource string
			Table    map[string]any
		}
		var tables []seeded
		if err := json.Unmarshal(seed, &tables); err != nil {
			t.Fatal(err)
		}
		table := tables[slices.IndexFunc(tables, func(e seeded) bool { return e.Resource == "order" })].Table
		table["rows"] = append(table["rows"].([]any), map[string]any{"key": "admin-creates", "then": map[string]any{"effect": "allow"},
			"when": map[string]any{"all": []any{map[string]any{"field": "$request.action", "eq": "create"}, map[string]any{"field": "$actor.id", "eq": "ada"}}}})
		var found struct{ Items []struct{ ID string } }
		if c, out := e.do("mona", "GET", "/decisions?resource=order", ""); c != 200 || json.Unmarshal([]byte(out), &found) != nil || len(found.Items) != 1 {
			t.Fatalf("the decision of order: %d %s", c, out)
		}
		draft, _ := json.Marshal(map[string]any{"decision_id": found.Items[0].ID, "reason": "a trial", "table": table})
		c, out := e.do("mona", "POST", "/decision_versions", string(draft))
		var v struct{ ID string }
		if c != 201 || json.Unmarshal([]byte(out), &v) != nil {
			t.Fatalf("draft: %d %s", c, out)
		}
		if c, out := e.do("ada", "POST", "/decision_approvals", `{"decision_version_id":"`+v.ID+`","record_version":1,"reason":"read it"}`); c != 201 {
			t.Fatalf("approve: %d %s", c, out)
		}
		req := httptest.NewRequest("GET", "/decision_versions/"+v.ID, nil)
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer ada")
		w := httptest.NewRecorder()
		e.app.ServeHTTP(w, req)
		if c, out := e.do("ada", "POST", "/decision_versions/"+v.ID+"/activate", `{}`, "If-Match", w.Header().Get("ETag")); c != 200 {
			t.Fatalf("activate: %d %s", c, out)
		}
		if c, out := e.do("ada", "POST", "/orders", body); c != 201 || !strings.Contains(out, "PO-7") {
			t.Errorf("ada creates after the change: %d %s", c, out)
		}
	})
}
