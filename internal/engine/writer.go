// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"

	"github.com/agentum-cloud/z0/internal/model"
)

const (
	maxDepth = 4    // the writes a hook asks for may nest this deep below the client's write: an invoice, its line, a balance, one spare
	maxInner = 1000 // the writes the hooks of one client write may ask for, all levels together
)

type (
	chainKey struct{}
	queueKey struct{}
	depthKey struct{}
	outerKey struct{}
)

// chain is what one client write and every write below it share: the records written on it and the writes asked for so far.
type chain struct {
	total int
	seen  map[[2]string]bool
}

// A capKind is the reason a write of a chain is refused: capNone when it is counted and may be made.
type capKind int

const (
	capNone capKind = iota
	capSeen         // the chain already wrote this record
	capDeep         // a write below depth maxDepth
	capMany         // maxInner writes made
)

// take counts one write of the record (resource, id) at depth below the client's write against the caps of the chain, the one rule of
// the Writer of a hook and of a [Direct]: a record once, at most maxDepth levels, at most maxInner writes.
func (c *chain) take(resource, id string, depth int) capKind {
	switch {
	case c.seen[[2]string{resource, id}]:
		return capSeen
	case depth+1 > maxDepth:
		return capDeep
	case c.total >= maxInner:
		return capMany
	}
	c.seen[[2]string{resource, id}] = true
	c.total++
	return capNone
}

// queue holds the writes the hook of one write asked for: they run after that write is stored (see runQueue).
type queue struct {
	by    model.Stamp
	chain *chain
	depth int // 0 for the client's write
	runs  []func(ctx context.Context, tx model.Tx) error
}

// begin is the start of every write: the chain (made by the client's write, kept by the writes below it) and a queue of its own.
func begin(ctx context.Context, by model.Stamp) context.Context {
	c, _ := ctx.Value(chainKey{}).(*chain)
	if c == nil {
		c = &chain{seen: map[[2]string]bool{}}
		ctx = context.WithValue(ctx, chainKey{}, c)
	}
	d, _ := ctx.Value(depthKey{}).(int)
	return context.WithValue(ctx, queueKey{}, &queue{by: by, chain: c, depth: d})
}

// hookWriter is the Writer of one hook call: valid until the hook returns. It queues; the first fault is kept, so that the write
// fails whatever the hook does with the error it gets.
type hookWriter struct {
	ctx   context.Context
	q     *queue
	peers map[string]model.Resource
	mu    sync.Mutex // the hook may use its Writer from goroutines: add and close take it
	done  bool
	fault error
}

// close ends the Writer: the writes in flight finish, every later one answers ErrNoWriter.
func (w *hookWriter) close() {
	w.mu.Lock()
	w.done = true
	w.mu.Unlock()
}

func (w *hookWriter) refuse(msg string, args ...any) error {
	slog.ErrorContext(w.ctx, "z0: "+msg, args...)
	w.fault = &HookRefusal{Msg: msg, fault: true}
	return w.fault
}

// add queues one write of the resource. prep checks and completes the body, and says the id the write is to; run does the write
// through the operation a client's write goes through.
func (w *hookWriter) add(resource, id string, prep func(r model.Resource) (string, error), run func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (bool, error)) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done {
		return "", model.ErrNoWriter
	}
	if w.fault != nil {
		return "", w.fault
	}
	r, ok := w.peers[resource]
	if !ok {
		return "", w.refuse("the hook wrote to a resource the app does not have", "resource", resource)
	}
	r.Peers = w.peers
	if prep != nil {
		var err error
		if id, err = prep(r); err != nil {
			_ = w.refuse("the hook wrote an invalid "+resource, "error", err)
			return "", err
		}
	}
	id = model.CanonicalID(id)
	switch w.q.chain.take(resource, id, w.q.depth) {
	case capSeen:
		return "", w.refuse("the hook wrote a record this write already wrote", "resource", resource, "id", id)
	case capDeep:
		return "", w.refuse("the writes of the hooks are nested too deep", "resource", resource)
	case capMany:
		return "", w.refuse("the hooks of one write asked for too many writes", "resource", resource)
	}
	w.q.runs = append(w.q.runs, func(ctx context.Context, tx model.Tx) error {
		found, err := run(ctx, tx, r, w.q.by)
		if _, invalid := errors.AsType[*Invalid](err); invalid { // a body the client never sent: the faults would point at fields it did not write
			slog.ErrorContext(ctx, "z0: the hook wrote an invalid record", "resource", resource, "error", err)
			return &HookRefusal{Msg: "the hook wrote an invalid " + resource}
		}
		if err == nil && !found {
			return model.ErrNotFound
		}
		return err
	})
	return id, nil
}

// asBody is body as a client's JSON would carry it: numbers of any Go kind become json.Number, and the copy is the Writer's own (the
// hook may keep its map). A value JSON cannot hold is an error.
func asBody(body map[string]any) (map[string]any, error) {
	if body == nil {
		return map[string]any{}, nil
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var out map[string]any
	return out, d.Decode(&out)
}

func (w *hookWriter) Create(resource string, rec map[string]any) (string, error) {
	return w.add(resource, "", func(r model.Resource) (string, error) {
		var err error
		if rec, err = asBody(rec); err != nil {
			return "", err
		}
		if err := PrepareCreate(r, rec); err != nil {
			return "", err
		}
		if id, _ := rec["id"].(string); id != "" {
			return id, nil
		}
		id := model.NewID()
		rec["id"] = id
		return id, nil
	}, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (bool, error) {
		_, err := OpCreate(ctx, tx, r, rec, by)
		return true, err
	})
}

func (w *hookWriter) Update(resource, id string, rec map[string]any) error {
	_, err := w.add(resource, id, func(r model.Resource) (id2 string, err error) {
		if rec, err = asBody(rec); err != nil {
			return "", err
		}
		return id, PrepareReplace(r, rec)
	},
		func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (bool, error) {
			_, found, err := OpUpdate(ctx, tx, r, id, rec, by, 0)
			return found, err
		})
	return err
}

func (w *hookWriter) Patch(resource, id string, patch map[string]any) error {
	return w.patch(resource, id, patch, false)
}

// step is a Patch whose request carries the mark of a step ([model.IsStep]); the Writer an app holds has no such method: only the function
// callHook gives model.WithStepQueue reaches it.
func (w *hookWriter) step(resource, id string, patch map[string]any) error {
	return w.patch(resource, id, patch, true)
}

func (w *hookWriter) patch(resource, id string, patch map[string]any, step bool) error {
	_, err := w.add(resource, id, func(r model.Resource) (id2 string, err error) {
		if patch, err = asBody(patch); err != nil {
			return "", err
		}
		return id, Prepare(r, patch, true)
	},
		func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (bool, error) {
			_, found, err := OpPatch(model.WithStep(ctx, step), tx, r, id, patch, by, 0)
			return found, err
		})
	return err
}

func (w *hookWriter) Delete(resource, id string) error {
	_, err := w.add(resource, id, nil, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (bool, error) {
		_, found, err := OpDelete(ctx, tx, r, id, by, 0)
		return found, err
	})
	return err
}

func (w *hookWriter) Restore(resource, id string) error {
	_, err := w.add(resource, id, nil, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (bool, error) {
		_, found, err := OpRestore(ctx, tx, r, id, by, 0)
		return found, err
	})
	return err
}

// runQueue runs the writes the hook of the stored write (op of r, old to rec) asked for, in order, one level deeper, as the same
// actor, each through its own hook, rule, scope and outbox message. The first fault ends it: the transaction is then undone by the
// caller. It reports whether any ran.
func runQueue(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, old, rec model.Record) (bool, error) {
	q, _ := ctx.Value(queueKey{}).(*queue)
	if q == nil || len(q.runs) == 0 {
		return false, nil
	}
	outer := request(ctx, r, op)
	outer.Old, outer.New, outer.Action = old, rec, derived(ctx, r, old, rec)
	if op == model.OpDelete { // a rule gets no New for a delete (nor a move)
		outer.New, outer.Action = nil, ""
	}
	outer = asked(outer)
	ctx = context.WithValue(ctx, outerKey{}, &outer)
	// a write a hook asks for is not a call through a handler's api (its rule sees that mark on Outer), but it is the module's own inside a
	// Do of a module: the rows the app wrote for the module, per resource and op, judge it
	ctx = model.ForHookWrite(ctx)
	ctx = context.WithValue(ctx, depthKey{}, q.depth+1)
	ctx = context.WithValue(ctx, wantKey{}, "") // the move of the outer write is not the inner write's
	ctx = context.WithValue(ctx, activateKey{}, nil)
	ctx = model.WithStep(ctx, false) // a step is marked by QueueStep alone: the writes below a step are none (a create below one would inherit it)
	for _, run := range q.runs {
		if err := run(ctx, tx); err != nil {
			return false, err
		}
	}
	return true, nil
}
