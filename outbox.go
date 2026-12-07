// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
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
// write that came from no request (Experimental); Attempt which delivery of this event to this handler it is, 1 for the first: a
// failure counts, a [RetryAt] does not (Experimental).
//
// json.Marshal writes an Event in the JSON format of CloudEvents 1.0, and its method Type is the type attribute,
// <Resource>.<Move, else Op> (both Experimental; docs/outbox.md). z0 does not read it back: json.Unmarshal into an Event is an error.
type Event = model.Event

type appKey struct{}

// Wrote leaves the outbox rows of a write that a module made with its own SQL on a resource's table, in tx, the transaction of that write, so
// that the handlers of the app hear it as they hear a write of core (Experimental, PostgreSQL only). It does for tx what core does after the
// row of its own write: it runs the Match of each handler of req.Resource and inserts the rows of the ones that select the write, with one
// statement, which is issued whatever the Matches answer (so the time a write takes tells nothing of them) and is the only one. The rows are
// seen after tx commits and are gone when it rolls back; a module that retries tx (a 40001) calls Wrote again inside the retried function.
//
// ctx is the context of a request of the app, or one derived from it (a handler's, a public path's): any other is an error, and so is a
// resource the app does not have, an Op that is not a write (OpCreate, OpUpdate, OpPatch, OpDelete, OpRestore), a record that tx does not
// hold, and an Old whose id or version is not that of the record before the write (the version of New, less one; a create has no Old). An
// app with no handler for the resource gets nil and nothing is written.
//
// The module names the Resource, the Op, the record (the id in Old, or in New for a create) and Old (the record before, as the store returns
// a record), and the Actor when ctx has none (then it is a person: a signup). Core takes everything else itself: New is read from tx by id,
// whatever req.New holds; Old keeps the declared and system fields only; the request id, the actor of ctx, Via, Kind, Internal, Handler, Move
// and At (the row's updated_at, its deleted_at for a delete) are core's, and Outer, Writers and IncludeDeleted are empty. Match is
// handed the request as for a write of core (docs/outbox.md). A handler whose Match panics (or answers a tag that cannot be kept) gets no row,
// is logged once as for core, and does not fail Wrote; the other handlers keep theirs.
func Wrote(ctx context.Context, tx pgx.Tx, req Request) error {
	r, wtx, err := wroteOf(ctx, tx, req, "Wrote")
	if err != nil {
		return err
	}
	return engine.Wrote(ctx, wtx, r, req)
}

// PadWrote is Wrote for a write that is not made, so that a module can answer the same, to the statement, whether it wrote or not
// (Experimental, PostgreSQL only): a sign-up of a taken address calls it with the request it gives Wrote for a new one. It reads the record of
// a made-up id, runs the Match of each handler of req.Resource on a record made of req.New (a new id, version 1, the instant of the request)
// exactly as Wrote does, so what a Match reads it reads here too, and issues the statement of the rows with none: nothing is written, nothing
// is left in the outbox. A handler whose Match panics is logged once, as for Wrote. The errors of Wrote are its errors too, and only a create
// (OpCreate) is padded.
func PadWrote(ctx context.Context, tx pgx.Tx, req Request) error {
	r, wtx, err := wroteOf(ctx, tx, req, "PadWrote")
	if err != nil {
		return err
	}
	return engine.PadWrote(ctx, wtx, r, req)
}

// wroteOf is what Wrote and PadWrote share: the resource of req and tx as the store's, or the error of the call named who.
func wroteOf(ctx context.Context, tx pgx.Tx, req Request, who string) (model.Resource, model.Tx, error) {
	a, _ := ctx.Value(appKey{}).(*App)
	if a == nil || model.IsQuestion(ctx) {
		return model.Resource{}, nil, fmt.Errorf("z0.%s: the context is not one of a request of an app (a module's own write needs the context its handler was given)", who)
	}
	r, ok := a.peers[req.Resource]
	if !ok {
		return model.Resource{}, nil, fmt.Errorf("z0.%s: the app has no resource %q", who, req.Resource)
	}
	st, ok := a.store.(*postgres.Store)
	if !ok {
		return model.Resource{}, nil, fmt.Errorf("z0.%s: the app does not run on PostgreSQL", who)
	}
	r.Peers = a.peers // the Reader a Match gets (the flow engine's reads of versions and waits) names every resource of the app
	return r, st.Wrap(ctx, tx), nil
}

// callHandler calls h; a panic is its error, so a handler that panics does not keep the next ones from running.
func callHandler(ctx context.Context, h Handler, api http.Handler, e Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the handler panicked (%T)", p) // the type, never the value, which may hold the app's data: the error is logged and stored in last_error
		}
		if err != nil {
			err = fmt.Errorf("handler %s: %w", h.Name, err)
		}
	}()
	return h.Func(ctx, api, e)
}

// handlerGrace is how long a stopping App waits for the handler in flight; after it the message stays claimed, and its lease ends. A test
// can shorten it (atomic: the runners of an app another test started go on reading it).
var handlerGrace = tunable{def: 30 * time.Second}

// tuneOutbox, when a test sets it, adjusts the runner (its lease and poll) before it starts. Atomic, like handlerGrace.
var tuneOutbox atomic.Pointer[func(*outbox.Runner)]

// Handler is one reaction to the writes of an app, given to [WithHandler] (Experimental). Fields may be added: build it with field names.
type Handler struct {
	// Name identifies the handler: required, unique among the handlers of the app, and of the form [a-z][a-z0-9_]* with at most 40
	// characters. It is in the log line of a failing delivery, and it is the <Name> of a step key, Event.ID:<Name>:<step>.
	Name string
	// Func is called once per [Event] of Resources, at least once: see [WithHandler]. A nil Func is refused.
	Func func(ctx context.Context, api http.Handler, e Event) error
	// Resources are the resources whose writes this handler is for; every resource when empty.
	Resources []string
	// Match, when set, chooses the writes this handler gets (Experimental). It is called when a write is made, inside its transaction,
	// with the [Request] of the write: Resource, Op, Move, Actor, At, ID, Writers, Outer and Internal, and Old (the record before, nil for a
	// create) and New (the record after, nil for a delete; on a restore the restored record, where a Rule gets no New), both without
	// their Secret fields. It returns the tags this write carries for the handler, in [Event.Tags]; no tag, and the
	// write leaves no row for this handler. A nil Match gives the handler every
	// write of its Resources, with no tags. Match must be a pure function of its argument and of what it reads through
	// [ReaderFrom](ctx), the read-only raw reader of the write's own transaction (docs/outbox.md); it is cheap (it runs on every retry of the
	// write) and does no other I/O: no other database, no cache, no clock. A panic in it fails the write. Tags are stored as
	// plain text: never put a Secret in one.
	Match func(ctx context.Context, r Request) []string
	// Runners is how many deliveries of this handler may run at once: 0 means 1, at most maxRunners (Experimental). Each runner claims
	// only this handler's rows, so a slow handler never delays another.
	Runners int
	// Lease is how long the handler may take for one delivery, its context's deadline: 0 means 60 seconds, at least a second and at
	// most an hour (Experimental). After it another runner may deliver the same row again.
	Lease time.Duration
	// Attempts is how many times a message is handed to this handler before it is dead: 0 means 10, from 1 to 100 (Experimental). A
	// handler that calls a payment provider may want 3, one that sends a mail 20. A [RetryAt] wait is not an attempt, and a dead row
	// stays dead until it is run again by hand (docs/outbox.md).
	Attempts int
}

// maxRunners and the bounds of a Handler's Lease and Attempts.
const (
	maxRunners  = 16
	minLease    = time.Second
	maxLease    = time.Hour
	maxAttempts = 100
)

// RetryAt is the error a [Handler] returns, wrapped or not, to be called again for the same event at or after t (Experimental). It
// gives the attempt back: nothing is logged at error and the event never gets nearer to dead by waiting, so a handler that
// answers RetryAt for ever is never dead and counts its own waits. A t in the past means now. Returned by a call whose lease has
// ended it changes nothing.
func RetryAt(t time.Time) error { return &outbox.WaitError{At: t} }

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
		case h.Name == fl.HandlerName && (c.flow == nil || i != len(c.handlers)-1): // the engine's handler is the last, made by newConfig
			return fmt.Errorf("WithHandler: the Name %q is the flow engine's own: take another", h.Name)
		case seen[h.Name]:
			return fmt.Errorf("WithHandler: the Name %q is given to two handlers", h.Name)
		case c.isModule(h.Name):
			return fmt.Errorf("WithHandler: the Name %q is a module's (WithModule): a mark names one", h.Name)
		case h.Runners < 0 || h.Runners > maxRunners:
			return fmt.Errorf("WithHandler: the Runners %d of handler %q must be from 0 (one) to %d", h.Runners, h.Name, maxRunners)
		case h.Lease != 0 && (h.Lease < minLease || h.Lease > maxLease):
			return fmt.Errorf("WithHandler: the Lease %s of handler %q must be 0 (60 seconds) or from %s to %s", h.Lease, h.Name, minLease, maxLease)
		case h.Attempts < 0 || h.Attempts > maxAttempts:
			return fmt.Errorf("WithHandler: Attempts %d of handler %q must be 1 to %d (0 means %d)", h.Attempts, h.Name, maxAttempts, outbox.MaxAttempts)
		}
		seen[h.Name] = true
	}
	return nil
}

// outboxHandlers are the handlers as the outbox knows them: the resource names of each (every resource when empty).
func (c config) outboxHandlers() []model.OutboxHandler {
	hs := make([]model.OutboxHandler, len(c.handlers))
	for i, h := range c.handlers {
		hs[i] = model.OutboxHandler{Name: h.Name, Resources: h.Resources, Match: h.Match}
	}
	return hs
}
