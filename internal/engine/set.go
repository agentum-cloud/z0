// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// setPage is how many records one read of a set takes; the set itself has no bound.
const setPage = 500 //mutant:equivalent const-swap the page size changes how many reads a set takes, never which records it holds

// listAll is the ids of every live record of resource that q's filters pick, read setPage at a time in the order (created_at, id), until a read
// finds none: a page of large records is cut short at model.PageBytes before the set ends, so a short page is no end.
func listAll(tx model.Tx, resource string, q model.Query) ([]string, error) {
	q.SortField, q.SortType, q.Limit = "created_at", model.Time, setPage
	var ids []string
	for {
		recs, err := tx.List(resource, q)
		if err != nil {
			return nil, err
		}
		if len(recs) == 0 {
			return ids, nil
		}
		for _, rec := range recs {
			id, _ := rec["id"].(string)
			ids = append(ids, id)
		}
		last := recs[len(recs)-1]
		q.After = &model.Position{Value: last["created_at"], ID: fmt.Sprint(last["id"])}
	}
}

// planned is a member of a set write, judged and not yet written: its context (its own queue, on the chain of the Do), the record as stored, the
// record the patch and the Hook leave (nil for a delete) and the reader that keeps the field mask of its decision.
type planned struct {
	ctx      context.Context
	id       string
	old, rec model.Record
	rd       *reader
}

// WriteWhere is the delete (op OpDelete) or the merge patch (op OpPatch, with patch) of every member of resource that conds pick, as ONE write of
// the Do, and the number of members. A member is judged as tx.Delete or tx.Patch of its id judges it (the get, the Hook, the rule with the mask of a
// patch, its cascade with the depth bound), every member on the snapshot BEFORE any write of the set or any write a Hook queues; one refusal
// refuses the whole and nothing is written. Then each member is written once (the writes of all in one round trip, Tx.UpdateAll, each with its own
// announcement), with one event and the rows its handlers select, and the cascades
// run (a record two members reach is written once). Check B is judged once for the set, after every write: members that name each other pass, a
// live record outside the set that names one refuses the whole. There is no cap of writes: neither the members nor the cascade children count
// against maxInner. The answer counts the members only, never a cascade child. A Do's only. (SetWrite's each_then_set and dup_child_one_event
// state the rest: the set commits when each member would, and a record two members reach is one write.)
// Law: SetWrite.set_is_each
func (h *Handle) WriteWhere(resource string, op model.Op, patch map[string]any, conds []model.Cond) (int, error) {
	r, ok := h.peers[resource]
	if !ok {
		return 0, fmt.Errorf("z0.Do: the app has no resource %q", resource)
	}
	if r.Private { // no operation: only the cascade of a record it names deletes its rows (queueCascade)
		return 0, &model.Refusal{Resource: resource} //mutant:equivalent const-swap the count beside an error is never read (Tx.DeleteWhere, PatchWhere)
	}
	if h.q != nil || op != model.OpDelete && op != model.OpPatch {
		return 0, errors.New("z0: a set write is a delete or a patch of a Do")
	}
	if op == model.OpPatch {
		if _, err := prepPatch(r, &patch, ""); err != nil {
			return 0, err
		}
	}
	// the rows' reads of the set, the list of its members and the judgement of each, on the one snapshot before any write of the set: the table in
	// force is read once for the set, before any write, and every member is judged on it (SetWrite.set_is_each)
	m := newMemo()
	ids, err := h.members(r, conds, m)
	if err != nil {
		return 0, err
	}
	rows := &setRows{tx: h.tx}
	ctx := context.WithValue(h.ctx, rowsKey{}, rows)
	for _, id := range ids { // a record once in the Do: a cascade child that is a member is not queued again, and none counts against maxInner
		k := [2]string{r.Name, id}
		if h.chain.seen[k] {
			return 0, fmt.Errorf("z0.Do: the record %s %s is written twice in one Do", r.Name, id)
		}
		h.chain.seen[k] = true
	}
	plan := make([]planned, 0, len(ids))
	for _, id := range ids {
		p := planned{ctx: begin(ctx, h.by), id: id}
		var mk func(model.Record, map[string]bool) (model.Record, error)
		var body model.Record
		if op == model.OpPatch { // as OpPatch: the caller's mask, then the guards on the body after the rule (finish)
			p.ctx, body = withBody(p.ctx, NamesOf(patch)), patch
			mk = func(old model.Record, hidden map[string]bool) (model.Record, error) {
				if errs := madeFaults(r, patch); errs != nil {
					return nil, newInvalid(errs)
				}
				return mergeChecked(r, old, patch, h.by, hidden)
			}
		}
		_, found, err := finishIn(p.ctx, &reader{tx: h.tx, peers: r.Peers, memo: m}, r, op, id, 0, body, mk, func(old, rec model.Record, rd *reader) (model.Record, bool, error) {
			p.old, p.rec, p.rd = old, rec, rd
			if op == model.OpDelete { // the children are read and queued on the snapshot; they are deleted after their parent, as a delete of one does
				return nil, true, queueCascade(p.ctx, h.tx, r, id)
			}
			return nil, true, nil
		})
		if err != nil {
			return 0, err
		}
		if !found { // a member the rows hide from the writer, or one its write may not reach: the per-record write's 404, for the whole
			return 0, model.ErrNotFound
		}
		plan = append(plan, p)
	}
	if op == model.OpDelete { // the members are deleted in this transaction: a child's check B does not count a member that names it
		if h.chain.queued == nil {
			h.chain.queued = map[[2]string]bool{}
		}
		for _, id := range ids {
			h.chain.queued[[2]string{r.Name, id}] = true
		}
	}
	// every member staged, then the writes of all in one round trip, each with its own announcement (the audit trigger reads each write's own),
	// then the rest of each member's commit: its bumps, its rows and its queue (its cascade)
	ws, ss := make([]model.Announced, len(plan)), make([]staged, len(plan))
	for i, p := range plan {
		rec := p.rec
		if op == model.OpDelete {
			rec = model.StampDelete(p.old, h.by)
		}
		p.rd.memo = nil // the writes begin: a read of the commit sees them
		s, err := stage(p.ctx, h.tx, r, op, p.old, rec, h.by, p.rd)
		if err != nil {
			return 0, err //mutant:equivalent const-swap the count beside an error is never read (Tx.DeleteWhere, PatchWhere)
		}
		ws[i], ss[i] = model.Announced{Rec: rec, Op: op, Action: s.move, Hidden: s.hidden, Secrets: changedSecrets(r, p.old, rec)}, s
	}
	if err := h.tx.UpdateAll(r.Name, ws); err != nil {
		return 0, gone(r.Name, err)
	}
	for i, p := range plan {
		if _, err := ss[i].written(p.ctx, h.tx, r, op, p.old, ws[i].Rec, h.by, p.rd.mask); err != nil {
			return 0, err
		}
	}
	if op == model.OpDelete {
		for _, p := range plan {
			if err := checkNotNamed(p.ctx, h.tx, r, p.id); err != nil {
				return 0, err
			}
		}
	}
	if len(rows.ms) > 0 { // every row of the set, one statement
		if err := h.tx.EnqueueAll(rows.ms); err != nil {
			return 0, err
		}
	}
	return len(plan), nil
}

// members are the ids of the live records of r that conds pick, as the writer's list reads them: the scope of the list rule and the filters on the
// masked values (a filter on a field the writer's mask hides holds only where the field is shown), never a WHERE of its own on a value the writer
// cannot read. A handler's set reads the records as stored: nothing leaks to a handler's code, and each record is judged as it is written, so one
// the rows hide from the handler refuses the whole (target answers it not found: SetWrite's handler_set_exact). Two stores that agree on what
// the writer can read have the same members (members_noninterference).
// The rows are read through m, the memo of the set.
// Law: SetWrite.members_are_list
func (h *Handle) members(r model.Resource, conds []model.Cond, m *memo) ([]string, error) {
	fs, err := r.Scope(conds)
	if err != nil {
		return nil, err
	}
	q := model.Query{Filters: fs}
	if model.InternalFrom(h.ctx) == "" {
		rd := &reader{tx: h.tx, peers: r.Peers, memo: m}
		sc, err := scopeWith(h.ctx, rd, r, request(h.ctx, r, model.OpList))
		if err != nil {
			return nil, err
		}
		q.Filters = slices.Concat(maskedWhere(maskOf(r, rd.mask), q.Filters), sc)
	}
	return listAll(h.tx, r.Name, q)
}

// maskedWhere is fs with each comparison on a field of mask held only where that field is shown, at every level of the tree (maskQuery does it at
// the top, where a client's filter is): the filter of the masked value.
func maskedWhere(mask map[string][]model.Where, fs []model.Where) []model.Where {
	out := make([]model.Where, len(fs))
	for i, f := range fs {
		switch w, ok := mask[f.Field]; {
		case f.Sub != nil:
			f.Sub = maskedWhere(mask, f.Sub)
		case ok:
			f = model.Where{Cmp: model.All, Sub: append(slices.Clip(w), f)}
		}
		out[i] = f
	}
	return out
}
