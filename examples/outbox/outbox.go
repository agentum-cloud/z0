// Package outbox declares tasks whose writes are handed to a handler: it does its effect once per event, though delivery may repeat.
package outbox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0"
)

// Task is a resource; every write of it leaves an event. Who may read and change a task is data, which an owner puts in force: in the tests a
// signed-in actor reads and changes the tasks they created, and the handler's write-back acts as Bot, which has no tasks of its own, so a row lets Bot act on every task.
type Task struct{ z0.Schema }

// Fields lists the fields of a task.
func (Task) Fields() []z0.Field {
	return []z0.Field{z0.String("title").MaxLen(200), z0.String("status").Optional().MaxLen(20)}
}

// Bot is the actor of the handler's own writes. The handler has no standing of its own: a policy decides what this id may do.
const Bot = "tasks-bot"

// Effects is what the handler did. A real handler writes the key of each step to its own database, and sends it as the idempotency key
// of a provider; here it is a set in memory.
type Effects struct {
	mu   sync.Mutex
	seen map[string]string
}

// Handle is the handler to give z0.WithPlugin(z0.Plugin{Name: "task_handler", Handler: z0.Handler{Func: fx.Handle, Resources: []string{"task"}}}). Delivery is at least once, so a second delivery of the same
// Event.ID changes nothing: its effect here is a write back to the task through api, as Bot, with the key of the step
// (Event.ID:task_handler:step) as the Idempotency-Key, so the write-back is made once however often the event comes. The event holds
// ids only: a handler that needs the record reads it through api.
func (f *Effects) Handle(ctx context.Context, api http.Handler, e z0.Event) error {
	if e.Actor == Bot { // the write-back below leaves an event too: a handler that answered it would write for ever
		return nil
	}
	if e.Op == z0.OpCreate {
		req := httptest.NewRequestWithContext(z0.WithAuthority(ctx, z0.As(z0.Principal{Actor: Bot})), "PATCH", "/tasks/"+e.RecordID, strings.NewReader(`{"status":"seen"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, e.Version))
		req.Header.Set("Idempotency-Key", e.ID+":tasks:1") // step 1 of the handler "tasks"
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		// 412: the record moved on, as it does when this delivery is a late repeat after the 24 hours the key is kept: done
		if w.Code/100 != 2 && w.Code != http.StatusPreconditionFailed {
			return fmt.Errorf("write back: %d %s", w.Code, w.Body)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = map[string]string{}
	}
	if key := e.ID + ":tasks:2"; f.seen[key] == "" { // step 2: the record of your own, keyed the same way
		f.seen[key] = string(e.Op) + " " + e.Resource
	}
	return nil
}

// Done lists what was done, one entry per event.
func (f *Effects) Done() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, v := range f.seen {
		out = append(out, v)
	}
	return out
}
