// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The two resources core declares for the decision tables: a decision and its versions. An approval of a version is an app's resource.
const (
	ResDecision = "decision"
	ResVersion  = "decision_version"
)

// Hooks is rs with the hooks of the two decision resources and evaluate on decision ([Judge.Read]); every other resource is left as
// it is.
func (j *Judge) Hooks(rs []model.Resource) []model.Resource {
	out := make([]model.Resource, len(rs))
	for i, r := range rs {
		switch r.Name {
		case ResDecision:
			r.Hook, r.Reads = j.decisionHook, []model.ReadOp{j.Read()}
			j.Deploy(r) // the judge's own app must see the Reads, or a row could not name evaluate
		case ResVersion:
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

// spec is the version life of the decision tables: the frame core shares with the flows.
func (j *Judge) spec() versionlife.Spec {
	return versionlife.Spec{
		Parent: ResDecision, Version: ResVersion, ParentKey: "decision_id", Pointer: "active_version_id",
		MayCreate: func(ctx context.Context, req model.Request, rec map[string]any) error {
			return versionlife.MayCreate(ctx, j.core, req, rec)
		},
		Check: func(ctx context.Context, req model.Request, parent, rec map[string]any) (map[string]any, error) {
			// a table names a flow by its name when it is saved, and holds its id from then on: the judge never sees a name. A seed's table
			// may name a seed flow, which the declaration made before it (18.60): it holds the id the flow was given
			table, fs, changed := resolveFlowRefs(rec["table"], func(n string) (string, bool) { return j.flowID(ctx, n, model.IsStep(req)) })
			if fs.err() != nil {
				return nil, fs.err()
			}
			t, err := checkVersionTable(j.cat, parent, map[string]any{"table": table})
			if err != nil {
				return nil, err
			}
			var ws any // nil: no warning
			if len(t.Warnings) > 0 {
				l := make([]any, len(t.Warnings))
				for i, w := range t.Warnings {
					l[i] = map[string]any{"code": w.Code, "pointer": w.Pointer, "detail": w.Detail}
				}
				ws = l
			}
			set := map[string]any{"warnings": ws}
			if changed {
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
	// shipped is the app's own tables ([z0.WithSeed]) by resource, under the same key: the rules judge by them, never by a table in force,
	// in the owner resolve of a declaration (18.2e).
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
		if w.Code == WarnHandlerUnknown {
			f.add(w.Pointer, FaultUnknownName, "%s", w.Detail)
		}
	}
	return t, f.err()
}
