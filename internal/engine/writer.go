// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/agentum-cloud/z0/internal/model"
)

const (
	maxDepth = 4    // the writes a hook asks for may nest this deep below the client's write: an invoice, its line, a balance, one spare
	maxInner = 1000 // the writes the hooks of one client write may ask for, all levels together
)

type (
	chainKey  struct{}
	queueKey  struct{}
	depthKey  struct{}
	outerKey  struct{}
	budgetKey struct{}
)

// chain is what one client write and every write below it share: the records written on it and the writes asked for so far. shared is
// the count of the whole request when one request holds several client writes (a /batch: see [WithBudget]), nil otherwise; queued is the
// records a cascade of the chain has queued for delete.
type chain struct {
	total  int
	shared *int
	seen   map[[2]string]bool
	queued map[[2]string]bool
}

// WithBudget makes the writes below ctx count against ONE bound of maxInner inner writes, whatever the number of client writes among them:
// a /batch of a hundred deletes is one request, not a hundred. The record-once rule stays that of each client write.
func WithBudget(ctx context.Context) context.Context {
	if _, ok := ctx.Value(budgetKey{}).(*int); ok {
		return ctx
	}
	return context.WithValue(ctx, budgetKey{}, new(int))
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
// the Writer of a hook and of a Do ([Handle]): a record once, at most maxDepth levels, and, when counted, at most maxInner writes. A child of a
// cascade is not counted: a delete over a set has no cap of writes (SetWrite), only the depth.
func (c *chain) take(resource, id string, depth int, counted bool) capKind {
	switch {
	case c.seen[[2]string{resource, id}]:
		return capSeen
	case depth+1 > maxDepth:
		return capDeep
	case counted && (c.total >= maxInner || c.shared != nil && *c.shared >= maxInner):
		return capMany
	}
	c.seen[[2]string{resource, id}] = true
	if counted {
		c.total++
		if c.shared != nil {
			*c.shared++
		}
	}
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
		shared, _ := ctx.Value(budgetKey{}).(*int)
		c = &chain{seen: map[[2]string]bool{}, shared: shared}
		ctx = context.WithValue(ctx, chainKey{}, c)
	}
	d, _ := ctx.Value(depthKey{}).(int)
	return context.WithValue(ctx, queueKey{}, &queue{by: by, chain: c, depth: d})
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

// hookWriter is the Writer of one hook call: a Hook's [Handle] with the signatures of model.Writer (an id or an error, never a record).
type hookWriter struct{ h *Handle }

func (w *hookWriter) Create(resource string, rec map[string]any) (string, error) {
	_, id, err := w.h.create(resource, rec)
	return id, err
}

func (w *hookWriter) Update(resource, id string, rec map[string]any) error {
	_, err := w.h.Update(resource, id, rec)
	return err
}

func (w *hookWriter) Patch(resource, id string, patch map[string]any) error {
	_, err := w.h.Patch(resource, id, patch)
	return err
}

func (w *hookWriter) Delete(resource, id string) error {
	_, err := w.h.Delete(resource, id)
	return err
}

func (w *hookWriter) Restore(resource, id string) error {
	_, err := w.h.Restore(resource, id)
	return err
}

// runQueue runs the writes the hook of the stored write (op of r, old to rec) asked for, in order, one level deeper, as the same
// actor, each through its own hook, rule and outbox message, and under the scope of the outer write (the token is not asked again: see
// scopeWith). The first fault ends it: the transaction is then undone by the caller. It reports whether any ran.
// Law: Replay.inner_refusal_rolls_back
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
	ctx = context.WithValue(ctx, depthKey{}, q.depth+1)
	ctx = context.WithValue(ctx, actionKey{}, nil) // the action the outer write's route names is not the inner write's
	ctx = model.WithStep(ctx, false)               // a step is marked by QueueStep alone: the writes below a step are none (a create below one would inherit it)
	for _, run := range q.runs {
		if err := run(ctx, tx); err != nil {
			return false, err
		}
	}
	return true, nil
}
