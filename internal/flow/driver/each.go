// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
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
func (r *Runner) each(run map[string]any, tag string, def any, steps []fl.Step, s fl.Step, rows map[string]map[string]any, rd fl.Reading) (bool, error) {
	try := tryOf(run)
	snap := rows[fl.SnapshotNode(s.ID)]
	if snap == nil || Str(snap, "status") == fl.StepFailed && tryOf(snap) < try { // none, or one an operator retried past: the list is made again
		at := StepInstant()               // the instant of the each: its `when`, its filters, and the snapshot and the join that keep it
		if snap == nil && s.When != nil { // the snapshot is the row that is there: `when` is judged once, before it
			switch t, err := fl.Judge(s.When, at, r.Engine.Ops.FoldOf(def), r.Engine.Ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.IncidentWhen, s.ID)
			case t == model.TriFalse:
				return r.Skip(s, try, at)
			}
		}
		return r.snapshot(run, tag, def, s, rd, steps, rows, at)
	}
	if Str(snap, "status") == fl.StepFailed { // the failure of this try: the run stops, the rows stay
		return false, r.incident(tag, cmp.Or(Str(outcomeOf(snap, "no"), "code"), fl.IncidentCall), s.ID)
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
func (r *Runner) snapshot(run map[string]any, tag string, def any, s fl.Step, rd fl.Reading, steps []fl.Step, rows map[string]map[string]any, at time.Time) (bool, error) {
	node, try := fl.Step{ID: fl.SnapshotNode(s.ID)}, tryOf(run)
	if _, _, found := r.Engine.Ops.Find(s.Each.Operation); !found {
		return r.refused(node, try, http.StatusNotFound, fl.IncidentOperationGone, at, nil)
	}
	recs, most, code, ok := r.listed(run, s.Each.Operation, s.Each.Parameters, r.Engine.Ops.Env(def, steps, rd, at), node.ID)
	switch {
	case !ok:
		return false, r.incident(tag, fl.IncidentValue, s.ID) //mutant:equivalent negate-bool the run is an incident: a drive again reads it and stops
	case code != http.StatusOK:
		return r.unlisted(node, try, code, at)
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
	case len(enc) > model.MaxJSONBytes || fl.PlanBytes(steps, PlanItems(rows, s.ID, len(recs))) > model.MaxJSONBytes:
		b["status"], b["outcome"] = fl.StepFailed, map[string]any{"no": map[string]any{"code": fl.IncidentEachTooLarge}}
	default:
		b["status"], b["outcome"] = fl.StepCompleted, map[string]any{"ok": kept}
	}
	return r.MakeRow(b)
}

// listed is the one list path of a run, of an each's snapshot and of a list step: the records of the list operation, filtered by params bound in
// env, read through the public list as the run's account under the key of the step node (the read filter of the table in force applies: a record
// the flow may not list is not there), every page up to the one that brings them past most, z0.flow.each_max, all in one read-only transaction
// (Host.Snapshot): the list is one instant's answer, so a record whose sort field a write changes between two pages is in it once, where it was. ok
// is false when a filter cannot be computed or is NULL (a filter on NULL lists nothing it means); code is the status of the list.
// Law: FlowEach.snapshot_whole_or_incident
func (r *Runner) listed(run map[string]any, operation string, params map[string]any, env condition.Env, node string) (recs []map[string]any, most, code int, ok bool) {
	_, res, _ := r.Engine.Ops.Find(operation)
	bound, field := r.Engine.Ops.Bind(fl.Step{Operation: operation, Parameters: params}, env)
	if field != "" {
		return nil, 0, 0, false
	}
	q := url.Values{}
	for k, v := range bound.Parameters {
		q.Set(k, fmt.Sprint(v))
	}
	as, end := r.Engine.Host.Snapshot(r.Engine.Host.AsCall(context.WithoutCancel(r.Ctx), run, fl.KeyKindForward, node, "")) // a list: no write, so no row to fence
	defer end()
	most = r.Engine.Host.EachMax(r.Ctx)
	recs, code = r.listAll(as, "/"+res.Plural, q, most+1)
	return recs, most, code, true
}

// unlisted is what a list that did not answer 200 makes of the step node: a refusal (a 4xx but 408 and 429) is its failed row, not_allowed for a
// 403 and read_refused for the rest; anything else is asked again later.
func (r *Runner) unlisted(node fl.Step, try, code int, at time.Time) (bool, error) {
	if code >= 400 && code < 500 && code != 408 && code != 429 {
		why := fl.IncidentReadRefused
		if code == http.StatusForbidden {
			why = fl.IncidentNotAllowed
		}
		return r.refused(node, try, code, why, at, nil)
	}
	return false, r.later()
}

// list does a list step decided at at (docs/flow.md, "a list"): the records the run's account may list by the step's filters and sort, read through
// listed as an each's snapshot is, and the row of the step in one write: completed with the ids in the order of the list and the first (NULL when it
// is empty), or failed each_too_many past z0.flow.each_max, never a prefix. No other field of a record is kept. Its row is the step's answer: a
// redelivery, a restart and a retry past it read it and never list again.
func (r *Runner) list(run map[string]any, tag string, def any, steps []fl.Step, s fl.Step, rd fl.Reading, at time.Time) (bool, error) {
	try := tryOf(run)
	recs, most, code, ok := r.listed(run, s.Operation, s.Parameters, r.Engine.Ops.Env(def, steps, rd, at), s.ID)
	switch {
	case !ok:
		return false, r.incident(tag, fl.IncidentValue, s.ID)
	case code != http.StatusOK:
		return r.unlisted(s, try, code, at)
	}
	b := stepBody(r.ID, s, try, "", at)
	if len(recs) > most {
		b["status"], b["outcome"] = fl.StepFailed, map[string]any{"no": map[string]any{"code": fl.IncidentEachTooMany}}
		return r.MakeRow(b)
	}
	ids := make([]any, len(recs)) // never nil: an empty list is [], its first NULL
	for i, rec := range recs {
		ids[i] = rec["id"]
	}
	var first any
	if len(ids) > 0 {
		first = ids[0]
	}
	b["status"], b["outcome"] = fl.StepCompleted, map[string]any{"ok": map[string]any{"ids": ids, "first": first}}
	return r.MakeRow(b)
}

// PlanItems says how many items each each step of the run has for its plan: n for the one being snapshotted (id), the items of a snapshot that is
// completed for the others, none for one that is not made yet. The plan is one list for the whole run, so the bound is on all of them.
func PlanItems(rows map[string]map[string]any, id string, n int) func(each string) int {
	return func(each string) int {
		if each == id {
			return n
		}
		row := rows[fl.SnapshotNode(each)]
		if Str(row, "status") != fl.StepCompleted {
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
func (r *Runner) item(run map[string]any, tag string, def any, steps []fl.Step, s fl.Step, i int, rd fl.Reading, rows map[string]map[string]any) (failed, done bool, err error) {
	try := tryOf(run)
	for _, b := range s.Each.Body {
		sub := b
		sub.ID = fl.ItemNode(s.ID, i, b.ID)
		for {
			row := rows[sub.ID]
			if Str(row, "status") == fl.StepSkipped {
				break
			}
			sub.Sub = b.ID
			if valid, err := r.restored(tag, def, sub, row); !valid {
				return failed, false, err
			}
			if out, ok := fl.Kept(sub, row); ok {
				rd.Done[b.ID] = out
				failed = failed || Str(row, "status") == fl.StepFailed
				break
			}
			retried := false
			if Str(row, "status") == fl.StepFailed {
				if !remade(row, try) {
					return failed, false, r.incident(tag, cmp.Or(Str(outcomeOf(row, "no"), "code"), fl.IncidentCall), sub.ID)
				}
				row, retried = nil, true
			}
			skip, at := false, StepInstant() // the instant of this item's step; a row that is there keeps its own (call)
			if b.When != nil && row == nil && !retried {
				switch t, err := fl.Judge(b.When, at, r.Engine.Ops.FoldOf(def), r.Engine.Ops.Slots(def, steps, rd)); {
				case err != nil || t == model.TriUnknown:
					return failed, false, r.incident(tag, fl.IncidentWhen, sub.ID)
				case t == model.TriFalse:
					skip = true
				}
			}
			r.wrote = nil
			var again bool
			if skip {
				again, err = r.Skip(sub, try, at)
			} else if sub.Compute != nil {
				// Law: FlowCompute.item_body
				again, err = r.compute(sub, try, r.Engine.Ops.Env(def, steps, rd, at))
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
