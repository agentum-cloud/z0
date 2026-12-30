// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"

	"github.com/agentum-cloud/z0/internal/model"
)

// Handle is the one way the engine writes for code that is no client's request: a Do's (q is nil: the writes run at once) or a Hook's (q is
// its queue: the writes run after the stored write, see runQueue). Each call runs the operation a client's write runs, so the scope, the
// rule, the Hook (and the writes it asks for, as the same actor, with Outer), the Strict check of the moves and the outbox rows are the ones
// the API's write of the same request has. The caps are the Writer's (a record once, at most maxInner writes in all), counted over the chain
// of every write of one Handle. A Do's refusal, a record that is not there and an invalid body are errors of the call, and the caller (z0.Tx)
// fails the whole transaction on the first; a Hook's are the first fault of its Writer, kept so that the write fails whatever the Hook does
// with the error it gets.
type Handle struct {
	ctx   context.Context // a Do's: carries the one chain of every write below; a Hook's: the context of the hook call, for the log
	tx    model.Tx        // a Do's only: a Hook's writes run later, in the transaction runQueue gives
	peers map[string]model.Resource
	by    model.Stamp
	chain *chain
	depth int        // the levels below the client's write: 0 for a Do
	q     *queue     // nil for a Do; a Hook's
	mu    sync.Mutex // a Hook may use its Writer from goroutines: write and close take it (a Do's Handle is one goroutine's)
	done  bool       // a Hook's: its call has returned
	fault error      // a Hook's: the first fault
}

// NewHandle is a Do's Handle over tx for the actor, the instant and the request id ctx carries; by is the stamp of its writes.
func NewHandle(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) *Handle {
	c := &chain{seen: map[[2]string]bool{}}
	return &Handle{ctx: context.WithValue(ctx, chainKey{}, c), tx: tx, peers: peers, by: by, chain: c}
}

// SeedDirect is the Handle of one write of the owner declaration of the start: its requests carry the mark of a step of outer (the
// declaration's own request), which no rule judges, and which the versions' and decisions' hooks take as core's own write. Only core's
// declaration calls it; no Hook, Do or grant can make the mark ([model.WithStep] is core's). A Handle writes a record once, so each write of
// the declaration takes a fresh one.
func SeedDirect(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, outer model.Request) *Handle {
	ctx, _ = FromOutside(ctx) // the start is z0's own
	return NewHandle(context.WithValue(model.WithStep(ctx, true), outerKey{}, &outer), tx, peers, by)
}

// newHookHandle is the Handle of one Hook call over the queue q of its write: valid until close.
func newHookHandle(ctx context.Context, q *queue, peers map[string]model.Resource) *Handle {
	return &Handle{ctx: ctx, peers: peers, by: q.by, chain: q.chain, depth: q.depth, q: q}
}

// close ends a Hook's Handle: the writes in flight finish, every later one answers ErrNoWriter.
func (h *Handle) close() {
	h.mu.Lock()
	h.done = true
	h.mu.Unlock()
}

// refuse is the fault of a Hook's Handle: logged, kept, and the error every write after it answers.
func (h *Handle) refuse(msg string, args ...any) error {
	slog.ErrorContext(h.ctx, "z0: "+msg, args...)
	h.fault = &HookRefusal{Msg: msg, fault: true}
	return h.fault
}

// Cite marks the writes of a Do's Handle with the citation c, which internal/approval checked, until the returned func takes it off: the one
// write of an override's Do that its citation binds (z0.Do). A Do's only: its Handle is one goroutine's.
// Law: OverridePaths.binds_row_write_only
func (h *Handle) Cite(c model.Citation) (off func()) {
	prev := h.ctx
	h.ctx = model.Verified(h.ctx, c)
	return func() { h.ctx = prev }
}

// Reader reads the live records of any resource, raw, in the transaction (what a Hook's ReaderFrom gives). A Do's only: a Hook's Writer has no such method.
// The Do is the code its context carries (model.CodeFrom: the handler it acts as, else the code of the plugin that started it through As, none for
// the app's own), so a sealed Secret opens only for a resource that code owns (model.Resource.OpenedBy).
// Law: Sealed.as_code_decides
func (h *Handle) Reader() model.CodeReader { return codeOf(h.tx, h.peers, model.CodeFrom(h.ctx)) }

// Allowed is the question of z0.Allowed asked in this transaction: the rules in force in it, with its own writes. A Do's only.
func (h *Handle) Allowed(ctx context.Context, req model.Request) error {
	return AllowedIn(ctx, h.tx, h.peers, req)
}

// Admitted asks the rule of resource whether it admits an op of the actor and the mark ctx carries, with no record in hand: nil when some row
// does (whatever it asks of the record), a *model.Refusal when none does (Undecided: no row says anything of the request) or a row denies. op
// is a write operation or the name of a move of the resource, which the rows ask as a patch that is that move. It is the start's check that
// the app wrote the rows of a module (z0.Handler.Needs); an error of the database is returned as it is. A Do's only.
func (h *Handle) Admitted(resource string, op model.Op) error {
	return admitted(h.ctx, &reader{tx: h.tx, peers: h.peers}, resource, op)
}

// HookAdmitted is [Handle.Admitted] asked inside a Hook, in the transaction of its write, as the actor and the mark ctx carries (the Hook's
// context, which the caller may mark): the check of a handler's Needs as a table is activated.
func HookAdmitted(ctx context.Context, resource string, op model.Op) error {
	hr, ok := model.ReaderFrom(ctx).(*hookReader)
	if !ok {
		return errors.New("z0: HookAdmitted is asked inside a Hook only")
	}
	if hr.done.Load() {
		return errReaderClosed
	}
	hr.mu.Lock()
	defer hr.mu.Unlock()
	rd := &reader{tx: hr.rd.tx, peers: hr.rd.peers} // its own mask: the Hook's reader keeps its own
	// the question is a handler's own, asked of the rows: never a step (the declaration's activation of a seed is one, and a step is not judged)
	// and never nested under the write that asks it
	ctx = context.WithValue(model.WithStep(ctx, false), outerKey{}, (*model.Request)(nil))
	err := admitted(ctx, rd, resource, op)
	if rd.dbErr != nil {
		hr.rd.fail(rd.dbErr) // the write fails with the database's error, whatever the Hook does with this one
	}
	return err
}

// admitted is the one Admitted: the rule of resource asked for op with no record, through rd.
func admitted(ctx context.Context, rd *reader, resource string, op model.Op) error {
	r, ok := rd.peers[resource]
	if !ok {
		return fmt.Errorf("z0: the app has no resource %q", resource)
	}
	req := request(ctx, r, op)
	if m, ok := r.ActionByName(string(op)); ok {
		req.Op, req.Action = model.OpPatch, m.Name
	}
	_, err := ruleScope(ctx, rd, r, req)
	return err
}

// runFn is the operation of one write: it runs through the transaction and the context the write is given (a Do's at once, a Hook's after
// its write is stored), and answers the record, whether it was there, and the error.
type runFn func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error)

// write counts a write of the record id of resource against the caps and runs it now (a Do), or queues it (a Hook). prep checks and completes
// the body, and says the id the write is to. It answers the record (a Do's) and the canonical id.
func (h *Handle) write(resource, id string, prep func(r model.Resource) (string, error), run runFn) (model.Record, string, error) {
	hook := h.q != nil
	if hook {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.done {
			return nil, "", model.ErrNoWriter
		}
		if h.fault != nil {
			return nil, "", h.fault
		}
	}
	r, ok := h.peers[resource]
	if !ok {
		if hook {
			return nil, "", h.refuse("the hook wrote to a resource the app does not have", "resource", resource)
		}
		return nil, "", fmt.Errorf("z0.Do: the app has no resource %q", resource)
	}
	if r.Private { // no operation: its module writes it with its own SQL, and its parents' cascade deletes it
		if hook {
			return nil, "", h.refuse("the hook wrote to a Private resource, which only its module's SQL writes", "resource", resource)
		}
		return nil, "", &model.Refusal{Resource: resource}
	}
	if prep != nil {
		var err error
		if id, err = prep(r); err != nil {
			if hook {
				_ = h.refuse("the hook wrote an invalid "+resource, "error", err)
			}
			return nil, "", err
		}
	}
	id = model.CanonicalID(id)
	if c := h.chain.take(resource, id, h.depth, true); c != capNone {
		return nil, "", h.capError(c, resource, id)
	}
	if hook {
		h.q.runs = append(h.q.runs, func(ctx context.Context, tx model.Tx) error { return h.settle(ctx, tx, r, resource, run) })
		return nil, id, nil
	}
	rec, found, err := run(h.ctx, h.tx, r, h.by)
	switch {
	case err != nil:
		return nil, "", err // an operation may return the record with the error of its outbox row: the write fails whole
	case !found:
		return nil, "", model.ErrNotFound
	}
	return rec, id, nil
}

// capError is the refusal of a write the chain does not count: a Do's is an error of the call, a Hook's a fault of its Writer.
func (h *Handle) capError(c capKind, resource, id string) error {
	if h.q == nil {
		if c == capSeen {
			return fmt.Errorf("z0.Do: the record %s %s is written twice in one Do", resource, id)
		}
		return fmt.Errorf("z0.Do: more than %d writes (its Hooks' included) in one Do", maxInner)
	}
	switch c {
	case capSeen:
		return h.refuse("the hook wrote a record this write already wrote", "resource", resource, "id", id)
	case capDeep:
		return h.refuse("the writes of the hooks are nested too deep", "resource", resource)
	}
	return h.refuse("the hooks of one write asked for too many writes", "resource", resource)
}

// settle runs a queued write of a Hook, after the write that asked for it is stored.
func (h *Handle) settle(ctx context.Context, tx model.Tx, r model.Resource, resource string, run runFn) error {
	_, found, err := run(ctx, tx, r, h.by)
	if _, invalid := errors.AsType[*Invalid](err); invalid { // a body the client never sent: the faults would point at fields it did not write
		slog.ErrorContext(ctx, "z0: the hook wrote an invalid record", "resource", resource, "error", err)
		return &HookRefusal{Msg: "the hook wrote an invalid " + resource}
	}
	if err == nil && !found {
		return model.ErrNotFound
	}
	return err
}

// holder is the Holder of one write of a Do's top level: the value of a Digest field goes to it and to nothing else (core strips it from every
// context it hands on). A Hook's write has none: no Hook, Writer, batch item or flow step is ever shown a value.
// Law: SecretDigest.plaintext_persons
func (h *Handle) holder() *model.Holder {
	if h.q != nil {
		return nil
	}
	return new(model.Holder)
}

// withValue is rec of a Do's write with the value the holder kept put under the digest field's name, as REST's answer does.
func withValue(rec model.Record, hd *model.Holder) model.Record {
	vals := hd.Values()
	if len(vals) == 0 {
		return rec
	}
	rec = maps.Clone(rec)
	for k, v := range vals {
		rec[k] = v
	}
	return rec
}

// prepCreate checks and completes the body of a create of r and says its id: rec's, else a new one.
func (h *Handle) prepCreate(r model.Resource, rec *map[string]any) (string, error) {
	var err error
	if *rec, err = asBody(*rec); err != nil {
		return "", err
	}
	if err := PrepareCreate(r, *rec, h.q == nil && model.InternalFrom(h.ctx) != ""); err != nil { // only a handler's Do (z0.AsHandler's mark) may name an actor's id: an app's Do as a person and a Hook's write are refused
		return "", err
	}
	if id, _ := (*rec)["id"].(string); id != "" {
		return id, nil
	}
	id := model.NewID()
	(*rec)["id"] = id
	return id, nil
}

// prepReplace is the body of a PUT made a client's: a copy of its own, checked, and the names it holds (PrepareReplace).
func prepReplace(r model.Resource, rec *map[string]any) (Names, error) {
	var err error
	if *rec, err = asBody(*rec); err != nil {
		return nil, err
	}
	return PrepareReplace(r, *rec)
}

// prepPatch is the body of a merge patch of the record id made a client's: a copy of its own, checked.
func prepPatch(r model.Resource, patch *map[string]any, id string) (string, error) {
	var err error
	if *patch, err = asBody(*patch); err != nil {
		return "", err
	}
	return id, Prepare(r, *patch, true)
}

// create is Create that says the canonical id too (a Hook's Writer answers no record).
func (h *Handle) create(resource string, rec map[string]any) (model.Record, string, error) {
	hd := h.holder()
	out, id, err := h.write(resource, "", func(r model.Resource) (string, error) { return h.prepCreate(r, &rec) }, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
		out, err := OpCreate(model.WithHolder(ctx, hd), tx, r, rec, by)
		return out, err == nil, err
	})
	if err != nil {
		return nil, id, err
	}
	return withValue(out, hd), id, nil
}

// Create is a client's create of rec (the id of rec, else a new one). A Do's create of a Digest resource by a person with no Via answers the
// value under the digest field's name, as REST's does; a Hook's Writer never does.
func (h *Handle) Create(resource string, rec map[string]any) (model.Record, error) {
	out, _, err := h.create(resource, rec)
	return out, err
}

// CreateIfAbsent is Create that makes the record only when no live record holds its unique key (key names it, "" for the one the resource
// declares: see uniqueKeyOf); else it makes nothing and answers the id of the record that holds it. The judge, the Hook, the checks of the
// record and the statements to the database are the same for a taken and a free key; made is true when it was made. A Do's only.
func (h *Handle) CreateIfAbsent(resource, key string, rec map[string]any) (id string, made bool, err error) {
	a := &absentRun{}
	_, _, err = h.write(resource, "", func(r model.Resource) (string, error) {
		var err error
		if _, digest := r.DigestField(); digest { // the value would be lost on a taken key
			return "", errors.New("z0.Do: CreateIfAbsent of a Digest resource is refused: use Create, which answers the value once")
		}
		if a.key, err = uniqueKeyOf(r, key); err != nil {
			return "", err
		}
		return h.prepCreate(r, &rec)
	}, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
		_, err := OpCreate(context.WithValue(ctx, absentKey{}, a), tx, r, rec, by)
		return nil, err == nil, err
	})
	if err != nil {
		return "", false, err
	}
	return a.id, a.made, nil
}

// Update is a client's PUT of rec on the record id.
func (h *Handle) Update(resource, id string, rec map[string]any) (model.Record, error) {
	return h.update(resource, id, rec, false)
}

func (h *Handle) flowAnswer(id string, rec map[string]any) error {
	_, err := h.update(model.ResFlowStep, id, rec, true)
	return err
}

func (h *Handle) update(resource, id string, rec map[string]any, step bool) (model.Record, error) {
	var named Names
	out, _, err := h.write(resource, id, func(r model.Resource) (string, error) {
		var err error
		named, err = prepReplace(r, &rec)
		return id, err
	}, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
		return OpUpdate(model.WithStep(ctx, step), tx, r, id, rec, named, by, 0)
	})
	return out, err
}

// Patch is a client's merge patch on the record id.
func (h *Handle) Patch(resource, id string, patch map[string]any) (model.Record, error) {
	return h.patch(resource, id, patch, false)
}

// step is a Patch whose request carries the mark of a step ([model.IsStep]); the Writer an app holds has no such method: only the function
// callHook puts in model.Hooked (Step) reaches it.
func (h *Handle) step(resource, id string, patch map[string]any) error {
	_, err := h.patch(resource, id, patch, true)
	return err
}

// stepCreate is a Create whose request carries the mark of a step, as step is a Patch; only Hooked.StepCreate reaches it.
func (h *Handle) stepCreate(resource string, rec map[string]any) error {
	_, _, err := h.write(resource, "", func(r model.Resource) (string, error) { return h.prepCreate(r, &rec) }, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
		out, err := OpCreate(model.WithStep(ctx, true), tx, r, rec, by)
		return out, err == nil, err
	})
	return err
}

func (h *Handle) patch(resource, id string, patch map[string]any, step bool) (model.Record, error) {
	out, _, err := h.write(resource, id, func(r model.Resource) (string, error) { return prepPatch(r, &patch, id) },
		func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
			return OpPatch(model.WithStep(ctx, step), tx, r, id, patch, by, 0)
		})
	return out, err
}

// Delete is a client's delete of the record id.
func (h *Handle) Delete(resource, id string) (model.Record, error) {
	out, _, err := h.write(resource, id, nil, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
		return OpDelete(ctx, tx, r, id, by, 0)
	})
	return out, err
}

// Restore is a client's restore of the record id.
func (h *Handle) Restore(resource, id string) (model.Record, error) {
	out, _, err := h.write(resource, id, nil, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
		return OpRestore(ctx, tx, r, id, by, 0)
	})
	return out, err
}

// Action is a client's POST of the declared move on the record id, with body for its Input. A Do's only. On a Digest resource the move named
// activate is core's OpActivate, as REST dispatches it (a declared one is made with it), and answers the value under the digest field's name to a
// person with no Via.
func (h *Handle) Action(resource, id, move string, body map[string]any) (model.Record, error) {
	var m model.Action
	var activate bool
	hd := h.holder()
	out, _, err := h.write(resource, id, func(r model.Resource) (string, error) {
		var ok bool
		if IsCoreMove(r, move) {
			activate = true
		} else if m, ok = r.ActionByName(move); !ok {
			return "", fmt.Errorf("z0.Do: the resource %q has no action %q", resource, move)
		}
		return prepPatch(r, &body, id)
	}, func(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) (model.Record, bool, error) {
		if activate { // only a core move carries the holder (SecretDigest: the top-level create, activate or regenerate shows the value)
			return OpCoreMove(model.WithHolder(ctx, hd), tx, r, move, id, body, by, 0)
		}
		return OpAction(ctx, tx, r, m, id, body, by, 0)
	})
	if err != nil {
		return nil, err
	}
	return withValue(out, hd), nil
}
