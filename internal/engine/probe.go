// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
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
type Offers func(resource string, rec model.Record) []model.Action

type deniedKey struct{ resource, id string } // id "" is the collection

// Denied holds the operations the rule denies now, among those a document offers.
type Denied map[deniedKey]map[model.Action]bool

// Has says whether op of record id of resource (id "": the collection) is left out of the document.
func (d Denied) Has(resource, id string, op model.Action) bool { return d[deniedKey{resource, id}][op] }

// prober is the probe of one read: its memo and its single panic log live as long as the read's View, never longer, and never
// in a write (a /batch item must see the writes before it).
type prober struct {
	tx       model.Tx
	offers   Offers
	memo     *memo
	panicked bool
	denied   Denied
}

// newProber returns the probe of a read, nil when offers is nil. Every method of a nil *prober does nothing.
func newProber(tx model.Tx, offers Offers) *prober {
	if offers == nil {
		return nil
	}
	return &prober{tx: tx, offers: offers, memo: &memo{gets: map[[2]string]getAnswer{}, lists: map[string][]map[string]any{}}, denied: Denied{}}
}

// result is the probe's answer; nil *prober answers nil, which denies nothing.
func (p *prober) result() Denied {
	if p == nil {
		return nil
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
		denied, err := p.denies(ctx, r, op, old)
		if err != nil {
			return err
		}
		if denied {
			k := deniedKey{r.Name, id}
			if p.denied[k] == nil {
				p.denied[k] = map[model.Action]bool{}
			}
			p.denied[k][op] = true
		}
	}
	return nil
}

// denies asks the rule of r about op as the write would, with these shapes: an update and a patch with New equal to Old (the
// write that changes nothing: a real record, never nil), a create with New nil, a delete and a restore as the rule sees them. Only
// a Deny, or a scope that leaves the record out, says yes. An error of the rule, a panic, an InsufficientScope and a token that lacks the scope (the check of WithScopeCheck) say no: the
// control stays, so that a client that sends the request gets the 403 that carries the step-up. An error of the database is the
// read's error.
func (p *prober) denies(ctx context.Context, r model.Resource, op model.Action, old model.Record) (bool, error) {
	var rec model.Record
	if op == model.ActionUpdate || op == model.ActionPatch {
		rec = old
	}
	rd := &reader{tx: p.tx, peers: r.Peers, memo: p.memo, panicked: &p.panicked}
	// ponytail: each Exists of the scope that this reaches is one read of the transaction, for each record and each control of a page
	// (the memo shares only equal reads); judge a page as one SQL (id IN (page) AND scope) when a measure shows it.
	req := request(ctx, r, op)
	if m, ok := r.MoveByName(string(op)); ok && old != nil { // a move is asked as the write would: a patch that makes it, its input left out
		req.Op, req.Move = model.ActionPatch, m.Name
		rec = maps.Clone(old)
		if !m.Any {
			rec[m.Field] = m.To
		}
		for _, in := range m.Input {
			delete(rec, in)
		}
	}
	req.Old, req.New = old, rec
	fs, err := scopeWith(ctx, rd, r, req)
	if ref, refused := errors.AsType[*model.Refusal](err); refused {
		return ref.Cause == nil && len(ref.Scopes) == 0, nil // a denial; a rule that failed has a cause, a token that lacks a scope its scopes
	}
	if err != nil {
		return false, err
	}
	if old == nil { // a create has no record to leave out; its New is nil
		return false, nil
	}
	in, err := model.Matches(p.tx, fs, old)
	return !in, err
}

// Probe is the probe of the document of a write's answer: it reads the record id of r, in any state, in a View of s and says
// which of its offered controls the rule denies now. An error is returned for the caller to ignore: the answer of a write that is
// committed is not to fail for a hint.
func Probe(ctx context.Context, s model.Store, r model.Resource, id string, offers Offers) (Denied, error) {
	var d Denied
	err := s.View(ctx, func(tx model.Tx) error {
		rec, ok, err := tx.Get(r.Name, id)
		if err != nil || !ok {
			return err
		}
		p := newProber(tx, offers)
		if err = p.records(ctx, r, []model.Record{rec}, false); err == nil {
			d = p.result()
		}
		return err
	})
	return d, err
}
