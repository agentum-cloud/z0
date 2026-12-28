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
// person with no Via and a holder may be given a value (made is true: the create is then also judged as the activate, activatedAtCreate); one
// with no holder, and no principal, is refused; any other principal gets the pending record: no value, no digest, no hint.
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

// activatedAtCreate is the person's create judged as the activate too, as OpActivate judges it: the Hook is run as the activate (Action
// activate, Old the pending record, the record the create would store as the one it is given: the status at the To of a declared action,
// the action's From held by pending), then the rule is asked the action activate (op patch) on the record the Hook left; when both allow,
// the digest and the hint are put in that record and the value is given to the holder. The answer is that record, and ok. A Hook or a
// table that refuses the activate (a refusal, a scope the token lacks) leaves the create as it is, pending, with no value, and the writes
// the Hook asked for are dropped: ok is false. A Hook's z0.StepUp is held until the rule allows the activate, and is then the answer (a 401, the
// key is not made). A record the Hook leaves in no legal step or other than the action makes (checkActivated), and an error of the database, are returned.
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
	ctx = withActivate(ctx, r, id) // core's activate, as OpActivate's
	if m, declared := r.ActionByName(model.ActionActivate); declared {
		if !m.Offered(pending) {
			return nil, false, nil
		}
		rec[m.Field] = m.To
	}
	req := request(ctx, r, model.OpPatch)
	req.Action, req.Old = model.ActionActivate, pending
	hooked, err := runHook(ctx, tx, r, req, rec, nil)
	stepUp := stepUpOf(err) // z0.StepUp: held as OpCreate holds it, the rule is asked first (a refusal of the rule leaves the key pending), and the 401 is the answer where it allows
	if stepUp != nil {
		err = nil
	} else {
		rec = hooked
	}
	if err == nil {
		if err = checkActivated(r, pending, rec, model.ActionActivate); err != nil {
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
	if stepUp != nil {
		return nil, false, stepUp
	}
	if err := checkActions(ctx, r, pending, rec, nil); err != nil { // after the rule, as finish holds them for the route's activate
		return nil, false, err
	}
	if err := give(tx, r, d, rec, h); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// checkActivated is the fault of a Hook that leaves, for an activate (the route's, or a create's), another record than the action makes: the
// field of the declared activate action at another value than its To (a status set back to pending would store a key with its digest and no
// way to tell it is active), or the digest or the hint changed. It is a refusal of the Hook, a 422, and nothing is stored.
func checkActivated(r model.Resource, old, rec model.Record, move string) error {
	if m, declared := r.ActionByName(model.ActionActivate); declared && move == model.ActionActivate && rec[m.Field] != m.To {
		return &HookRefusal{Msg: fmt.Sprintf("the hook of an activate must leave %q at %q", m.Field, m.To)}
	}
	kept := maps.Clone(rec)
	keepDigest(r, old, kept)
	if !reflect.DeepEqual(kept, rec) {
		return &HookRefusal{Msg: "the hook of an activate cannot set the digest or the hint: z0 makes them"}
	}
	return nil
}

// keepDigest puts the digest, the hint, the previous digest and the window end of rec back as old holds them (or removes them): the one
// write that changes them is mint or give (and OpRegenerate's own), after the Hook, so what a Hook of an update, a patch, an activate or a
// regenerate left in them is discarded.
func keepDigest(r model.Resource, old, rec model.Record) {
	d, ok := r.DigestField()
	if !ok {
		return
	}
	names := []string{d.Name}
	for _, f := range r.Fields {
		if f.Hint == d.Name || f.PreviousOf == d.Name || f.UntilOf == d.Name {
			names = append(names, f.Name)
		}
	}
	for _, n := range names {
		if v, stored := old[n]; stored {
			rec[n] = v
		} else {
			delete(rec, n)
		}
	}
}

// maxDraws bounds the redraws of give: a held digest of 256 random bits is never met twice, so more is a broken random source.
const maxDraws = 16

// give draws a value, stores its digest and hint in rec and hands the value to the holder. On a resource that keeps a previous digest it
// redraws, inside the write and never as a 409, while a live row of r holds the digest as its current or its previous one: the previous digest
// has no unique index. Without one, the unique index of the Digest field is the guard (a clash of 256 random bits is a 23505, retried once).
// Law: SecretDigest.rowsOkR_regen
func give(tx model.Tx, r model.Resource, d model.Field, rec model.Record, h *model.Holder) error {
	for range maxDraws {
		value, err := model.NewDigestValue(d)
		if err != nil {
			return err
		}
		sum := model.DigestHex(value)
		held, err := digestHeld(tx, r, d, sum)
		if err != nil {
			return err
		}
		if held {
			continue
		}
		rec[d.Name] = sum
		if hint, has := r.HintField(d); has {
			rec[hint.Name] = value[:min(hint.MaxLength, len(value))]
		}
		h.Set(d.Name, value)
		return nil
	}
	return fmt.Errorf("engine: %s: %d draws in a row met a held digest", r.Name, maxDraws)
}

// digestHeld says a live record of r holds the digest sum as its current digest or its previous one. A resource with no previous digest is
// not read: its Digest field is Unique (model.Field's check), so the index answers.
func digestHeld(tx model.Tx, r model.Resource, d model.Field, sum string) (bool, error) {
	prev, has := r.PreviousField(d)
	if !has {
		return false, nil
	}
	f := model.Where{Cmp: model.Any, Sub: []model.Where{{Field: d.Name, Type: model.String, Cmp: model.Eq, Value: sum}, {Field: prev.Name, Type: model.String, Cmp: model.Eq, Value: sum}}}
	rows, err := tx.List(r.Name, model.Query{Filters: []model.Where{f}, SortField: "created_at", SortType: model.Time, Limit: 1})
	return len(rows) > 0, err
}

// IsCoreMove says name is an action core makes itself on r: the activate of a Digest resource, and the regenerate of one that keeps a previous
// digest. Both show a value once, to a person with no Via; REST and a Do dispatch them through OpCoreMove.
func IsCoreMove(r model.Resource, name string) bool {
	d, ok := r.DigestField()
	if _, rotates := r.PreviousField(d); !ok || !rotates {
		return ok && name == model.ActionActivate
	}
	return name == model.ActionActivate || name == model.ActionRegenerate
}

// OpCoreMove is the core action name of r (IsCoreMove): OpRegenerate, or OpActivate.
func OpCoreMove(ctx context.Context, tx model.Tx, r model.Resource, name, id string, body model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	if name == model.ActionRegenerate {
		return OpRegenerate(ctx, tx, r, id, body, by, ifMatch)
	}
	return OpActivate(ctx, tx, r, id, body, by, ifMatch)
}

// purgeBatch is how many expired pending records one transaction of PurgePending reads.
const purgeBatch = 100

// PurgePending soft-deletes the live pending records (a Digest resource, no digest) whose window to activate has passed at now, in
// batches. A lookup excludes them before and after (they hold no digest, and are deleted); this only retires the rows. It is z0's own
// housekeeping: no Hook, no rule, no outbox row. It says how many it retired.
// It is the one soft delete of the engine besides OpDelete and deletePrivate, so it keeps INV as they do: check B (checkNotNamed) runs on each
// row in the row's transaction, and a row a live record still names stays live, logged once a run (it is of no use: its window has passed).
// The batches go on after the last row read (keyset), so a row kept live is not read again.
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
		for {
			type keptRow struct {
				id  string
				ref *Referenced
			}
			var rows []model.Record
			var kept []keptRow
			var n int
			err := s.Do(ctx, func(tx model.Tx) error { // run again from the start on a retry: its counts are its own
				var err error
				if rows, err = tx.List(r.Name, q); err != nil {
					return err
				}
				n, kept = 0, nil
				for _, old := range rows {
					id, _ := old["id"].(string)
					err := checkNotNamed(ctx, tx, r, id)
					if ref, named := errors.AsType[*Referenced](err); named {
						kept = append(kept, keptRow{id, ref})
						continue
					}
					if err != nil {
						return err
					}
					if err := tx.Update(r.Name, model.StampDelete(old, by)); err != nil {
						return err
					}
					n++
				}
				return nil
			})
			if err != nil {
				return total, err
			}
			total += n
			for _, k := range kept {
				slog.WarnContext(ctx, "z0: an expired pending record is not purged: a live record names it", "resource", r.Name, "id", k.id, "named_by", k.ref.Resource, "field", k.ref.Field)
			}
			if len(rows) == 0 {
				break
			}
			last := rows[len(rows)-1]
			q.After = &model.Position{Value: last["created_at"], ID: fmt.Sprint(last["id"])}
		}
	}
	return total, nil
}

// OpActivate makes the value of a pending record of r (one with a Digest field and no digest yet), the action "activate": it is for a person with
// no Via only (403), needs the holder of its REST row, and is refused when the record already holds a digest or its window has passed (24 h
// after its create, on the request's own instant). A resource that declares an action named activate (a Strict status pending to active)
// has that action made with it, in one write, so the Hook, the rule, the version and the outbox see one patch.
func OpActivate(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	d, ok := r.DigestField()
	if !ok {
		return nil, false, fmt.Errorf("engine: %s has no Digest field to activate", r.Name)
	}
	h := model.HolderFrom(ctx)
	ctx = withBody(model.WithoutHolder(begin(ctx, by)), NamesOf(body))
	if a := model.ActorFrom(ctx); !a.Persons() {
		return nil, false, &model.Refusal{Resource: r.Name} // before the record is read: nothing of it is told to a chain that is not persons
	}
	if h == nil {
		return nil, false, notMade(r, d, "it is made only by the activate of that route")
	}
	h.Reset()
	ctx = withActivate(ctx, r, id)
	patch := model.Record{}
	m, declared := r.ActionByName(model.ActionActivate)
	if declared {
		patch[m.Field] = m.To
	}
	// given is the Input and the To (reader.given): finish is told of no body, whose Strict field it would refuse
	var given model.Record
	rec, found, err := finish(ctx, tx, r, model.OpPatch, id, ifMatch, nil, func(old model.Record, _ map[string]bool) (model.Record, error) { // a core action: no field is outside it
		if err := checkGenerated(r, nil, body); err != nil { // the body is the client's: it may not name the digest, the hint or a field z0 or a module sets, with any value (no Input is one), so the answer reads no stored value before the rule
			return nil, err
		}
		for k, v := range body { // the members of a declared activate action's Input only; the undeclared action takes none
			if !declared || !slices.Contains(m.Input, k) {
				return nil, newInvalid([]FieldError{{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("field %q is not an input of the action %q", k, model.ActionActivate)}})
			}
			patch[k] = v
		}
		given = givenOf(r, patch, NamesOf(patch))
		return mergeChecked(r, old, patch, by, nil) // validated as a patch is: an input with an invalid value is refused
	}, func(old, rec model.Record, rd *reader) (model.Record, bool, error) {
		// the state checks come after the rule and the scope (target), so a caller who may not get the record learns nothing of its state: its 404 is the same
		if old[d.Name] != nil { // a second activate: refused, and it makes nothing
			return nil, false, newInvalid([]FieldError{{Field: "/" + d.Name, Code: model.CodeActionRefused, Detail: "the record is already active: its value is shown once, when it is made"}})
		}
		if !model.InWindow(old, by.At) {
			return nil, false, nil // not found, as a record no longer live
		}
		if err := give(tx, r, d, rec, h); err != nil { // after the Hook and the rule: nothing before this holds the value
			return nil, false, err
		}
		rd.given = given
		return done(commit(ctx, tx, r, model.OpPatch, old, rec, by, rd))
	})
	if err != nil || !found {
		h.Reset()
	}
	return rec, found, err
}

// OpRegenerate makes a new value of an active record of r (one whose Digest field holds a digest), the action "regenerate": the digest it held
// becomes the previous one, which still opens for the window of the setting of the PreviousOf field, counted from the request's own instant
// (by.At); a second regenerate replaces the previous digest at once. As the activate it is for a person with no Via only (403), needs the
// holder of its REST row, shows the value once, and takes no member. A pending record is refused (its action is the activate), a record no longer
// live is not found. The Hook and the rule see the action regenerate, on the record as it is.
// Law: SecretDigest.regenerate_overlap
func OpRegenerate(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	d, ok := r.DigestField()
	prev, hasPrev := r.PreviousField(d)
	until, hasUntil := r.UntilField(d)
	if !ok || !hasPrev || !hasUntil {
		return nil, false, fmt.Errorf("engine: %s has no Digest field with a previous digest to regenerate", r.Name)
	}
	h := model.HolderFrom(ctx)
	ctx = model.WithoutHolder(begin(ctx, by))
	if !model.ActorFrom(ctx).Persons() {
		return nil, false, &model.Refusal{Resource: r.Name} // before the record is read: nothing of it is told to a chain that is not persons
	}
	if h == nil {
		return nil, false, notMade(r, d, "it is made only by the regenerate of that route")
	}
	h.Reset()
	ctx = withCore(ctx, r, id, model.ActionRegenerate)
	rec, found, err := finish(ctx, tx, r, model.OpPatch, id, ifMatch, nil, func(old model.Record, _ map[string]bool) (model.Record, error) { // a core action: no field is outside it
		if err := checkGenerated(r, nil, body); err != nil { // with any value, as the activate's: the regenerate takes no member
			return nil, err
		}
		if len(body) > 0 { // the regenerate takes no member
			k := slices.Sorted(maps.Keys(body))[0]
			return nil, newInvalid([]FieldError{{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("field %q is not an input of the action %q", k, model.ActionRegenerate)}})
		}
		return mergeChecked(r, old, model.Record{}, by, nil)
	}, func(old, rec model.Record, rd *reader) (model.Record, bool, error) {
		if old[d.Name] == nil { // after the rule and the scope, as the activate's state checks are
			return nil, false, newInvalid([]FieldError{{Field: "/" + d.Name, Code: model.CodeActionRefused, Detail: "the record is pending: its value is made by the activate"}})
		}
		if err := give(tx, r, d, rec, h); err != nil { // after the Hook and the rule: nothing before this holds the value
			return nil, false, err
		}
		rec[prev.Name] = old[d.Name]
		rec[until.Name] = model.TimeText(by.At.Add(prev.Window(ctx)))
		return done(commit(ctx, tx, r, model.OpPatch, old, rec, by, rd))
	})
	if err != nil || !found {
		h.Reset()
	}
	return rec, found, err
}
