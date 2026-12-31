// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// The probe: a document offers a write control only when the Rule would not refuse it now. The rule is asked, read-only, in the
// snapshot of the read that draws the document and before a Secret is hidden, once for each control of each record drawn (an
// embedded target too). A control left out is a promise of a refusal; a control offered is never a promise (a hook, a unique
// index, a stale version, the clock or contention can still refuse the write).

// Offers names the write operations a document offers for rec of the resource: the controls of the table of operations that its
// state needs. With rec nil it names those of the collection (create). nil Offers: nothing is probed (a plain JSON read draws no
// controls).
type Offers func(resource string, rec model.Record) []model.Op

type deniedKey struct{ resource, id string } // id "" is the collection

// Denied holds the operations the rule denies now, among those a document offers, and the fields the patch of a record offered may
// change.
type Denied struct {
	ops      map[deniedKey]map[model.Op]bool
	writable map[deniedKey][]string
	waits    map[deniedKey]map[model.Op]bool
	steps    map[deniedKey]map[model.Op]Step
}

// Step is what the document of one record says of a step that the state of the record takes and the rows refuse this caller now: the table and the row
// that refuse it, with the title of the row, "" for none.
type Step struct{ Table, Row, RowTitle string }

// Refused is the [Step] op of record id of resource, which Has leaves out and which waits for nobody's approval: an action that moves a field, of the one
// record that is read, that the engine serves itself. It says no more than the 403 of the same request, and grants nothing.
func (d Denied) Refused(resource, id string, op model.Op) (Step, bool) {
	s, ok := d.steps[deniedKey{resource, id}][op]
	return s, ok
}

// Waits says op of record id of resource, which Has leaves out, only waits for the approval of others: the document of one record says so, that of a
// page never (it asks the rule a second time).
// Law: Controls.delete_offered_waits_or_never
func (d Denied) Waits(resource, id string, op model.Op) bool {
	return d.waits[deniedKey{resource, id}][op]
}

// Has says whether op of record id of resource (id "": the collection) is left out of the document.
// Law: Controls.absent_exact_iff
func (d Denied) Has(resource, id string, op model.Op) bool { return d.ops[deniedKey{resource, id}][op] }

// Writable is the `writable` member of the patch control of record id of resource: the names of the fields the person may change, in
// the order of the schema (never nil: the empty list says none is offered), and false when the control has no member (nothing limits
// a field, or the rule did not say). It is a hint: the write is judged anew.
// Law: Writable.writable_covers
func (d Denied) Writable(resource, id string) ([]string, bool) {
	w, ok := d.writable[deniedKey{resource, id}]
	return w, ok
}

// prober is the probe of one read: its memo lives as long as the read's View, never longer, and never in a write (a /batch item must
// see the writes before it).
type prober struct {
	tx     model.Tx
	offers Offers
	memo   *memo
	denied Denied
	one    bool // the record probed now is the one that is read, not one of a page: what waits is asked too
}

// newProber returns the probe of a read, nil when offers is nil. Every method of a nil *prober does nothing.
// Law: Layers.layers_conjoin
func newProber(tx model.Tx, offers Offers) *prober {
	if offers == nil {
		return nil
	}
	return &prober{tx: tx, offers: offers, memo: newMemo(), denied: Denied{ops: map[deniedKey]map[model.Op]bool{}, writable: map[deniedKey][]string{}, waits: map[deniedKey]map[model.Op]bool{}, steps: map[deniedKey]map[model.Op]Step{}}}
}

// record probes the one record of r that is read, as records does, and what waits for the approval of others besides.
func (p *prober) record(ctx context.Context, r model.Resource, rec model.Record) error {
	if p == nil {
		return nil
	}
	p.one = true
	defer func() { p.one = false }()
	return p.records(ctx, r, []model.Record{rec}, false)
}

// result is the probe's answer; nil *prober answers none, which denies nothing.
func (p *prober) result() Denied {
	if p == nil {
		return Denied{}
	}
	return p.denied
}

// records probes the records of r a document draws, as the stored rows are (not yet hidden). A store that read them for an answer
// (hidden) has already left a Secret field out, so a resource that has one is read again, by id, as stored: the rule sees what it
// sees in a get. A record that read does not return (a page cut at the size cap) is not probed, so it keeps its controls.
func (p *prober) records(ctx context.Context, r model.Resource, recs []model.Record, hidden bool) error {
	if p == nil {
		return nil
	}
	if hidden && slices.ContainsFunc(r.Fields, func(f model.Field) bool { return f.Secret }) {
		var err error
		if recs, err = p.stored(r, recs); err != nil {
			return err
		}
	}
	for _, rec := range recs {
		id, _ := rec["id"].(string)
		if err := p.ops(ctx, r, id, rec); err != nil {
			return err
		}
	}
	return nil
}

// stored reads recs again by id, Secret fields and deleted records included.
func (p *prober) stored(r model.Resource, recs []model.Record) ([]model.Record, error) {
	ids := make([]any, 0, len(recs))
	for _, rec := range recs {
		ids = append(ids, rec["id"])
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return p.tx.List(r.Name, model.Query{
		Filters:   []model.Where{{Field: "id", Type: model.Ref, Cmp: model.In, Value: ids}},
		SortField: "created_at", SortType: model.Time, Limit: len(ids), IncludeDeleted: true,
	})
}

// collection probes the controls of the collection of r (create).
func (p *prober) collection(ctx context.Context, r model.Resource) error {
	if p == nil {
		return nil
	}
	return p.ops(ctx, r, "", nil)
}

func (p *prober) ops(ctx context.Context, r model.Resource, id string, old model.Record) error {
	for _, op := range p.offers(r.Name, old) {
		denied, waits, step, writable, err := p.denies(ctx, r, op, old)
		if err != nil {
			return err
		}
		k := deniedKey{r.Name, id}
		if denied {
			if p.denied.ops[k] == nil {
				p.denied.ops[k], p.denied.waits[k], p.denied.steps[k] = map[model.Op]bool{}, map[model.Op]bool{}, map[model.Op]Step{}
			}
			p.denied.ops[k][op], p.denied.waits[k][op] = true, waits
			if step != nil {
				p.denied.steps[k][op] = *step
			}
		}
		if writable != nil {
			p.denied.writable[k] = writable
		}
	}
	return nil
}

// denies asks the rule of r about op as the write would, with these shapes: an update and a patch with New equal to Old (the
// write that changes nothing: a real record, never nil), a create with New nil, a delete and a restore as the rule sees them. Only
// a Deny, or a scope that leaves the record out, says yes (for a patch not when a row could not be judged: no verdict, the control
// stays and offers no field). An error of the rule, an InsufficientScope, a token that lacks the scope (the check of `Principal.CheckScopes`) and a refusal a stronger login lifts (Why.StepUp) say no: the
// control stays, so that a client that sends the request gets the 403 or the 401 that carries the step-up. An error of the database is the
// read's error. For a patch the same ask also gives writable, the `writable` member of its control (see [Denied.Writable]): the fields
// a patch body may name that the person may change, from the one evaluation of the rule: no extra rule call, and at most one read per
// distinct limiting-row or mask condition that reads data, per record; the empty list, never none, when the control
// stays and no verdict came (an error of the rule, a missing scope, a step-up, a row no row decided); nil for every other operation, when
// the rule says nothing of fields, and when nothing limits a field and the mask hides nothing on the record.
//
// The action of a module's route that asks the rows itself (model.Served.AsksRows) is asked as its handler's own question is, and offered on a yes and on
// the step-up alone.
//
// waits says a denied operation that the state of the record allows only waits for the approval of others ([waiting]), asked for the one record read; step
// is what the document says of one that waits for nobody and is a step of the record ([refusedStep]).
// Law: OverridePaths.marked_as_rest
func (p *prober) denies(ctx context.Context, r model.Resource, op model.Op, old model.Record) (denied, waits bool, step *Step, writable []string, err error) {
	var rec model.Record
	possible := true           // the state of the record takes the action
	asked := false             // the action is a route's
	moves := false             // it is an action that moves a field, and the engine's
	ctx = model.WithProbe(ctx) // the refusal hides the control and is sent to no one: no row nearest is named
	if op == model.OpPatch {
		ctx = model.WithWritesAsked(ctx)
	}
	if op == model.OpUpdate || op == model.OpPatch {
		rec = old
	}
	rd := &reader{tx: p.tx, peers: r.Peers, memo: p.memo}
	// ponytail: an Exists of the scope is one read of the transaction for each record of a page, shared by its controls (memoTx);
	// judge a page as one SQL (id IN (page) AND scope) when a measure shows it.
	req := request(ctx, r, op)
	for _, q := range r.Reads {
		if q.Name != string(op) || len(q.Required) == 0 {
			continue
		}
		for _, field := range q.Required {
			if _, shown := old[field]; !shown {
				return true, false, nil, nil, nil
			}
		}
		req.Op, req.Action = model.OpPatch, q.Name
		in, e := admits(ctx, rd, r, req, old, old)
		if errors.Is(e, model.ErrForbidden) {
			return true, false, nil, nil, nil
		}
		return !in, false, nil, nil, e
	}
	if d, digest := r.DigestField(); digest && IsCoreMove(r, string(op)) && old != nil {
		// the activate of a Digest resource is for a chain of persons, on a pending record in its window; the regenerate, on an active one: the
		// write is 403 or not found for any other
		activate := string(op) == model.ActionActivate
		if !model.ActorFrom(ctx).Persons() || (old[d.Name] == nil) != activate || activate && !model.InWindow(old, req.At) {
			return true, false, nil, nil, nil
		}
		id, _ := old["id"].(string)
		ctx = withCore(ctx, r, id, string(op)) // asked as core's action, as OpActivate and OpRegenerate ask it
		if _, declared := r.ActionByName(string(op)); !declared {
			req.Op, req.Action, rec = model.OpPatch, string(op), maps.Clone(old) // no field to derive it from: asked as the write asks it, a patch that is the action
		}
	}
	if m, ok := r.ActionByName(string(op)); ok && old != nil { // an action is asked as the write would: a patch that makes it, its input left out
		if asked = m.Served != nil; asked { // (only a route that asks the rows is probed: rest.controlOps)
			ctx = asOwnerOf(ctx, r, m)
		}
		possible, moves = m.Field == "" || m.Offered(old), m.Field != "" && !asked
		req.Op, req.Action = model.OpPatch, m.Name
		rec = maps.Clone(old)
		if !m.Any && m.Field != "" {
			rec[m.Field] = m.To
		}
		for _, in := range m.Input {
			delete(rec, in)
		}
	}
	in, err := admits(ctx, rd, r, req, old, rec)
	if ref, refused := errors.AsType[*model.Refusal](err); refused {
		// a denial; a rule that failed has a cause, a token that lacks a scope its scopes, a refusal a stronger login lifts its step-up
		denied = (asked || ref.Cause == nil && len(ref.Scopes) == 0) && (ref.Why == nil || !ref.Why.StepUp) // of a route, a rule that fails refuses before the handler: nothing is offered
		if op == model.OpPatch && denied && ref.Why != nil && ref.Why.Code == model.CodeUndetermined {
			denied = false // a row no row decided (a deny or an allow row the record cannot be judged by): no verdict, so the control of a patch stays
		}
		if !denied && op == model.OpPatch {
			writable = []string{} // the control stays and nothing was judged: it offers no field, and the server judges on submit
		}
		if denied && p.one && possible {
			err = waiting(ctx, rd, r, err, old, rec, asksOf(r, req, old, rec)...)
			if _, still := errors.AsType[*model.Refusal](err); !still {
				return false, false, nil, nil, err
			}
			if waits = ref.Approvable; moves && !waits {
				if step, err = refusedStep(ctx, rd, r, ref, old, rec, asksOf(r, req, old, rec)); err != nil {
					return false, false, nil, nil, err
				}
			}
		}
		return denied, waits, step, writable, nil
	}
	if err != nil || !in {
		return !in && err == nil, false, nil, nil, err
	}
	if op == model.OpPatch {
		writable, err = writableOf(r, rd, rec)
	}
	return false, false, nil, writable, err
}

// refusedStep is what the document of old says of a step that the caller has no control for, whose refusal is ref: the row that refuses it, as the facts told to
// them have it on the record the step leaves and on the stored one, which is then the row of the 403. It is nil where those facts do not settle both
// ([model.Resource.Tells]), or one row refuses the one and another row the other, so that the step stands in the document, or does not, by nothing the caller may
// not read. It is nil too where no row had a word in it (a module's claim, a rule that failed) or nobody asks: a visitor is asked for a token and never told what
// a rule holds. The Hook of the resource is not run.
// Law: Controls.refused_is_so
func refusedStep(ctx context.Context, rd *reader, r model.Resource, ref *model.Refusal, old, rec model.Record, asks []model.Request) (*Step, error) {
	if a := model.ActorFrom(ctx); a.ID == "" || a.Anonymous || r.Tells == nil || !byRows(ref) || len(asks) != 1 {
		return nil, nil
	}
	var row model.RowName
	told, err := askAgain(ctx, rd, r, old, rec, asks, func(ctx context.Context, rd model.Reader, req model.Request, one model.Record, holds func(model.Cond) (bool, error)) (bool, error) {
		its, told, err := r.Tells(ctx, rd, req, one, holds)
		if row.Key != "" && its.Key != "" && its != row {
			return false, err // which of the two the 403 names may hang on any other row, also on one that is not told
		}
		row = cmp.Or(row, its)
		return told, err
	})
	if err != nil { //mutant:equivalent drop-cond askAgain says no with every error, and a no returns the same err
		return nil, err
	}
	if !told || row.Key == "" {
		return nil, err
	}
	return &Step{Table: ref.Why.Table, Row: row.Key, RowTitle: row.Title}, nil
}

// writableOf is the `writable` member of the patch control of rec, which the rule allowed: nil (no member) when the rule said nothing of
// fields, or when a true allow row of the patch and one of the get list no fields and the mask hides no field a patch may name on rec;
// else the fields a patch body may name (model.Field.Patchable), in the order of the schema, that a true allow row of the patch gives and
// the get shows (rd.mask, the mask of the same decision). A condition core cannot test lists nothing. The conditions are the ones the
// rule's single evaluation made: no extra rule call, and at most one read per distinct condition that reads data, for the record (one AskOnce serves
// all its conditions).
func writableOf(r model.Resource, rd *reader, rec model.Record) ([]string, error) {
	w := rd.writes
	if w == nil {
		return nil, nil
	}
	tx := model.AskOnce(rd.readTx()) // one record: every condition asks the same Tx, so a read (a list, an aggregate) is made once
	on := model.HoldsOn(r, tx, rec)
	holds := func(c model.Cond) (bool, error) { // a condition core cannot test lists nothing (it is a hint)
		if _, err := r.Scope([]model.Cond{c}); err != nil {
			return false, nil
		}
		return on(c)
	}
	var names []string // the fields a patch body may name (model.Field.Patchable)
	for _, f := range r.Fields {
		if f.Patchable() {
			names = append(names, f.Name)
		}
	}
	return w.Names(names, rd.mask, holds)
}

// Probe is the probe of the document of a write's answer: it reads the record id of r, in any state, in a View of s and says which of its offered controls the
// rule denies now. It is asked of the record as a get shows it to the caller, as [GetExpand] asks it, so the answer of a write says what the read of the same
// record says; one that the caller cannot get any more offers nothing. An error is returned for the caller to ignore: the answer of a write that is
// committed is not to fail for a hint.
func Probe(ctx context.Context, s model.Store, r model.Resource, id string, offers Offers) (Denied, error) {
	var d Denied
	err := s.View(ctx, func(tx model.Tx) error {
		p := newProber(tx, offers)
		rec, ok, shown, err := getMask(unchecked(ctx), tx, r, id, true) // (a token that writes and has no scope to read goes on by the controls)
		if _, refused := errors.AsType[*model.Refusal](err); refused || err == nil && !ok {
			if rec, ok, err = tx.Get(r.Name, id); err != nil || !ok {
				return err
			}
			d = p.none(r, id, rec)
			return nil
		}
		if err != nil {
			return err
		}
		one := []model.Record{rec}
		if err = mask(tx, r, one, shown); err != nil {
			return err
		}
		if err = p.record(ctx, r, one[0]); err == nil {
			d = p.result()
		}
		return err
	})
	return d, err
}

// none denies every operation that a document offers for rec.
func (p *prober) none(r model.Resource, id string, rec model.Record) Denied {
	if p == nil {
		return Denied{}
	}
	ops := map[model.Op]bool{}
	for _, op := range p.offers(r.Name, rec) {
		ops[op] = true
	}
	return Denied{ops: map[deniedKey]map[model.Op]bool{{r.Name, id}: ops}}
}
