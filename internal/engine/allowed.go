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

// allowed asks the rule of req.Resource the one question a real request of that actor would meet: the request is made by request (the
// actor, the agent, the kind, the instant and the id of ctx; the instant and the id of req when it sets them), the move, the records
// and the writers are req's, and admits, the test of every write, decides. nil is yes. A refusal carries the scopes a step-up asks for and
// nothing else (no rule text, no row); an error of the database is returned as it is, for the transaction to run again. It never executes anything.
// A resource with no rule, one that is not there and a rule that cannot answer all refuse.
func allowed(ctx context.Context, rd *reader, peers map[string]model.Resource, req model.Request) error {
	ctx = model.WithScopeNotes(withoutChain(ctx), nil) // the question is no part of the write it was asked in
	r, ok := peers[req.Resource]
	if !ok || r.Policy == nil || !shaped(req) {
		return &model.Refusal{Resource: req.Resource}
	}
	r.Peers = peers // a peer's own Peers is nil
	asked := request(ctx, r, req.Op)
	asked.Action, asked.IncludeDeleted = req.Action, req.IncludeDeleted
	asked.Internal, asked.Handler = req.Handler != "", req.Handler // the mark of z0's own question only: z0.Allowed refuses a caller's
	if !req.At.IsZero() {
		asked.At = req.At
	}
	if req.ID != "" {
		asked.ID = req.ID
	}
	old := req.Old
	if len(req.Writers) > 0 { // the writers travel in Old, as stored
		old = maps.Clone(old)
		old[model.WritersField] = req.Writers
	}
	// a real request about a deleted record is not found, whatever the caller says of it: only a restore and a get of the deleted ones see it
	if id, _ := old["id"].(string); id != "" && req.Op != model.OpRestore && !req.IncludeDeleted {
		rec, ok, err := rd.tx.Get(r.Name, model.CanonicalID(id))
		if err != nil {
			rd.fail(err)
			return err
		}
		if ok && !model.IsLive(rec) {
			return &model.Refusal{Resource: r.Name}
		}
	}
	in, err := admits(ctx, rd, r, asked, old, req.New)
	if ref, isRef := errors.AsType[*model.Refusal](err); isRef {
		// no rule text and no row; only whether no row decided (ErrUndetermined) is told
		return &model.Refusal{Resource: r.Name, Scopes: ref.Scopes, Undecided: ref.Undecided || ref.Why != nil && ref.Why.Undecided}
	}
	if err == nil && !in {
		err = &model.Refusal{Resource: r.Name}
	}
	return err
}

// shaped says req is one a real request of its operation can be: a get, a delete and a restore name the stored record (Old) and carry no New;
// an update and a patch carry both; a create carries New only; a list neither; the writers belong to a stored record; a move belongs to a
// patch or an update; the deleted ones are asked of a get and a list; no chain of outer requests is taken from the caller (the mark is z0's
// own: z0.Allowed refuses it). Anything else is a refusal: a question with no record would be answered by a rule's scope with no record to test it against.
func shaped(req model.Request) bool {
	if req.Outer != nil || req.Internal != (req.Handler != "") || len(req.Writers) > 0 && req.Old == nil || req.Action != "" && req.Op != model.OpUpdate && req.Op != model.OpPatch ||
		req.IncludeDeleted && req.Op != model.OpGet && req.Op != model.OpList {
		return false
	}
	switch req.Op {
	case model.OpGet, model.OpDelete, model.OpRestore:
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
