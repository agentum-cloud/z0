// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// A changed interface and a newly activated flow (or a run of an older
// version) read each other's rows in their SERIALIZABLE write transactions.
// One order must win. No list of consumers supplied by the caller is used.
// Law: Expression.active_and_live
func guardTable(next model.Hook, allowed func(context.Context, model.Request) error) model.Hook {
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if next != nil {
			if err := next(ctx, req, rec); err != nil {
				return err
			}
		}
		if req.Action != model.ActionActivate && req.Op != model.OpDelete {
			return nil
		}
		if req.Old == nil || versionlife.Str(req.Old, "resource") != "" {
			return nil
		}
		old := versionlife.Str(req.Old, "active_version_id")
		if old == "" {
			return nil
		}
		rd := model.ReaderFrom(ctx)
		if req.Op != model.OpDelete {
			before, found, err := rd.Get(model.ResDecisionVersion, old)
			if err != nil {
				return err
			}
			after, present, err := rd.Get(model.ResDecisionVersion, versionlife.Str(rec, "active_version_id"))
			if err != nil {
				return err
			}
			revision := versionlife.SignatureOf(before["table"]).Revision
			if found && present && revision != "" && revision == versionlife.SignatureOf(after["table"]).Revision {
				return nil
			}
		}
		err := heldByFlow(rd, versionlife.Str(req.Old, "id"))
		if err != nil && req.Op == model.OpDelete && !model.IsStep(req) {
			return asTheTable(ctx, allowed, req, rec, err)
		}
		return err
	}
}

var incompatible = model.FieldError{Field: "/active_version_id", Code: "incompatible_signature", Detail: "a flow in force or a live run needs this declaration"}

// heldByFlow checks only on a change of interface or a removal. Scan the
// active pointers and live run versions separately: a wait can outlive its
// flow's activation. Include definitions from before stored signatures.
func heldByFlow(rd model.Reader, id string) error {
	seen := map[string]bool{}
	scan := func(resource, field string, filters ...model.Cond) error {
		var last any
		same := 0
		return model.EachPage(rd, resource, filters, func(rows []map[string]any) (bool, error) {
			// EachPage repeats the last instant. A whole page at one instant
			// cannot prove the absence of another reader.
			for _, r := range rows {
				instant := r["created_at"]
				if instant != last {
					last = instant
					same = 0
				}
				same++
				if same >= model.MaxLimit {
					return true, errors.New("cannot verify all consumers at one instant")
				}
				key := versionlife.Str(r, field)
				if key == "" || seen[key] {
					continue
				}
				seen[key] = true
				v, found, err := rd.Get(model.ResFlowVersion, key)
				if err != nil {
					return true, err
				}
				if !found {
					return true, errors.New("cannot read a flow consumer")
				}
				def, _ := v["definition"].(map[string]any)
				if callsTable(anyList(def["steps"]), id) {
					return true, incompatible
				}
			}
			return false, nil
		})
	}
	if err := scan(model.ResFlow, "active_version_id"); err != nil {
		return err
	}
	live := make([]any, len(LiveRun))
	for i, s := range LiveRun {
		live[i] = s
	}
	return scan(model.ResFlowRun, "flow_version_id", model.CondIn("status", live...))
}

func callsTable(steps []any, id string) bool {
	for _, x := range steps {
		s, _ := x.(map[string]any)
		undo, _ := s["compensate"].(map[string]any)
		for _, call := range []map[string]any{s, undo} {
			p, _ := call["parameters"].(map[string]any)
			if call["operationId"] == EvaluateID && p["id"] == id {
				return true
			}
		}
		if callsTable(anyList(s["steps"]), id) {
			return true
		}
	}
	return false
}

// checkReaders guards a queued trigger of an old flow version, a manual
// start and a restored flow. Its declaration must still be offered. This
// check reads only schema. Evaluation still runs under the flow's rights.
// Law: Expression.active_and_live
func checkReaders(rd model.Reader, ver map[string]any, at string) error {
	var result error
	check := func(op string, params map[string]any, sig *versionlife.Signature) {
		if result != nil || op != EvaluateID {
			return
		}
		id := versionlife.Str(params, "id")
		d, found, err := rd.Get(model.ResDecision, id)
		if err != nil {
			result = err
			return
		}
		if sig == nil {
			if !found || versionlife.Str(d, "resource") == "" {
				result = model.FieldError{Field: at, Code: "missing_signature", Detail: "save a new version of the flow with the table declaration"}
			}
			return
		}
		if found && versionlife.Str(d, "active_version_id") != "" {
			v, ok, err := rd.Get(model.ResDecisionVersion, versionlife.Str(d, "active_version_id"))
			if err != nil {
				result = err
				return
			}
			if ok && v["decision_id"] == id && versionlife.SignatureOf(v["table"]).Matches(*sig) {
				return
			}
		}
		result = model.FieldError{Field: at, Code: "incompatible_signature", Detail: "a required table declaration is not in force"}
	}
	err := walkSteps(ver["definition"], func(s Step) {
		check(s.Operation, s.Parameters, s.Signature)
		if s.Undo != nil {
			check(s.Undo.Operation, s.Undo.Parameters, s.Undo.Signature)
		}
	})
	if err != nil {
		return model.FieldError{Field: at, Code: "incompatible_signature", Detail: "the flow must be saved again before it can run"}
	}
	return result
}
