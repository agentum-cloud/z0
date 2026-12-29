// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// Replacement runs only for a single version read. Nothing from this
// caller's view belongs in a saved warning or a shared compiled plan.
func (j *Judge) Replacement(walk func(any) []model.Requirement, needs map[string][]model.Request) model.Review {
	return func(ctx context.Context, rd model.Reader, q model.Request, ask model.Asks, v model.Record) model.Record {
		r := review{j, ctx, rd, q, ask}
		unknown := model.Record{"scope": "visible", "verdict": uncertain}
		d := r.record(model.ResDecision, versionlife.Str(v, "decision_id"), "resource", "active_version_id")
		res := versionlife.Str(d, "resource")
		active := versionlife.Str(d, "active_version_id")
		if res == "" || active == "" || active == v["id"] || v["table"] == nil {
			return nil
		}
		old := r.record(model.ResDecisionVersion, active, "table", "decision_id")
		if old == nil || old["decision_id"] != v["decision_id"] {
			return unknown
		}
		out := model.Record{"scope": "visible", "active_version_id": active}
		lost(out, old["table"], v["table"])
		before := j.compiled(res, old["table"])
		raw, err := json.Marshal(v["table"])
		if err != nil || !r.sees(before, nil) {
			out["verdict"] = uncertain
			return out
		}
		after := PlanOf(j.cat, res, raw)
		if after.Closed != "" {
			out["verdict"] = uncertain
			return out
		}
		handlers := []model.Record{}
		for _, need := range needs[res] {
			f := FactsOf(before.res, need, Credential{})
			a, b := before.access(f, nil), after.access(f, nil)
			if a != certainNo && b != certainYes {
				handlers = append(handlers, model.Record{"name": need.Handler, "operation": need.Op, "before": a, "after": b})
			}
		}
		out["handlers"] = handlers
		out["flows"] = r.affected(res, before, after, walk)
		return out
	}
}

// A changed row replaces the earlier one even when the two keys agree.
// Keep identifiers only. The two visible versions supply the exact diff.
func lost(out model.Record, old, next any) {
	a, _ := old.(map[string]any)
	b, _ := next.(map[string]any)
	for _, part := range []string{"rows", "inputs"} {
		key := "key"
		if part == "inputs" {
			key = "name"
		}
		kept := map[string]any{}
		rows, _ := b[part].([]any)
		for _, x := range rows {
			m, _ := x.(map[string]any)
			kept[versionlife.Str(m, key)] = x
		}
		rows, _ = a[part].([]any)
		names := []string{}
		masks := []string{}
		for _, x := range rows {
			m, _ := x.(map[string]any)
			name := versionlife.Str(m, key)
			if !reflect.DeepEqual(x, kept[name]) {
				names = append(names, name)
				current, _ := m["then"].(map[string]any)
				changed, _ := kept[name].(map[string]any)
				nextThen, _ := changed["then"].(map[string]any)
				if part == "rows" && !reflect.DeepEqual(current["fields"], nextThen["fields"]) {
					masks = append(masks, name)
				}
			}
		}
		out["lost_"+part] = names
		if part == "rows" {
			out["changed_masks"] = masks
		}
	}
}

// Scan visible parents and live runs separately: a run keeps the version it
// started with. Do not signal the existence or number of skipped records.
func (r review) affected(res string, before, after *Plan, walk func(any) []model.Requirement) []model.Record {
	out := []model.Record{}
	seen := map[string]bool{}
	visit := func(f model.Record, id string) {
		if id == "" || seen[id] || f == nil {
			return
		}
		v := r.record(model.ResFlowVersion, id, "flow_id", "definition")
		if v == nil || v["flow_id"] != f["id"] {
			return
		}
		seen[id] = true
		fid := versionlife.Str(f, "id")
		for _, n := range walk(v["definition"]) {
			if n.Resource != res || !r.sees(before, n.Fields) {
				continue
			}
			a, b := r.required(before, fid, n), r.required(after, fid, n)
			if a == certainNo || b == certainYes {
				continue
			}
			out = append(out, model.Record{"id": fid, "name": f["name"], "version_id": id, "older": id != f["active_version_id"], "phase": n.Phase, "operation": n.Operation, "before": a, "after": b})
		}
	}
	for _, resource := range []string{model.ResFlow, model.ResFlowRun} {
		q := r.req
		q.Resource, q.Op, q.Action, q.Old, q.New = resource, model.OpList, "", nil, nil
		plan, _ := r.current(resource)
		if plan == nil || r.ask.Allowed(q) != nil {
			continue
		}
		cr, e := credentialFor(r.ctx, r.rd, q.Actor, plan.owner)
		if e != nil || plan.access(FactsOf(plan.res, q, cr), nil) != certainYes {
			continue
		}
		var filters []model.Cond
		if resource == model.ResFlowRun {
			statuses := make([]any, len(model.LiveRun))
			for i, s := range model.LiveRun {
				statuses[i] = s
			}
			filters = append(filters, model.CondIn("status", statuses...))
		}
		err := model.EachPage(r.rd, resource, filters, func(page []map[string]any) (bool, error) {
			for _, row := range page {
				if resource == model.ResFlow {
					if r.visible(resource, row, "name", "active_version_id") {
						visit(row, versionlife.Str(row, "active_version_id"))
					}
				} else if r.visible(resource, row, "status", "flow_id", "flow_version_id") {
					visit(r.record(model.ResFlow, versionlife.Str(row, "flow_id"), "name", "active_version_id"), versionlife.Str(row, "flow_version_id"))
				}
			}
			return false, nil
		})
		if err != nil {
			return nil
		}
	}
	return out
}
