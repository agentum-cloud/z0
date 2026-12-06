// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// noRecord is the refusal (422 hook_refused, fault not_found) of a record the starter may not read, or that is not there: the two are not told
// apart. A Hook does not choose its status.
var noRecord = model.FieldError{Field: "/record_id", Code: "not_found", Detail: "no such record"}

// startByHand is the create of a run by a person: POST /flow_runs with a flow_version_id and the record_id of the record to start from. The
// version must be the one in force (422 not_active), the starter must be allowed to read the record (404 as for any record they may not read) and
// the criteria of the trigger must hold on it now (422 criteria_not_met); who may make a run at all is the create row of flow_runs, asked first by
// mayCreate (403). The server fields are the engine's, written here: the client gives the version and the record and nothing else.
func startByHand(ctx context.Context, req model.Request, rec map[string]any, mayCreate hook, ops Ops, allowed func(context.Context, model.Request) error) error {
	if err := mayCreate(ctx, req, rec); err != nil {
		return err
	}
	rd := model.ReaderFrom(ctx)
	ver, found, err := rd.Get(ResVersion, versionlife.Str(rec, "flow_version_id"))
	if err != nil {
		return err
	}
	if !found || versionlife.Str(ver, "status") != versionlife.StatusActive {
		return model.FieldError{Field: "/flow_version_id", Code: "not_active", Detail: "a run is started from the version in force"}
	}
	for _, k := range []string{"input", "started_by", "trigger_key", "node", "paused_at"} {
		if rec[k] != nil {
			return model.FieldError{Field: "/" + k, Code: "server_field", Detail: "written by the engine"}
		}
	}
	if versionlife.Str(rec, "flow_id") != versionlife.Str(ver, "flow_id") { // the edge is required of any create, so the client names the flow: the version's
		return model.FieldError{Field: "/flow_id", Code: "wrong_flow", Detail: "the version is of another flow"}
	}
	if s := versionlife.Str(rec, "status"); s != "" && s != RunRunning {
		return model.FieldError{Field: "/status", Code: "server_field", Detail: "a run starts running"}
	}
	trig, err := TriggerOf(ver["definition"])
	if err != nil {
		return err
	}
	record := versionlife.Str(rec, "record_id")
	delete(rec, "input")
	if trig.Type != "" {
		resource, _, _ := strings.Cut(trig.Type, ".")
		row, found, err := rd.Get(resource, record)
		if err != nil {
			return err
		}
		if !found {
			return noRecord
		}
		a := model.ActorFrom(ctx)
		if err := allowed(ctx, model.Request{Resource: resource, Op: model.OpGet, ID: record, Old: row, Actor: a.ID, Kind: a.Kind}); err != nil {
			if errors.Is(err, model.ErrForbidden) {
				return noRecord
			}
			return err
		}
		in := ops.Input(resource, row)
		if trig.Criteria != nil {
			if t, err := Judge(trig.Criteria, req.At, ops.Slots(ver["definition"], nil, Reading{Input: in})); err != nil || t != model.TriTrue {
				return model.FieldError{Field: "/record_id", Code: "criteria_not_met", Detail: "the record does not meet the criteria of the trigger"}
			}
		}
		rec["input"] = in
	} else if record != "" {
		return model.FieldError{Field: "/record_id", Code: "no_trigger", Detail: "the version has no trigger: it starts from no record"}
	}
	fl, found, err := rd.Get(ResFlow, versionlife.Str(ver, "flow_id"))
	if err != nil || !found {
		return err
	}
	rec["flow_id"], rec["started_by"], rec["trigger_key"] = fl["id"], model.ActorFrom(ctx).ID, "manual:"+model.NewID()
	rec["one_per_record"] = fl[OneRunKey] != false
	rec["status"] = RunRunning
	return nil
}
