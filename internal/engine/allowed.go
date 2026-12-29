// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

// AllowedIn answers whether the rule of req.Resource allows req for the actor, the kind and the token ctx carries, reading through tx: the
// answer of z0.Allowed outside a hook. It writes nothing.
func AllowedIn(ctx context.Context, tx model.Tx, peers map[string]model.Resource, req model.Request) error {
	return allowed(ctx, &reader{tx: tx, peers: peers}, peers, req)
}

// AllowedOn is AllowedIn with req.Old taken as the stored record, never read again through tx: the record was read, and judged, in another
// snapshot (an outbox row, which no SERIALIZABLE transaction reads: the binding of a cited outbox move asks its action's question so).
// Law: OverridePaths.outbox_right_revision
func AllowedOn(ctx context.Context, tx model.Tx, peers map[string]model.Resource, req model.Request) error {
	return judge(ctx, &reader{tx: tx, peers: peers}, peers, req, true)
}

// AskAction asks, in tx, whether the rows let the caller of ctx make the action m of r on the live record id, with nothing in its body: the
// question a handler that owns m asks in its own Do ([AsOnlyOwner]), asked by core before it calls that handler. found is false for a record that is
// not there, and for one the rows refuse the action and a get: the two are answered alike, as an action of core's own is. A refusal is as the
// rows made it, with its row. It writes nothing.
// Law: OverridePaths.core_first_needs_no_promise
func AskAction(ctx context.Context, tx model.Tx, r model.Resource, m model.Action, id string) (found bool, err error) {
	id = model.CanonicalID(id)
	if _, ok, err := GetLive(tx, r.Name, id); err != nil || !ok {
		return false, err
	}
	next := map[string]any{}
	if !m.Any && m.Field != "" {
		next[m.Field] = m.To
	}
	said := model.Judged{Waits: true}
	err = AllowedIn(model.WithAsked(asOwnerOf(ctx, r, m), &said), tx, r.Peers,
		model.Request{Resource: r.Name, Op: model.OpPatch, Action: m.Name, Old: map[string]any{"id": id}, New: next})
	if _, refused := errors.AsType[*model.Refusal](err); !refused {
		return err == nil, err
	}
	if said.Refusal != nil {
		err = said.Refusal
	}
	switch _, can, gerr := get(ctx, tx, r, id, false); {
	case gerr == nil && !can:
		return false, nil
	case gerr != nil:
		if _, refused := errors.AsType[*model.Refusal](gerr); refused {
			return false, nil
		}
		return false, gerr
	}
	return true, err
}

// asOwnerOf is ctx for core's own question of the action m of r, which a handler's Only may claim: the question passes the claim as that handler's
// own would, and the rows judge it unmarked. The context is the question's alone.
// Law: OverridePaths.owner_asks_what_core_asks
func asOwnerOf(ctx context.Context, r model.Resource, m model.Action) context.Context {
	h, _ := r.ActionOwner(m.Name)
	return AsOnlyOwner(model.WithQuestion(ctx), h)
}

// allowed is judge of a record read through rd: the question every caller but AllowedOn asks, a question a rule asks inside included.
func allowed(ctx context.Context, rd *reader, peers map[string]model.Resource, req model.Request) error {
	return judge(ctx, rd, peers, req, false)
}

// judge asks the rule of req.Resource the one question a real request of that actor would meet: the request is made by request (the
// actor, the agent, the kind, the instant and the id of ctx; the instant and the id of req when it sets them), the move and the new record
// are req's (of a patch, the stored record with req's New laid over it), the old record is the stored one (its writers included) and req's
// Old and Writers only when none is stored, and admits, the
// test of every write, decides. nil is yes. A refusal carries the scopes a step-up asks for, the code and the login a step-up asks for (StepUp,
// AcrValues, MaxAge) and nothing else (no rule text, no row: the refusal as the rows made it goes only to core's own asker,
// model.WithAsked, and to none of the questions asked inside this one); an error of the database is returned as it is, for the transaction to run again. It never executes anything.
// A resource with no rule, one that is not there and a rule that cannot answer all refuse. given takes req.Old as the stored record of
// this one question, never read through rd (AllowedOn); a question a rule asks inside it goes through allowed and reads.
// Law: Policy.deny_by_default
func judge(ctx context.Context, rd *reader, peers map[string]model.Resource, req model.Request, given bool) error {
	ctx = model.WithScopeNotes(withoutChain(ctx), nil) // the question is no part of the write it was asked in
	ctx, _ = FromOutside(ctx)                          // it is of what a request of that actor would meet, whoever asks it
	ctx, sink := model.Asked(ctx)                      // core's own asker (the flow driver's check before a send): this judgement's refusal as made, a question inside it none
	r, ok := peers[req.Resource]
	// a Private resource has no request to ask about, and a NoRestore one no restore: the answer is no whatever a row allows
	// Law: Reference.deleted_stays_deleted
	if !ok || r.Judge == nil || r.Private || req.Op == model.OpRestore && !r.Changes(model.OpRestore) || !shaped(req) {
		return &model.Refusal{Resource: req.Resource}
	}
	asked := request(ctx, r, req.Op)
	asked.Action, asked.IncludeDeleted = req.Action, req.IncludeDeleted
	asked.Handler = req.Handler // the mark of z0's own question only: z0.Allowed clears a caller's
	if !req.At.IsZero() {
		asked.At = req.At
	}
	if req.ID != "" {
		asked.ID = req.ID
	}
	old := req.Old
	// the record is judged as stored, its writers included, whatever the caller says of it; a real request about a deleted record is not
	// found: only a restore, an erase and a get of the deleted ones see it. Nothing stored (a create, an id not there, an unstored resource): the
	// record given is judged, with the writers given.
	id, _ := old["id"].(string)
	found := false
	if given && id != "" {
		old, found = req.Old, true
	} else if id != "" && !r.Unstored {
		rec, ok, err := rd.tx.Get(r.Name, model.CanonicalID(id))
		if err != nil {
			rd.fail(err)
			return err
		}
		if ok && !model.IsLive(rec) && req.Op != model.OpRestore && req.Op != model.OpErase && !req.IncludeDeleted {
			return &model.Refusal{Resource: r.Name}
		}
		if ok {
			old, found = rec, true
		}
	}
	// the caller's records as a client's JSON would carry them (a Go int is a json.Number, as the write makes it): a value JSON cannot hold
	// is a refusal; nil stays nil (asBody's {} is another shape)
	var err error
	if !found && old != nil {
		if old, err = asBody(old); err != nil {
			return &model.Refusal{Resource: r.Name}
		}
	}
	next := req.New
	if next != nil {
		if next, err = asBody(next); err != nil {
			return &model.Refusal{Resource: r.Name}
		}
	}
	if !found && len(req.Writers) > 0 { // the writers travel in Old, as stored
		old = maps.Clone(old)
		old[model.WritersField] = req.Writers
	}
	if found && req.Op == model.OpPatch { // a merge patch as the write makes it (merged, less the field check): the stored record with the patch laid over it, whatever of the record the caller's Old and New hid (a flow's step asks with the masked read), the caller's system keys stripped, the stamp of the asked writer set
		next, _ = merged(old, next, model.Stamp{At: asked.At, By: asked.Actor, Kind: asked.Kind, Via: asked.Via}, nil) // no check: it cannot fail
	}
	in, err := admits(ctx, rd, r, asked, old, next)
	if ref, isRef := errors.AsType[*model.Refusal](err); isRef {
		if sink != nil { // its row and its resource, never in the answer below
			if sink.Waits {
				err = waiting(ctx, rd, r, err, old, next, asksOf(r, asked, old, next)...)
				if _, still := errors.AsType[*model.Refusal](err); !still {
					return err
				}
			}
			sink.Refusal = ref
		}
		// no rule text and no row; whether no row decided (ErrUndetermined), the code and the step-up a stronger login would lift are told
		out := &model.Refusal{Resource: r.Name, Scopes: ref.Scopes, Undecided: ref.Undecided || ref.Why != nil && ref.Why.Undecided}
		if w := ref.Why; w != nil {
			out.Why = &model.Why{Code: w.Code, StepUp: w.StepUp, AcrValues: w.AcrValues, MaxAge: w.MaxAge, Undecided: w.Undecided}
		}
		return out
	}
	if err == nil && in && len(req.RequireFields) > 0 {
		if !found || req.Op != model.OpGet {
			return &model.Refusal{Resource: r.Name}
		}
		hidden, e := failing(rd.tx, r, rd.mask, old)
		if e != nil {
			return e
		}
		for _, field := range req.RequireFields {
			f, declared := r.Field(field)
			if hidden[field] || f.Secret || !declared && (!model.IsSystem(field) || field == model.WritersField) {
				return &model.Refusal{Resource: r.Name}
			}
		}
	}
	if err == nil && !in {
		err = &model.Refusal{Resource: r.Name}
	}
	return err
}

// shaped says req is one a real request of its operation can be: a get, a delete, a restore and an erase name the stored record (Old) and carry no New;
// an update and a patch carry both; a create carries New only; a list neither; the writers belong to a stored record; a move belongs to a
// patch or an update; the deleted ones are asked of a get and a list; no chain of outer requests is taken from the caller (the mark is z0's
// own: z0.Allowed clears it); an id in Old is text (any other type, a named string or 16 bytes, would name a record the store is never asked for, and
// the caller's Old would be judged in its place). Anything else is a refusal: a question with no record would be answered by a rule's scope with no record to test it against.
func shaped(req model.Request) bool {
	id, has := req.Old["id"]
	_, text := id.(string)
	if has && !text || req.Outer != nil || len(req.Writers) > 0 && req.Old == nil || req.Action != "" && req.Op != model.OpUpdate && req.Op != model.OpPatch ||
		req.IncludeDeleted && req.Op != model.OpGet && req.Op != model.OpList {
		return false
	}
	switch req.Op {
	case model.OpGet, model.OpDelete, model.OpRestore, model.OpErase:
		return req.Old != nil && req.New == nil
	case model.OpUpdate, model.OpPatch:
		return req.Old != nil && req.New != nil
	case model.OpCreate:
		return req.Old == nil && req.New != nil
	case model.OpList:
		return req.Old == nil && req.New == nil
	}
	return false
}

// withoutChain is ctx with no chain of writes: a question is the question of its principal alone, so the rule meets no Outer, no queue of the
// hook's writes, no depth, no Internal mark and no move wanted by the write it was asked in (the instant and the id of that request stay).
func withoutChain(ctx context.Context) context.Context {
	for _, k := range []any{chainKey{}, queueKey{}, depthKey{}, outerKey{}, actionKey{}} {
		ctx = context.WithValue(ctx, k, nil)
	}
	return model.Unmarked(ctx) // a question is never the engine's own bookkeeping, whatever write it was asked in
}
