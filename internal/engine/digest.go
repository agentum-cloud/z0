// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"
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

// mint is rec of a create after its Hook: a chain of persons with a holder gets a value (its digest and hint stored, the value given to
// the holder, and a declared move activate is made at once: the status starts at its To);a chain of persons with no holder, and no principal, is refused; any other chain gets a pending record: no value, no digest, no
// hint. Whatever the Hook put in the two fields is overwritten.
func mint(r model.Resource, d model.Field, rec model.Record, a model.Actor, h *model.Holder) (model.Record, error) {
	delete(rec, d.Name)
	hint, hasHint := r.HintField(d)
	if hasHint {
		delete(rec, hint.Name)
	}
	switch {
	case a.NoPrincipal() || a.Anonymous:
		return nil, notMade(r, d, "a key is made for a signed-in caller")
	case !a.Persons():
		return rec, nil // pending: a person activates it
	case h == nil:
		return nil, notMade(r, d, "it is made only by the create of that route")
	}
	if err := give(d, hint, hasHint, rec, h); err != nil {
		return nil, err
	}
	if m, ok := r.MoveByName(model.ActivateMove); ok { // a person's create does the activate too: the one write is a create, no move
		if f, _ := r.Field(m.Field); rec[m.Field] == model.DefaultValue(f) {
			rec[m.Field] = m.To
		}
	}
	return rec, nil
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
				return nil, newInvalid([]FieldError{{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("field %q is not an input of the move %q", k, model.ActivateMove)}})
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
