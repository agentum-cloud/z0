// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// Hooks is rs with the hooks of the two decision resources and evaluate on decision ([Judge.Read]); every other resource is left as
// it is.
func (j *Judge) Hooks(rs []model.Resource) []model.Resource {
	out := make([]model.Resource, len(rs))
	for i, r := range rs {
		switch r.Name {
		case model.ResDecision:
			r.Hook, r.Reads = j.decisionHook, []model.ReadOp{j.Read()}
			j.Deploy(r) // the judge's own app must see the Reads, or a row could not name evaluate
		case model.ResDecisionVersion:
			r.Hook = j.spec().VersionHook
		}
		out[i] = r
	}
	return out
}

// decisionHook refuses a resource the app has not, and checks the activation of a version ([versionlife.Spec.ParentHook], which first asks a
// create of the rules, so a caller with no right is not told which resources the app has).
// Law: Decisions.activate_judged_by_active
func (j *Judge) decisionHook(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Op == model.OpDelete || req.Op == model.OpRestore {
		return nil
	}
	if err := j.spec().ParentHook(ctx, req, rec); err != nil {
		return err
	}
	// a flow names a table by its name or its id, and a value of the shape of an id is an id only: no table is named so
	if err := versionlife.NameNotID(req, rec); err != nil {
		return err
	}
	if r, ok := rec["resource"].(string); ok && req.Old == nil {
		if _, found := j.cat.Resources[r]; !found {
			return fmt.Errorf("resource: the app has no resource %q", r)
		}
	}
	return nil
}

// tableErrors keeps each validation fault, including mixed lists, in check order.
// A generated table is not the document the caller sent. Point to the choice
// that produced it. A missing member cannot be named by a resolving pointer.
func tableErrors(err error, rec map[string]any, made bool) error {
	validation, ok := errors.AsType[*condition.Error](err)
	if !ok || len(validation.Faults) == 0 {
		return err
	}
	fields := make([]error, 0, len(validation.Faults))
	for _, fault := range validation.Faults {
		at := "/table" + fault.Field
		if made {
			at = "/table/template"
		}
		if !model.ResolvePointer(rec, at) {
			at = "/table"
		}
		if !made && len(validation.Faults) == 1 {
			// Keep the table-relative location for clients that display only
			// detail. The structured field still points into the request.
			fault.Detail = validation.Error()
		}
		fields = append(fields, model.FieldError{Field: at, Code: fault.Code, Detail: fault.Detail})
	}
	return errors.Join(fields...)
}

// spec is the version life of the decision tables: the frame core shares with the flows.
func (j *Judge) spec() versionlife.Spec {
	return versionlife.Spec{
		Parent: model.ResDecision, Version: model.ResDecisionVersion, ParentKey: "decision_id", Pointer: "active_version_id",
		MayCreate: func(ctx context.Context, req model.Request, rec map[string]any) error {
			return versionlife.MayCreate(ctx, j.core, req, rec)
		},
		Check: func(ctx context.Context, req model.Request, parent, rec map[string]any) (map[string]any, error) {
			// a version is saved as a whole table, also where a ready-made rule was chosen: the choice stands beside it, and {} beside a table that was sent as one. The
			// seed's own tables say nothing of it, and an activation is of a table that was saved
			sent, isMade := rec["table"], false
			var choice any
			if req.Op == model.OpCreate && !model.IsStep(req) && j.readyMade != nil {
				made, chosen, ok, err := j.readyMade(versionlife.Str(parent, "resource"), sent)
				if err != nil {
					return nil, err
				}
				if choice = any(map[string]any{}); ok {
					sent, choice, isMade = made, chosen, true
				}
			}
			// A version stores the id of the flow by this name. A later start may find a flow someone else made.
			var bindings []flowBinding
			table, fs, changed := resolveFlowRefs(sent, func(n string) (string, bool) {
				id, ok := j.flowID(ctx, n, model.IsStep(req))
				if ok && model.IsStep(req) && !j.met.install && j.bound == nil {
					b := flowBinding{versionlife.Str(parent, "resource"), n, id}
					if !slices.Contains(bindings, b) {
						bindings = append(bindings, b)
					}
				}
				return id, ok
			})
			// Resolve flow names before validating the table. Keep the same
			// diagnostic for an unknown flow and one the caller cannot read.
			if err := fs.err(); err != nil {
				return nil, err
			}
			if j.bound != nil {
				raw, err := json.Marshal(table)
				if err != nil {
					return nil, err
				}
				if err := ClosedLists(versionlife.Str(parent, "resource"), raw); err != nil {
					return nil, err
				}
			}
			t, err := checkVersionTable(j.cat, parent, map[string]any{"table": table})
			if err != nil {
				return nil, tableErrors(err, rec, isMade)
			}
			if len(bindings) > 0 {
				j.met.bindings = append(j.met.bindings, bindings...)
			}
			var ws any // nil: no warning
			if len(t.Warnings) > 0 {
				l := make([]any, len(t.Warnings))
				for i, w := range t.Warnings {
					item := map[string]any{"code": w.Code, "field": w.Field, "detail": w.Detail}
					if w.By != nil {
						keys := make([]any, len(w.By))
						for i, key := range w.By {
							keys[i] = key
						}
						item["by"] = keys
					}
					l[i] = item
				}
				ws = l
			}
			set := map[string]any{"warnings": ws, "template": choice}
			if changed || isMade {
				set["table"] = table
			}
			return set, nil
		},
		Activating: func(ctx context.Context, parent, rec map[string]any) error {
			if j.needs == nil {
				return nil
			}
			res := versionlife.Str(parent, "resource")
			a := activating{resource: res, in: source{decision: versionlife.Str(parent, "name"), version: versionlife.Str(rec, "id")}, table: rec["table"]}
			return j.needs(context.WithValue(ctx, activatingKey{}, a), res)
		},
	}
}

// activating is the table of a version being activated, which the rule of its resource judges by in the context of [Options.Needs]: the
// version that would be in force once the activation is stored.
type (
	activatingKey struct{}
	activating    struct {
		resource string
		in       source
		table    any
	}
	// shipped is the platform's tables by resource, under the same key: the rules judge by them, never by a table in force,
	// in the owner resolve of a declaration.
	shipped map[string]seedTable
)

// checkVersionTable checks the table of the version rec against the resources of the app, as the table of its decision parent. In a save
// the engine has written each number of the table as jsonb prints it (model.NormalizeJSON, before the Hook), so the bytes measured are
// the bytes stored: 1e999 counts its 1,000 digits.
func checkVersionTable(cat App, parent, rec map[string]any) (DecisionTable, error) {
	raw, err := json.Marshal(rec["table"])
	if err != nil {
		return DecisionTable{}, err
	}
	return saved(CheckDecisionTable(cat, versionlife.Str(parent, "resource"), raw))
}

// saved is what a save of a version adds to [CheckDecisionTable] (t and err): a $request.handler value no handler registers is refused, as
// an unknown scope is. A version already in force that names one is only warned at start: a handler that left the code closes nothing.
func saved(t DecisionTable, err error) (DecisionTable, error) {
	if err != nil {
		return t, err
	}
	var f faults
	for _, w := range t.Warnings {
		if w.Code == WarnUnknownHandler {
			f.add(w.Field, FaultUnknownName, "%s", w.Detail)
		}
	}
	return t, f.err()
}
