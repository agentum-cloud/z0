package z0

import (
	"context"
	"net/http"
	"time"
)

// systemFields are added to every resource by z0. The Store sets them, the
// client cannot write them, and a resource cannot declare a field of the same name.
var systemFields = []struct {
	name   string
	schema map[string]any
	sql    string // the column definition after the name
}{
	{"id", map[string]any{"type": "string", "format": "uuid"}, "uuid PRIMARY KEY"},
	{"created_at", map[string]any{"type": "string", "format": "date-time"}, "timestamptz NOT NULL"},
	{"updated_at", map[string]any{"type": "string", "format": "date-time"}, "timestamptz NOT NULL"},
	{"created_by", map[string]any{"type": "string"}, "text"},
	{"updated_by", map[string]any{"type": "string"}, "text"},
	{"deleted_at", map[string]any{"type": "string", "format": "date-time"}, "timestamptz"},
	{"deleted_by", map[string]any{"type": "string"}, "text"},
}

func isSystem(name string) bool {
	for _, f := range systemFields {
		if f.name == name {
			return true
		}
	}
	return false
}

// stripSystem removes the system fields a client sent; they are read-only.
func stripSystem(rec Record) {
	for _, f := range systemFields {
		delete(rec, f.name)
	}
}

// Stamp says who changed a record and when; the Store writes it into the system fields.
type Stamp struct {
	At time.Time
	By string // "" when the request has no actor
}

type actorKey struct{}

// WithActor returns a context that names who is acting, for created_by,
// updated_by and deleted_by. Authentication middleware calls it.
func WithActor(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, actorKey{}, id)
}

func stampOf(req *http.Request) Stamp {
	by, _ := req.Context().Value(actorKey{}).(string)
	return Stamp{At: time.Now(), By: by}
}

// set writes prefix_at and prefix_by ("created", "updated", "deleted") into rec.
func (s Stamp) set(rec Record, prefix string) {
	rec[prefix+"_at"] = s.At.UTC().Format(time.RFC3339Nano)
	if s.By != "" {
		rec[prefix+"_by"] = s.By
	} else {
		delete(rec, prefix+"_by")
	}
}
