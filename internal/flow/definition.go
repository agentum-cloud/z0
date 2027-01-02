// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// EvaluateID is the operationId of a step that computes a decision table: POST /decisions/{id}/evaluate, which core keeps outside the
// catalogue of the resources. The step names the table by its name; the save writes its id.
const EvaluateID = "evaluate_decision"

// evaluateObjects are the members of an evaluate's body that are objects of values: what a table of values is given, and what the request sends that a permission table is
// asked about.
var evaluateObjects = []string{"inputs", "new"}

// catalogue is what a definition may name: the resources of the app and the operations of each, by operationId.
type catalogue struct {
	res    map[string]model.Resource
	ops    map[string]operation
	events map[string]operation         // the writes a trigger may name, "refund_request.create"
	fields map[string][]condition.Field // read only: fieldsOf hands out copies
	// allowed is the question of core's rules, asked of a read of a decision table by the caller who saves.
	allowed func(context.Context, model.Request) error
	// patchable reads the tables in force for the save's warnings; nil: none.
	patchable  Patchable
	read       ReadAs
	lookup     func(id string) (versionlife.Signature, string, bool)
	activating bool
}

// fieldsOf is a copy of the fields of a resource: a save that renames one (an output) changes its copy and never what a later save reads.
func (c *catalogue) fieldsOf(name string) []condition.Field { return slices.Clone(c.fields[name]) }

// decision is the id of the decision table a step names, by its name or by its id, when the caller may read it; a table that is there and
// cannot be read answers as one that is not there. A value of the shape of an id is an id only (a table is never named so). own is core's
// declaration of the seed, a step no rule judges: it reads the tables it made itself.
func (c *catalogue) decision(ctx context.Context, name string, own bool) (string, bool) {
	rd := model.ReaderFrom(ctx)
	var row map[string]any
	if versionlife.IDShaped(name) {
		r, found, err := rd.Get(model.ResDecision, name)
		if err != nil || !found {
			return "", false
		}
		row = r
	} else {
		rows, err := rd.List(model.ResDecision, 1, model.CondEq("name", name))
		if err != nil || len(rows) != 1 {
			return "", false
		}
		row = rows[0]
	}
	return versionlife.Str(row, "id"), c.mayRead(ctx, row, own)
}

// mayRead says the caller who saves may get the decision row (own: the seed's own save, which reads the tables it made).
func (c *catalogue) mayRead(ctx context.Context, row map[string]any, own bool) bool {
	return own || c.allowed(ctx, model.Request{Resource: model.ResDecision, Op: model.OpGet, ID: versionlife.Str(row, "id"), Old: row}) == nil
}

// operation is one row of the catalogue of a resource, with the resource it is of.
type operation struct {
	model.Operation
	resource model.Resource
}

func newCatalogue(rs []model.Resource, allowed func(context.Context, model.Request) error) *catalogue {
	c := &catalogue{res: map[string]model.Resource{}, ops: map[string]operation{}, events: map[string]operation{}, fields: map[string][]condition.Field{}, allowed: allowed}
	for _, r := range rs {
		if r.Private { // no flow starts from it, writes it, waits on it or reads it: its name is no resource of a definition
			continue
		}
		c.res[r.Name] = r
		fs := condition.FieldsOf(r)
		if i := slices.IndexFunc(fs, func(f condition.Field) bool { return f.Name == "id" }); i >= 0 {
			fs[i].Target = r.Name // an id names a record of r, as an edge to r does: given where another resource's id goes, the save refuses it
		}
		c.fields[r.Name] = fs
		for _, o := range model.Catalogue(r) {
			c.ops[o.ID] = operation{o, r}
			if o.Writes && o.Read == nil {
				c.events[o.Key(r)] = operation{o, r}
			}
		}
	}
	if d, ok := c.res[model.ResDecision]; ok { // the one route that is no row of a catalogue
		c.ops[EvaluateID] = operation{model.Operation{Name: "evaluate", Op: model.Op("evaluate"), ID: EvaluateID, Method: "POST", Path: "/{id}/evaluate", Body: model.BodyRead, Result: model.ResultRecord, Effect: model.EffectRead}, d}
	}
	return c
}

// OwnResource says name is one of the seven resources of the engine: a flow neither starts from them nor calls them, and a write of them
// starts and wakes nothing.
func OwnResource(name string) bool {
	return slices.Contains([]string{model.ResFlow, model.ResFlowVersion, model.ResFlowRun, model.ResFlowStep, model.ResFlowWait, model.ResFlowScan, model.ResFlowTask}, name)
}

// named are the members of a definition that name something of the app, for [Ops.Unfit] to say the name beside the fault.
var named = []string{"operationId", "type", "resource", "field"}

// Unfit is what a stored definition def, of a version saved at the instant saved, asks of the app that the app has not: a line for each fault that
// a save of it would be refused for now, with the pointer, the name that is there and what is wrong. A table that a step computes is taken as it is
// stored, by its id: whether it is there is a fact of the data, which no release changes.
func (o Ops) Unfit(def any, saved time.Time) []string {
	raw, err := json.Marshal(def)
	if err != nil {
		return []string{err.Error()}
	}
	root, _, errs := validate(raw, o.c, saved, func(id string) (string, bool) { return id, true })
	out := make([]string, len(errs))
	for i, e := range errs {
		at := strings.TrimPrefix(e.Field, base)
		out[i] = at + ": " + e.Code + ": " + e.Detail
		v, _ := valueAt(root, at)
		if name, isText := v.(string); isText && slices.Contains(named, at[strings.LastIndex(at, "/")+1:]) {
			out[i] = fmt.Sprintf("%s: %s: %q (%s)", at, e.Code, name, e.Detail)
		}
	}
	return out
}

// check is the Check of the version life of a flow: it reads the definition of rec, refuses every fault of it, and writes the server fields.
func (c *catalogue) check(ctx context.Context, req model.Request, _, rec map[string]any) (map[string]any, error) {
	at := req.At
	raw, err := json.Marshal(rec["definition"])
	if err != nil {
		return nil, err
	}
	local := *c
	local.activating = req.Action == model.ActionActivate || req.Resource == model.ResFlow
	local.lookup = func(id string) (versionlife.Signature, string, bool) { return c.tableShape(ctx, id, model.IsStep(req)) }
	root, trigger, errs := validate(raw, &local, at, func(name string) (string, bool) { return c.decision(ctx, name, model.IsStep(req)) })
	if len(errs) > 0 {
		out := make([]error, len(errs))
		for i, e := range errs {
			out[i] = e
		}
		return nil, errors.Join(out...)
	}
	if encoded, err := json.Marshal(root); err != nil || len(encoded) > maxBytes {
		return nil, model.FieldError{Field: base, Code: faultTooLarge, Detail: "the definition with its signatures exceeds 262144 bytes"}
	}
	ws, err := c.warnings(ctx, root, versionlife.Str(rec, "flow_id"), model.IsStep(req))
	if err != nil {
		return nil, err
	}
	set := map[string]any{"definition": root, "trigger_type": nil, "warnings": nil} // a save that has no trigger clears the last one
	if trigger != "" {
		set["trigger_type"] = trigger
	}
	if ws != nil {
		set["warnings"] = ws
	}
	return set, nil
}

// WarnExpectUnreachable is a step that expects action_refused of a call its target's table can never answer so ([catalogue.warnings]).
const WarnExpectUnreachable = "expect_unreachable"

// Patchable says whether some allow row of the table in force of resource may judge a patch by a run of the flow flowID, as
// [decision.Judge.Patchable] does; inForce is false when the resource has none in force. The root gives it; nil asks nothing.
type Patchable func(ctx context.Context, resource, flowID string) (patch, inForce bool, err error)

// warnings are what the save of a version of the flow flowID says of the definition root it keeps, as {field, code, detail}, the form of a
// decision version's; nil for none. step_may_be_skipped: a reference to a step that may not have run ([maySkip]).
//
// expect_unreachable: a call step (one of an each's body too) of an action that lists action_refused in
// expect, where no allow row of the table in force of the action's resource may judge a patch by a run of the flow (the flow's id, a
// service). A call of an action on a record past its From is judged as a patch, so that table refuses it (a 403, an incident) before the From
// check, and action_refused never comes. It warns and never refuses: the table may change before the run, and with no table in force it says
// nothing. The table is read only through the caller's get of its decision, as a step's decision is ([catalogue.decision]; own: the seed's
// save): one the caller may not read says nothing, so the save tells no fact of a table its caller cannot see.
func (c *catalogue) warnings(ctx context.Context, root any, flowID string, own bool) (out []any, err error) {
	out = maySkip(root)
	steps, err := StepsOf(root)
	if c.patchable == nil || err != nil { // a definition the driver cannot read is the check's to refuse, and the run's to stop
		return out, nil
	}
	var walk func(at string, ss []Step) error
	walk = func(at string, ss []Step) error {
		for i, s := range ss {
			p := fmt.Sprintf("%s/%d", at, i)
			if s.Each != nil {
				if err := walk(p+"/steps", s.Each.Body); err != nil {
					return err
				}
				continue
			}
			op, found := c.ops[s.Operation]
			if !found || op.Action == nil || !slices.Contains(s.Expect, model.CodeActionRefused) {
				continue
			}
			ds, err := model.ReaderFrom(ctx).List(model.ResDecision, 1, model.CondEq("resource", op.resource.Name))
			if err != nil {
				return err
			}
			if len(ds) == 0 || !c.mayRead(ctx, ds[0], own) { // no table, or one the caller may not read: nothing to say
				continue
			}
			switch patch, inForce, err := c.patchable(ctx, op.resource.Name, flowID); {
			case err != nil:
				return err
			case inForce && !patch:
				out = append(out, map[string]any{"code": WarnExpectUnreachable, "field": p + "/expect", "detail": fmt.Sprintf("the step expects "+
					"action_refused of %s, but no allow row of the table of %s may judge a patch by a run of this flow, and a call of %s on a "+
					"record past its From is judged as a patch: the table refuses it (403) before the From check, so the run is an incident; expect "+
					"the row that refuses it, {\"row\": \"<key>\"}, or drop the expect", op.ID, op.resource.Name, op.Action.Name)})
			}
		}
		return nil
	}
	return out, walk(base+"/steps", steps)
}
