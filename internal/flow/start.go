// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// noRecord is the refusal (422 hook_refused, fault unknown_reference) of a record the starter may not read, or that is not there: the two are not
// told apart. A Hook does not choose its status.
var noRecord = model.FieldError{Field: "/record_id", Code: model.CodeUnknownReference, Detail: "no such record"}

// ViaList is the ids of a chain as the value of a run's started_via.
func ViaList(via string) []any {
	var out []any
	for _, id := range model.ViaIDs(via) {
		out = append(out, id)
	}
	return out
}

// ReadAs reads a record as a client's get of an account shows it (masked): the caller's when run is nil, else the account the run described by
// run (its flow_id, started_by) acts as. found is false for a record that is not there or that the account may not read.
type ReadAs = func(ctx context.Context, resource, id string, run map[string]any) (rec map[string]any, found bool, err error)

// startByHand is the create of a run by a person: POST /flow_runs with exactly one of flow_id (the version in force of that flow) and
// flow_version_id (422 one_of for neither or both), and the record_id of the record to start from. The version must be the one in force (422 not_active), the starter must be allowed to read the record (404 as for any record they may not read) and
// the criteria of the trigger must hold on it now (422 criteria_not_met); who may make a run at all is the create row of flow_runs, asked first by
// mayCreate (403). The server fields are the engine's, written here: the client gives the version and the record and nothing else. The record the
// run is judged on and keeps is the starter's masked get cut to what the flow account's masked get shows too.
func startByHand(ctx context.Context, req model.Request, rec map[string]any, mayCreate hook, ops Ops, read ReadAs) error {
	if err := mayCreate(ctx, req, rec); err != nil {
		return err
	}
	rd := model.ReaderFrom(ctx)
	fid, vid := versionlife.Str(rec, "flow_id"), versionlife.Str(rec, "flow_version_id")
	if (fid == "") == (vid == "") { // both edges are optional in the schema: the Hook asks for exactly one
		if _, ok := rec["flow_id"]; !ok {
			rec["flow_id"] = nil // so that the pointer of the fault names a member of the record
		}
		return model.FieldError{Field: "/flow_id", Code: "one_of", Detail: "give exactly one of flow_id (its version in force) and flow_version_id"}
	}
	given := "/flow_version_id" // the member the faults below name
	if vid == "" {
		given = "/flow_id"
		f, found, err := rd.Get(model.ResFlow, fid)
		if err != nil {
			return err
		}
		if !found {
			return model.FieldError{Field: given, Code: model.CodeUnknownReference, Detail: "no such flow"}
		}
		vid = versionlife.Str(f, "active_version_id")
	}
	var ver map[string]any
	found := false
	if vid != "" {
		var err error
		if ver, found, err = rd.Get(model.ResFlowVersion, vid); err != nil {
			return err
		}
	}
	if found { // the version must be the one in force of its flow, as this transaction reads it
		f, _, err := rd.Get(model.ResFlow, versionlife.Str(ver, "flow_id"))
		if err != nil {
			return err
		}
		found = versionlife.Str(f, "active_version_id") == vid
	}
	if !found {
		return model.FieldError{Field: given, Code: FaultNotActive, Detail: "a run is started from the version in force"}
	}
	if err := checkReaders(rd, ver, given); err != nil {
		return err
	}
	for _, k := range []string{"input", "started_by", "started_via", "trigger_key", "node", FieldDueAt} {
		if rec[k] != nil {
			return model.FieldError{Field: "/" + k, Code: model.CodeGenerated, Detail: "written by the engine"}
		}
	}
	if rec["planned"] == true {
		return model.FieldError{Field: "/planned", Code: model.CodeGenerated, Detail: "written by the engine"}
	}
	if s := versionlife.Str(rec, "status"); s != "" && s != RunRunning {
		return model.FieldError{Field: "/status", Code: model.CodeGenerated, Detail: "a run starts running"}
	}
	trig, err := TriggerOf(ver["definition"])
	if err != nil {
		return err
	}
	record := versionlife.Str(rec, "record_id")
	delete(rec, "input")
	resource := trig.At.Resource // an `at` flow starts from a record of its resource, as an event flow does
	if trig.Type != "" {
		resource, _, _ = strings.Cut(trig.Type, ".")
	}
	if resource != "" {
		// the input is what BOTH the starter's get and the flow account's get show of the record: a field hidden from either is not in it
		mine, found, err := read(ctx, resource, record, nil)
		if err != nil {
			return err
		}
		if !found {
			return noRecord
		}
		a := model.ActorFrom(ctx)
		theirs, found, err := read(ctx, resource, record, map[string]any{"flow_id": versionlife.Str(ver, "flow_id"), "started_by": a.ID, "started_via": ViaList(a.Via)}) // the same chain the run will have
		if err != nil {
			return err
		}
		if !found {
			return model.FieldError{Field: "/record_id", Code: "flow_not_allowed", Detail: "the account of the flow may not read the record"}
		}
		for k := range mine {
			if _, shown := theirs[k]; !shown {
				delete(mine, k)
			}
		}
		in := ops.Input(resource, mine)
		switch ok, err := ops.Holds(trig, ver["definition"], req.At, nil, in); {
		case err != nil: // criteria that cannot be judged are a fault, not "not met"
			return err
		case !ok:
			return model.FieldError{Field: "/record_id", Code: "criteria_not_met", Detail: "the record does not meet the criteria of the trigger"}
		}
		rec["input"] = in
	} else if record != "" {
		return model.FieldError{Field: "/record_id", Code: "no_trigger", Detail: "the version has no trigger: it starts from no record"}
	}
	fl, found, err := rd.Get(model.ResFlow, versionlife.Str(ver, "flow_id"))
	if err != nil || !found {
		return err
	}
	rec["flow_id"], rec["flow_version_id"], rec["started_by"], rec["trigger_key"] = fl["id"], ver["id"], model.ActorFrom(ctx).ID, "manual:"+model.NewID()
	if via := model.ActorFrom(ctx).Via; via != "" { // the chain the starter acts through is the run's, before the starter
		rec["started_via"] = ViaList(via)
	}
	rec[FieldOneRunPerRecord] = fl[FieldOneRunPerRecord] != false
	rec["status"] = RunRunning
	return nil
}
