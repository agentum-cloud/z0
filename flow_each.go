// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The each step of the driver (docs/flow.md, "The definition"): a list read once, its items run one at a time, in order, each through the steps of the
// body, then a join. Every part is a row of the run: the snapshot at <each>:items (the list, made already over in one write, or the incident that the
// list is too long), a row for each body step of each item at <each>:<i>:<sub> (i is the position in the snapshot, so the key of a call is
// run:each:i:sub:try), and the join at <each> (count and failed). A runner that dies is replaced by one that reads the same rows.

// each does the next of an each step: its snapshot, its items, its join.
// Law: FlowEach.item_judged_at_send
func (r *flowRunner) each(run map[string]any, tag string, def any, steps []fl.Step, s fl.Step, rows map[string]map[string]any, rd fl.Reading) (bool, error) {
	try := tryOf(run)
	snap := rows[fl.SnapshotNode(s.ID)]
	if snap == nil || flowStr(snap, "status") == fl.StepFailed && tryOf(snap) < try { // none, or one an operator retried past: the list is made again
		at := stepInstant()               // the instant of the each: its `when`, its filters, and the snapshot and the join that keep it
		if snap == nil && s.When != nil { // the snapshot is the row that is there: `when` is judged once, before it
			switch t, err := fl.Judge(s.When, at, r.Engine.Ops.FoldOf(def), r.Engine.Ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.WhyWhen, s.ID)
			case t == model.TriFalse:
				return r.Skip(s, try, at)
			}
		}
		return r.snapshot(run, tag, def, s, rd, steps, rows, at)
	}
	if flowStr(snap, "status") == fl.StepFailed { // the failure of this try: the run stops, the rows stay
		return false, r.incident(tag, cmp.Or(flowStr(outcomeOf(snap, "no"), "code"), fl.WhyCall), s.ID)
	}
	items, _ := outcomeOf(snap, "ok")["items"].([]any)
	failed := 0
	for i, x := range items {
		if r.Ctx.Err() != nil { // the lease of the delivery is short: go on in the next one, which costs no attempt
			return false, &outbox.WaitError{At: wall()}
		}
		item, _ := x.(map[string]any)
		ird := fl.Reading{Input: rd.Input, Done: maps.Clone(rd.Done), Item: item, Each: s.ID}
		bad, done, err := r.item(run, tag, def, steps, s, i, ird, rows)
		if !done {
			return false, err
		}
		if bad {
			failed++
		}
	}
	b := stepBody(r.ID, s, try, "", fl.DecidedAt(snap)) // the each's own instant, which its `end` reads
	b["status"], b["outcome"] = fl.StepCompleted, map[string]any{"ok": map[string]any{"count": len(items), "failed": failed}}
	return r.MakeRow(b)
}

// snapshot lists the records of the each as the run's account and makes the row of the list: the items (the id and the fields the body names), or
// the incident that the list has more records than z0.flow.each_max or more bytes than a JSON value may hold, or that the plan of the compensation of the
// run (every each of it and every step with a compensate) would. Never a prefix: no item runs on a cut list. The filters are bound at at, which
// the row keeps.
func (r *flowRunner) snapshot(run map[string]any, tag string, def any, s fl.Step, rd fl.Reading, steps []fl.Step, rows map[string]map[string]any, at time.Time) (bool, error) {
	node, try := fl.Step{ID: fl.SnapshotNode(s.ID)}, tryOf(run)
	_, res, found := r.Engine.Ops.Find(s.Each.Operation)
	if !found {
		return r.refused(node, try, http.StatusNotFound, fl.CallOperationGone, at)
	}
	bound, ok := r.Engine.Ops.Values(s.Each.Operation, s.Each.Parameters, r.Engine.Ops.Env(def, steps, rd, at))
	q := url.Values{}
	for k, v := range bound {
		if v == nil { // a filter on NULL lists nothing it means
			ok = false
		}
		q.Set(k, fmt.Sprint(v))
	}
	if !ok {
		return false, r.incident(tag, fl.WhyValue, s.ID) //mutant:equivalent negate-bool the run is an incident: a drive again reads it and stops
	}
	as := r.Engine.Host.AsCall(context.WithoutCancel(r.Ctx), run, fl.KeyForward, node.ID, "") // a list: no write, so no row to fence
	most := r.Engine.Host.EachMax(r.Ctx)
	recs, code := r.listAll(as, "/"+res.Plural, q, most+1)
	switch {
	case code == http.StatusOK:
	case code >= 400 && code < 500 && code != 408 && code != 429:
		why := fl.CallReadRefused
		if code == http.StatusForbidden {
			why = fl.CallNotAllowed
		}
		return r.refused(node, try, code, why, at)
	default:
		return false, r.later()
	}
	b := stepBody(r.ID, node, try, "", at)
	items := make([]any, len(recs))
	for i, rec := range recs {
		it := map[string]any{}
		for _, f := range s.Each.Fields {
			it[f] = rec[f]
		}
		items[i] = it
	}
	kept := map[string]any{"items": items}
	enc, _ := json.Marshal(map[string]any{"ok": kept}) // the outcome as the row stores it
	switch {
	case len(recs) > most:
		b["status"], b["outcome"] = fl.StepFailed, map[string]any{"no": map[string]any{"code": fl.IncidentEachTooMany}}
	case len(enc) > model.MaxJSONBytes || fl.PlanBytes(steps, planItems(rows, s.ID, len(recs))) > model.MaxJSONBytes:
		b["status"], b["outcome"] = fl.StepFailed, map[string]any{"no": map[string]any{"code": fl.IncidentEachTooLarge}}
	default:
		b["status"], b["outcome"] = fl.StepCompleted, map[string]any{"ok": kept}
	}
	return r.MakeRow(b)
}

// planItems says how many items each each step of the run has for its plan: n for the one being snapshotted (id), the items of a snapshot that is
// completed for the others, none for one that is not made yet. The plan is one list for the whole run, so the bound is on all of them.
func planItems(rows map[string]map[string]any, id string, n int) func(each string) int {
	return func(each string) int {
		if each == id {
			return n
		}
		row := rows[fl.SnapshotNode(each)]
		if flowStr(row, "status") != fl.StepCompleted {
			return 0
		}
		items, _ := outcomeOf(row, "ok")["items"].([]any)
		return len(items)
	}
}

// item does the body of item i until each of its steps is over, one write at a time, deciding each step as advance does a plain one (a row that is
// there decides, `when` is judged once, a failure of this try is the incident, one of a lower try is made again unless its outcome is unknown:
// remade). The row it wrote is the one it
// reads next: every row of the run is read again only when the write was another runner's. failed says one of its steps ended in a refusal it
// expects; done is false when the delivery must end (err says how).
func (r *flowRunner) item(run map[string]any, tag string, def any, steps []fl.Step, s fl.Step, i int, rd fl.Reading, rows map[string]map[string]any) (failed, done bool, err error) {
	try := tryOf(run)
	for _, b := range s.Each.Body {
		sub := b
		sub.ID = fl.ItemNode(s.ID, i, b.ID)
		for {
			row := rows[sub.ID]
			if flowStr(row, "status") == fl.StepSkipped {
				break
			}
			if out, ok := fl.Kept(sub, row); ok {
				rd.Done[b.ID] = out
				failed = failed || flowStr(row, "status") == fl.StepFailed
				break
			}
			retried := false
			if flowStr(row, "status") == fl.StepFailed {
				if !remade(row, try) {
					return failed, false, r.incident(tag, cmp.Or(flowStr(outcomeOf(row, "no"), "code"), fl.WhyCall), sub.ID)
				}
				row, retried = nil, true
			}
			skip, at := false, stepInstant() // the instant of this item's step; a row that is there keeps its own (call)
			if b.When != nil && row == nil && !retried {
				switch t, err := fl.Judge(b.When, at, r.Engine.Ops.FoldOf(def), r.Engine.Ops.Slots(def, steps, rd)); {
				case err != nil || t == model.TriUnknown:
					return failed, false, r.incident(tag, fl.WhyWhen, sub.ID)
				case t == model.TriFalse:
					skip = true
				}
			}
			r.wrote = nil
			var again bool
			if skip {
				again, err = r.Skip(sub, try, at)
			} else {
				again, err = r.call(run, tag, def, steps, sub, row, rd, at)
			}
			if err != nil || !again {
				return failed, false, err
			}
			if r.wrote != nil {
				rows[sub.ID] = r.wrote
				continue
			}
			fresh, ok := r.rows()
			if !ok {
				return failed, false, r.later()
			}
			maps.Copy(rows, fresh)
		}
	}
	return failed, true, nil
}
