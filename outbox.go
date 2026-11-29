// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// Event is what a write did, handed to the handler of [WithHandler]. It holds ids and metadata, never the record's data: the
// handler reads the record if it needs it. Delivery is at least once, so the handler does its effect once per ID.
//
// Build an Event with keyed literals only, and do not compare Events with ==: the struct is not comparable on purpose, so a member
// that is (later) a slice or a map is no breaking change; compare ID.
type Event struct {
	_        [0]func() // makes Event not comparable
	ID       string    // the message's id, stable across redeliveries: deduplicate by it
	Resource string    // the resource name
	RecordID string    // the id of the record the write touched
	Op       Op        // OpCreate, OpUpdate, OpPatch, OpDelete or OpRestore
	Version  int64     // the record's version after the write
	Actor    string    // who wrote, "" when no actor
	At       time.Time // when the write was made
}

// handlerGrace is how long a stopping App waits for the handler in flight; after it the message stays claimed, and its lease ends.
var handlerGrace = 30 * time.Second

// startOutbox starts the runner of c's handler over s, if there is one, and returns what stops it: it tells the runner to stop,
// waits for the handler in flight for handlerGrace, and returns. The handler gets api, the API of the app without the Host check,
// the deadline and the middleware, and a context that carries no actor and is bounded by the lease.
func startOutbox(s model.Store, api http.Handler, c config) (stop func()) {
	if c.handler == nil {
		return func() {}
	}
	r := outbox.New(s, func(ctx context.Context, m model.Message) error {
		return c.handler(ctx, api, Event{ID: m.ID, Resource: m.Resource, RecordID: m.RecordID, Op: Op(m.Op), Version: m.Version, Actor: m.Actor, At: m.At})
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
