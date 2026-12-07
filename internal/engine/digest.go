// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The Digest field (model.Field.Digest): z0 draws the value, stores only its digest, and answers the value once through the Holder of the
// REST row. Law: z0-laws Z0laws/SecretDigest.lean. No Hook ever receives the value: the engine mints after the Hook, and overwrites the
// field and its hint whatever the Hook did.

// notMade is the refusal of a value z0 would make where nobody can be shown it.
func notMade(r model.Resource, d model.Field, why string) error {
	return newInvalid([]FieldError{{Field: "/" + d.Name, Code: model.CodeGenerated, Detail: fmt.Sprintf("field %q is made by z0 and shown once, in the answer of POST /%s: %s", d.Name, r.Plural, why)}})
}

// mint is rec of a create after its Hook: a chain of persons with a holder gets a value (its digest and hint stored, the value given to
// the holder); a chain of persons with no holder, and no principal, is refused; any other chain gets a pending record: no value, no digest, no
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
	return rec, give(d, hint, hasHint, rec, h)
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

// OpActivate makes the value of a pending record of r (one with a Digest field and no digest yet), the move "activate": it is for a chain of
// persons only (403), needs the holder of its REST row, and is refused when the record already holds a digest or its window has passed (24 h
// after its create, on the request's own instant). A resource that declares a move named activate (a Strict status pending to active)
// has that move made with it, in one write, so the Hook, the rule, the version and the outbox see one patch.
func OpActivate(ctx context.Context, tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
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
	ctx = context.WithValue(ctx, activateKey{}, true)
	patch := model.Record{}
	if m, declared := r.MoveByName(model.ActivateMove); declared {
		ctx = context.WithValue(ctx, wantKey{}, m.Name)
		patch[m.Field] = m.To
	}
	hint, hasHint := r.HintField(d)
	rec, found, err := finish(ctx, tx, r, model.OpPatch, id, ifMatch, func(old model.Record) (model.Record, error) {
		if err := checkGenerated(r, old, patch); err != nil {
			return nil, err
		}
		merged := model.Record(MergePatch(old, patch, true))
		model.StripSystem(merged)
		return model.StampUpdate(old, merged, by), nil
	}, func(old, rec model.Record, shown map[string]model.Cond) (model.Record, bool, error) {
		// the state checks come after the rule and the scope (target), so a caller who may not get the record learns nothing of its state: its 404 is the same
		if old[d.Name] != nil { // a second activate: refused, and it makes nothing
			return nil, false, newInvalid([]FieldError{{Field: "/" + d.Name, Code: model.CodeMoveRefused, Detail: "the record is already active: its value is shown once, when it is made"}})
		}
		if born, err := time.Parse(time.RFC3339Nano, fmt.Sprint(old["created_at"])); err != nil || !by.At.Before(born.Add(model.DigestTTL)) { // no stamp fails closed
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
