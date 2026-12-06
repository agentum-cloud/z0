// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// EvaluateID is the operationId of a step that computes a decision table: POST /decisions/{id}/evaluate, which core keeps outside the
// catalogue of the resources. The step names the table by its name; the save writes its id.
const EvaluateID = "evaluate_decision"

// ResDecision is the resource of the decision tables.
const ResDecision = "decision"

// catalogue is what a definition may name: the resources of the app and the operations of each, by operationId.
type catalogue struct {
	res    map[string]model.Resource
	ops    map[string]operation
	events map[string]operation // the writes a trigger may name, "refund_request.create"
	fields map[string][]condition.Field
}

// operation is one row of the catalogue of a resource, with the resource it is of.
type operation struct {
	model.Operation
	resource model.Resource
}

func newCatalogue(rs []model.Resource) *catalogue {
	c := &catalogue{res: map[string]model.Resource{}, ops: map[string]operation{}, events: map[string]operation{}, fields: map[string][]condition.Field{}}
	for _, r := range rs {
		c.res[r.Name] = r
		c.fields[r.Name] = condition.FieldsOf(r)
		for _, o := range model.Catalogue(r) {
			c.ops[o.ID] = operation{o, r}
			if o.Writes && o.Read == nil {
				c.events[o.Key(r)] = operation{o, r}
			}
		}
	}
	if d, ok := c.res[ResDecision]; ok { // the one route that is no row of a catalogue
		c.ops[EvaluateID] = operation{model.Operation{Name: "evaluate", Op: model.Op("evaluate"), ID: EvaluateID, Method: "POST", Path: "/{id}/evaluate", Result: model.ResultRecord, Effect: model.EffectRead}, d}
	}
	return c
}

// ownResource says name is one of the five resources of the engine: a flow neither starts from them nor calls them.
func ownResource(name string) bool {
	return slices.Contains([]string{ResFlow, ResVersion, ResRun, ResStep, ResWait}, name)
}

// check is the Check of the version life of a flow: it reads the definition of rec, refuses every fault of it, and writes the server fields.
func (c *catalogue) check(ctx context.Context, _, rec map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(rec["definition"])
	if err != nil {
		return nil, err
	}
	root, trigger, errs := validate(raw, c, model.ReaderFrom(ctx))
	if len(errs) > 0 {
		out := make([]error, len(errs))
		for i, e := range errs {
			out[i] = e
		}
		return nil, errors.Join(out...)
	}
	set := map[string]any{"definition": root}
	if trigger != "" {
		set["trigger_type"] = trigger
	}
	return set, nil
}
