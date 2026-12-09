// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The Digest field (model.Field.Digest): z0 draws the value, stores only its digest, and answers the value once through the Holder of the
// REST row. No Hook ever receives the value: the engine mints after the Hook, and overwrites the
// field and its hint whatever the Hook did.

// notMade is the refusal of a value z0 would make where nobody can be shown it.
func notMade(r model.Resource, d model.Field, why string) error {
	return newInvalid([]FieldError{{Field: "/" + d.Name, Code: model.CodeGenerated, Detail: fmt.Sprintf("field %q is made by z0 and shown once, in the answer of POST /%s: %s", d.Name, r.Plural, why)}})
}

// mint is rec of a create after its Hook: whatever the Hook put in the digest and the hint is removed, so rec is the pending record. A
// chain of persons with a holder may be given a value (made is true: the create is then also judged as the activate, activatedAtCreate); a
// chain of persons with no holder, and no principal, is refused; any other chain gets the pending record: no value, no digest, no hint.
func mint(r model.Resource, d model.Field, rec model.Record, a model.Actor, h *model.Holder) (model.Record, bool, error) {
	delete(rec, d.Name)
	if hint, ok := r.HintField(d); ok {
		delete(rec, hint.Name)
	}
	switch {
	case a.NoPrincipal() || a.Anonymous:
		return nil, false, notMade(r, d, "a key is made for a signed-in caller")
	case !a.Persons():
		return rec, false, nil // pending: a person activates it
	case h == nil:
		return nil, false, notMade(r, d, "it is made only by the create of that route")
	}
	return rec, true, nil
}

// refusedActivate says err is the answer "no" of the Hook or the rule to the activate a create is (an error the Hook returned, a Hook that
// leaves it to the rule, a refusal of the rule or a scope the token lacks): the create then stands, pending. Another error is not an answer:
// a panic of the Hook or a refusal of its Writer (HookRefusal.fault) fails the create, as it fails the route's activate.
func refusedActivate(ctx context.Context, op model.Op, err error) bool {
	if errors.Is(err, errAsTheRule) {
		return true
	}
	if h, refused := errors.AsType[*HookRefusal](err); refused {
		return !h.fault
	}
	ref, refused := errors.AsType[*model.Refusal](err)
	if refused && ref.Cause != nil {
		slog.ErrorContext(ctx, "z0: policy error", "resource", ref.Resource, "op", op, "error", ref.Cause)
	}
	return refused
}

// activatedAtCreate is the person's create judged as the activate too, as OpActivate judges it: the Hook is run as the activate (Move
// activate, Old the pending record, the record the create would store as the one it is given: the status at the To of a declared move,
// the move's From held by pending), then the rule is asked the move activate (op patch) on the record the Hook left; when both allow,
// the digest and the hint are put in that record and the value is given to the holder. The answer is that record, and ok. A Hook or a
// table that refuses the activate (a refusal, a scope the token lacks) leaves the create as it is, pending, with no value, and the writes
// the Hook asked for are dropped: ok is false. A record the Hook leaves in no legal step or other than the move makes (checkActivated), and an error of the database, are returned.
func activatedAtCreate(ctx context.Context, tx model.Tx, r model.Resource, d model.Field, pending model.Record, h *model.Holder) (rec model.Record, ok bool, err error) {
	if q, _ := ctx.Value(queueKey{}).(*queue); q != nil {
		n, seen, total := len(q.runs), maps.Clone(q.chain.seen), q.chain.total
		defer func() {
			if !ok { // the writes of this call never run: they no more count as written, or against the bound, for a later write of the chain
				q.runs, q.chain.seen, q.chain.total = q.runs[:n], seen, total
			}
		}()
	}
	rec = maps.Clone(pending)
	id, _ := pending["id"].(string)
	ctx = context.WithValue(ctx, activateKey{}, activateMark{r.Name, id}) // for checkMoves, as OpActivate's
	if m, declared := r.MoveByName(model.ActivateMove); declared {
		if !m.Offered(pending) {
			return nil, false, nil
		}
		rec[m.Field] = m.To
		ctx = context.WithValue(ctx, wantKey{}, m.Name)
	}
	req := request(ctx, r, model.OpPatch)
	req.Action, req.Old = model.ActivateMove, pending
	rec, err = runHook(ctx, tx, r, req, rec)
	if err == nil {
		if err = checkActivated(r, pending, rec); err == nil {
			if err = checkImmutable(r, pending, rec); err == nil {
				err = checkMoves(ctx, r, pending, rec)
			}
		}
		if err != nil {
			return nil, false, err
		}
	}
	var in bool
	if err == nil {
		in, err = admits(ctx, &reader{tx: tx, peers: r.Peers}, r, req, pending, rec)
	}
	if refusedActivate(ctx, req.Op, err) {
		return nil, false, nil
	}
	if err != nil || !in {
		return nil, false, err
	}
	hint, hasHint := r.HintField(d)
	if err := give(d, hint, hasHint, rec, h); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// checkActivated is the fault of a Hook that leaves, for an activate (the route's, or a create's), another record than the move makes: the
// field of the declared activate move at another value than its To (a status set back to pending would store a key with its digest and no
// way to tell it is active), or the digest or the hint changed. It is a refusal of the Hook, a 422, and nothing is stored.
func checkActivated(r model.Resource, old, rec model.Record) error {
	if m, declared := r.MoveByName(model.ActivateMove); declared && rec[m.Field] != m.To {
		return &HookRefusal{Msg: fmt.Sprintf("the hook of an activate must leave %q at %q", m.Field, m.To)}
	}
	kept := maps.Clone(rec)
	keepDigest(r, old, kept)
	if !reflect.DeepEqual(kept, rec) {
		return &HookRefusal{Msg: "the hook of an activate cannot set the digest or the hint: z0 makes them"}
	}
	return nil
}

// keepDigest puts the digest and the hint of rec back as old holds them (or removes them): the one write that changes them is mint or give,
// after the Hook, so what a Hook of an update, a patch or an activate left in them is discarded.
func keepDigest(r model.Resource, old, rec model.Record) {
	d, ok := r.DigestField()
	if !ok {
		return
	}
	names := []string{d.Name}
	if hint, has := r.HintField(d); has {
		names = append(names, hint.Name)
	}
	for _, n := range names {
		if v, stored := old[n]; stored {
			rec[n] = v
		} else {
			delete(rec, n)
		}
	}
}

// give draws a value, stores its digest and hint in rec and hands the value to the holder.
func give(d, hint model.Field, hasHint bool, rec model.Record, h *model.Holder) error {
	value, err := model.NewDigestValue(d)
	if err != nil {
		return err
	}
	rec[d.Name] = model.DigestHex(value)
	if hasHint {
		rec[hint.Name] = value[:min(hint.MaxLength, len(value))]
	}
	h.Set(d.Name, value)
	return nil
}

// purgeBatch is how many expired pending records one transaction of PurgePending retires.
const purgeBatch = 100

// PurgePending soft-deletes the live pending records (a Digest resource, no digest) whose window to activate has passed at now, in
// batches. A lookup excludes them before and after (they hold no digest, and are deleted); this only retires the rows. It is z0's own
// housekeeping: no Hook, no rule, no outbox row. It says how many it retired.
func PurgePending(ctx context.Context, s model.Store, rs []model.Resource, now time.Time) (int, error) {
	total := 0
	by := model.Stamp{At: now, By: "z0", Kind: model.KindService}
	for _, r := range rs {
		d, ok := r.DigestField()
		if !ok {
			continue
		}
		q := model.Query{
			Filters: []model.Where{
				{Field: d.Name, Type: model.String, Cmp: model.IsNull},
				{Field: "created_at", Type: model.Time, Cmp: model.Lte, Value: model.TimeText(now.Add(-model.DigestTTL))},
			},
			SortField: "created_at", SortType: model.Time, Limit: purgeBatch,
		}
		for n := purgeBatch; n == purgeBatch; {
			err := s.Do(ctx, func(tx model.Tx) error {
				rows, err := tx.List(r.Name, q)
				if err != nil {
					return err
				}
				n = len(rows)
				for _, old := range rows {
					if err := tx.Update(r.Name, model.StampDelete(old, by)); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return total, err
			}
			total += n
		}
	}
	return total, nil
}

// OpActivate makes the value of a pending record of r (one with a Digest field and no digest yet), the move "activate": it is for a chain of
// persons only (403), needs the holder of its REST row, and is refused when the record already holds a digest or its window has passed (24 h
// after its create, on the request's own instant). A resource that declares a move named activate (a Strict status pending to active)
// has that move made with it, in one write, so the Hook, the rule, the version and the outbox see one patch.
func OpActivate(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	d, ok := r.DigestField()
	if !ok {
		return nil, false, fmt.Errorf("engine: %s has no Digest field to activate", r.Name)
	}
	h := model.HolderFrom(ctx)
	ctx = model.WithoutHolder(begin(ctx, by))
	if a := model.ActorFrom(ctx); !a.Persons() {
		return nil, false, &model.Refusal{Resource: r.Name} // before the record is read: nothing of it is told to a chain that is not persons
	}
	if h == nil {
		return nil, false, notMade(r, d, "it is made only by the activate of that route")
	}
	h.Reset()
	ctx = context.WithValue(ctx, activateKey{}, activateMark{r.Name, id})
	patch := model.Record{}
	m, declared := r.MoveByName(model.ActivateMove)
	if declared {
		ctx = context.WithValue(ctx, wantKey{}, m.Name)
		patch[m.Field] = m.To
	}
	hint, hasHint := r.HintField(d)
	rec, found, err := finish(ctx, tx, r, model.OpPatch, id, ifMatch, func(old model.Record) (model.Record, error) {
		if err := checkGenerated(r, old, body); err != nil { // the body is the client's: it may not name the digest, the hint or a field z0 or a module sets
			return nil, err
		}
		for k, v := range body { // the members of a declared activate move's Input only; the undeclared move takes none
			if !declared || !slices.Contains(m.Input, k) {
				return nil, newInvalid([]FieldError{{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("field %q is not an input of the action %q", k, model.ActivateMove)}})
			}
			patch[k] = v
		}
		return mergeChecked(r, old, patch, by) // validated as a patch is: an input with an invalid value is refused
	}, func(old, rec model.Record, shown map[string]model.Cond) (model.Record, bool, error) {
		// the state checks come after the rule and the scope (target), so a caller who may not get the record learns nothing of its state: its 404 is the same
		if old[d.Name] != nil { // a second activate: refused, and it makes nothing
			return nil, false, newInvalid([]FieldError{{Field: "/" + d.Name, Code: model.CodeMoveRefused, Detail: "the record is already active: its value is shown once, when it is made"}})
		}
		if !model.InWindow(old, by.At) { // no stamp fails closed
			return nil, false, nil // not found, as a record no longer live
		}
		if err := give(d, hint, hasHint, rec, h); err != nil { // after the Hook and the rule: nothing before this holds the value
			return nil, false, err
		}
		return done(commit(ctx, tx, r, model.OpPatch, old, rec, by, shown))
	})
	if err != nil || !found {
		h.Reset()
	}
	return rec, found, err
}
