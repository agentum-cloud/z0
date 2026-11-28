// Package outbox declares tasks whose writes are handed to a handler: it does its effect once per event, though delivery may repeat.
package outbox

import (
	"context"
	"sync"

	"github.com/agentum-cloud/z0"
)

// Task is a resource; every write of it leaves an event.
type Task struct{ z0.Schema }

// Fields lists the fields of a task.
func (Task) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

// Effects is what the handler did. A real handler writes the event id to its own database or sends it as the idempotency key of a provider;
// here it is a set in memory.
type Effects struct {
	mu   sync.Mutex
	seen map[string]string
}

// Handle is the handler to give z0.WithHandler. Delivery is at least once, so a second delivery of the same Event.ID changes nothing. It
// holds ids only: a handler that needs the record reads it through the app.
func (f *Effects) Handle(_ context.Context, e z0.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = map[string]string{}
	}
	if _, done := f.seen[e.ID]; !done {
		f.seen[e.ID] = string(e.Op) + " " + e.Resource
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
