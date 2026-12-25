package outbox_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/outbox"
	"github.com/agentum-cloud/z0/pgtest"
)

// Three writes of a task, three events, each handled once; the first is answered by a write back, which the handler skips.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestTheExampleOfTheDoc(t *testing.T) {
	var fx outbox.Effects
	database(t) // a PostgreSQL: the policy of the example is read from its seed, and the seed needs one (skipped when none answers)
	schemas, err := outbox.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, append(outbox.Options(), withHandler(z0.Handler{Name: "task_handler", Func: fx.Handle, Resources: []string{"task"}}))...)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	do := func(method, path, body, version string) string {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		if version != "" {
			req.Header.Set("If-Match", version)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), "ann")))
		return w.Body.String()
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(do("POST", "/tasks", `{"title":"write"}`, "")), &rec)
	var status string
	for deadline := time.Now().Add(pgtest.Patience); status != "seen" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var got struct{ Status string }
		_ = json.Unmarshal([]byte(do("GET", "/tasks/"+rec.ID, "", "")), &got)
		status = got.Status
	}
	lines := []string{"status after the create: " + status}
	do("PATCH", "/tasks/"+rec.ID, `{"title":"rewrite"}`, `"2"`)
	do("DELETE", "/tasks/"+rec.ID, "", `"3"`)
	for deadline := time.Now().Add(pgtest.Patience); len(fx.Done()) < 3 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	done := fx.Done()
	slices.Sort(done) // the order of delivery is not promised
	lines = append(lines, done...)
	// the output the page shows is the comment below, read from this file
	src, err := os.ReadFile("example_test.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)// Output:\n(.*?)\n}\n").FindSubmatch(src)
	if m == nil {
		t.Fatal("no Output comment")
	}
	if want := regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(string(m[1]), ""); strings.Join(lines, "\n") != want {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), want)
	}
	// Output:
	// status after the create: seen
	// create task
	// delete task
	// patch task
}

// A task is its creator's: another user does not see it, and no user is refused.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestATaskIsItsCreators(t *testing.T) {
	database(t)
	schemas, err := outbox.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, outbox.Options()...)
	if err != nil {
		t.Fatal(err)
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
	if st, _ := do("", "GET", "/tasks", ""); st != 403 {
		t.Errorf("no user: %d", st)
	}
	st, body := do("ann", "POST", "/tasks", `{"title":"write"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); st != 201 || err != nil {
		t.Fatalf("create: %d %s", st, body)
	}
	if st, _ := do("bob", "GET", "/tasks/"+rec.ID, ""); st != 404 {
		t.Errorf("another user: %d", st)
	}
	if st, _ := do(outbox.Bot, "GET", "/tasks/"+rec.ID, ""); st != 200 {
		t.Errorf("the handler's actor: %d", st)
	}
}

// A person drafts a new version of a table (everyone reads tasks), another activates it, and the answers change: the owners of the app
// can change it once the app has a login that makes them persons (the package wires none; this test gives it one).
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestTheTestPeopleCanChangeThePolicy(t *testing.T) {
	base := newApp(t)
	if c, out := call(t, base, "ann", "POST", "/tasks", `{"title":"write"}`); c != 201 {
		t.Fatalf("create: %d %s", c, out)
	}
	if got := visible(t, base, "bob", "tasks", "title"); got != "" {
		t.Fatalf("bob sees %q before the change", got)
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
	table := tables[slices.IndexFunc(tables, func(e seeded) bool { return e.Resource == "task" })].Table
	table["rows"] = append(table["rows"].([]any), map[string]any{"key": "read", "then": map[string]any{"effect": "allow"}, "when": map[string]any{"field": "$request.action", "in": []any{"get", "list"}}})
	var found struct{ Items []struct{ ID string } }
	if c, out := call(t, base, "ann", "GET", "/decisions?resource=task", ""); c != 200 || json.Unmarshal([]byte(out), &found) != nil || len(found.Items) != 1 {
		t.Fatalf("the decision of task: %d %s", c, out)
	}
	draft, _ := json.Marshal(map[string]any{"decision_id": found.Items[0].ID, "reason": "a test", "table": table})
	c, out := call(t, base, "ann", "POST", "/decision_versions", string(draft))
	var v struct{ ID string }
	if c != 201 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatalf("draft: %d %s", c, out)
	}
	move := func(who, name string) int {
		r, _ := http.NewRequest("GET", base+"/decisions/"+found.Items[0].ID, nil)
		r.Header.Set("Authorization", "Bearer "+who)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		body := `{"active_version_id":"` + v.ID + `"}`
		req, _ := http.NewRequest("POST", base+"/decisions/"+found.Items[0].ID+"/"+name, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+who)
		req.Header.Set("If-Match", resp.Header.Get("ETag"))
		resp2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp2.Body.Close()
		return resp2.StatusCode
	}
	if c := move("bob", "activate"); c != 200 {
		t.Fatalf("activate: %d", c)
	}
	if got := visible(t, base, "bob", "tasks", "title"); got != "write" {
		t.Errorf("bob sees %q after the change, want the task", got)
	}
}
