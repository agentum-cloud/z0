package outbox_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/outbox"
)

// Three writes of a task, three events, each handled once; the first is answered by a write back, which the handler skips.
func Example() {
	var fx outbox.Effects
	app, err := z0.New([]z0.Interface{outbox.Task{}}, z0.InMemory(), z0.WithHandler(z0.Handler{Name: "task_handler", Func: fx.Handle, Resources: []string{"task"}}))
	if err != nil {
		fmt.Println(err)
		return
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
	for deadline := time.Now().Add(10 * time.Second); status != "seen" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var got struct{ Status string }
		_ = json.Unmarshal([]byte(do("GET", "/tasks/"+rec.ID, "", "")), &got)
		status = got.Status
	}
	fmt.Println("status after the create:", status)
	do("PATCH", "/tasks/"+rec.ID, `{"title":"rewrite"}`, `"2"`)
	do("DELETE", "/tasks/"+rec.ID, "", `"3"`)
	for deadline := time.Now().Add(10 * time.Second); len(fx.Done()) < 3 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	done := fx.Done()
	slices.Sort(done) // the order of delivery is not promised
	fmt.Println(strings.Join(done, "\n"))
	// Output:
	// status after the create: seen
	// create task
	// delete task
	// patch task
}

// A task is its creator's: another user does not see it, and no user is refused.
func TestATaskIsItsCreators(t *testing.T) {
	app, err := z0.New([]z0.Interface{outbox.Task{}}, z0.InMemory())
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
