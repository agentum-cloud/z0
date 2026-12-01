// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// Event is what a write did, handed to the handler of [WithHandler]. It holds ids and metadata, never the record's data: the
// handler reads the record if it needs it. Delivery is at least once, so the handler does each step of its effect once per ID.
//
// Build an Event with keyed literals only, and do not compare Events with ==: the struct is not comparable on purpose, so a member
// that is (later) a slice or a map is no breaking change; compare ID. Its members: ID is the message's id, stable across
// redeliveries (key each step of an effect by it, ID:handler:step); Resource is the resource name; RecordID the id of the record the
// write touched; Op is OpCreate, OpUpdate, OpPatch, OpDelete or OpRestore; Version the record's version after the write; Actor who
// wrote, "" when no actor; At when the write was made; Move the name of the declared move the write was ([Move]), "" when it was
// none (Experimental); RequestID the id of the request that made the write, the one the answer carried in X-Request-Id, "" for a
// write that came from no request (Experimental).
type Event = model.Event

// callHandler calls h; a panic is its error, so a handler that panics does not keep the next ones from running.
func callHandler(ctx context.Context, h Handler, api http.Handler, e Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the handler panicked: %v", p)
		}
		if err != nil {
			err = fmt.Errorf("handler %s: %w", h.Name, err)
		}
	}()
	return h.Func(ctx, api, e)
}

// handlerGrace is how long a stopping App waits for the handler in flight; after it the message stays claimed, and its lease ends.
var handlerGrace = 30 * time.Second

// tuneOutbox, when a test sets it, adjusts the runner (its lease and poll) before it starts.
var tuneOutbox func(*outbox.Runner)

// Handler is one reaction to the writes of an app, given to [WithHandler] (Experimental). Fields may be added: build it with field names.
type Handler struct {
	// Name identifies the handler: required, unique among the handlers of the app, and of the form [a-z][a-z0-9_]* with at most 40
	// characters. It is in the log line of a failing delivery, and it is the <Name> of a step key, Event.ID:<Name>:<step>.
	Name string
	// Func is called once per [Event] of Resources, at least once: see [WithHandler]. A nil Func is refused.
	Func func(ctx context.Context, api http.Handler, e Event) error
	// Resources are the resources whose writes this handler is for; every resource when empty.
	Resources []string
}

var handlerName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// handlerFault is why the handlers are refused, nil when none is: a nil Func, a Name that is not allowed or is used twice.
func (c config) handlerFault() error {
	seen := map[string]bool{}
	for i, h := range c.handlers {
		switch {
		case h.Func == nil:
			who := fmt.Sprintf("handler %d", i+1)
			if h.Name != "" {
				who = fmt.Sprintf("handler %q", h.Name)
			}
			return fmt.Errorf("WithHandler is given a nil Func (%s)", who)
		case h.Name == "":
			return fmt.Errorf("WithHandler: the Name of handler %d is required", i+1)
		case !handlerName.MatchString(h.Name):
			return fmt.Errorf("WithHandler: the Name %q of handler %d must match [a-z][a-z0-9_]* and have at most 40 characters", h.Name, i+1)
		case seen[h.Name]:
			return fmt.Errorf("WithHandler: the Name %q is given to two handlers", h.Name)
		}
		seen[h.Name] = true
	}
	return nil
}

// handlerFor is the resources whose writes leave an event: every one when a handler is for every one, else the names of all.
func (c config) handlerFor() []string {
	var all []string
	for _, h := range c.handlers {
		if len(h.Resources) == 0 {
			return nil
		}
		all = append(all, h.Resources...)
	}
	return all
}
