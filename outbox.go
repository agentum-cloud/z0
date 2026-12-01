// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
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

// startOutbox starts the runner of c's handlers over s, if there are any, and returns what stops it: it tells the runner to stop,
// waits for the handler in flight for handlerGrace, and returns. A handler gets api, the API of the app without the Host check,
// the deadline and the middleware, and a context that carries no actor and is bounded by the lease.
func startOutbox(s model.Store, api http.Handler, c config) (stop func()) {
	if len(c.handlers) == 0 {
		return func() {}
	}
	r := outbox.New(s, func(ctx context.Context, m model.Message) error {
		e := m.Event
		var errs []error
		for _, h := range c.handlers {
			if len(h.Resources) == 0 || slices.Contains(h.Resources, e.Resource) {
				errs = append(errs, callHandler(ctx, h, api, e))
			}
		}
		return errors.Join(errs...) // all of them ran: the message is delivered again to every one when any failed
	})
	if c.tune != nil {
		c.tune(r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(handlerGrace):
			slog.Warn("outbox: the handler did not end in time; its message stays claimed until the lease ends")
		}
	}
}
