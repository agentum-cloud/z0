// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// Spec is the version life of a flow: the frame the decision tables use too. allowed is the question of core's rules (the Allowed of the
// judge), asked first of a create so a caller with no right is told nothing about the flows there are.
func Spec(rs []model.Resource, allowed func(context.Context, model.Request) error) versionlife.Spec {
	return versionlife.Spec{
		Check:  newCatalogue(rs, allowed).check,
		Parent: ResFlow, Version: ResVersion, ParentKey: "flow_id", Pointer: "active_version_id",
		Frozen: []string{"definition", "flow_id"}, Server: []string{"trigger_type"},
		MayCreate: func(ctx context.Context, req model.Request, rec map[string]any) error {
			return versionlife.MayCreate(ctx, allowed, req, rec)
		},
	}
}

// Hooks is rs with the hooks of the five flow resources; every other resource is left as it is.
//
// read reads a record as a get of the starter or of the account of a run shows it (the input of a manual start, the wait's read of its record), and
// timeout is the setting z0.flow.wait_timeout in force.
func Hooks(rs []model.Resource, allowed func(context.Context, model.Request) error, read ReadAs, timeout func(context.Context) time.Duration) []model.Resource {
	spec := Spec(rs, allowed)
	ops := NewOps(rs)
	out := make([]model.Resource, len(rs))
	for i, r := range rs {
		switch r.Name {
		case ResFlow:
			r.Hook = func(ctx context.Context, req model.Request, rec map[string]any) error {
				if req.Op == model.OpDelete || req.Op == model.OpRestore {
					return nil
				}
				if err := spec.MayCreate(ctx, req, rec); err != nil {
					return err
				}
				if err := spec.GuardPointer(req, rec); err != nil {
					return err
				}
				return guardOneRun(ctx, req, rec)
			}
		case ResVersion:
			r.Hook = spec.VersionHook
		case ResRun:
			r.Hook = runHook(spec.MayCreate, ops, read)
		case ResStep:
			r.Hook = stepHook(spec.MayCreate)
		case ResWait:
			r.Hook = waitHook(spec.MayCreate, ops, read, timeout)
		}
		out[i] = r
	}
	return out
}

// guardOneRun refuses a change of one_run_per_record while a run of the flow is live: the option never turns on while a run that did not ask
// for it is live, and never off under one that did.
func guardOneRun(ctx context.Context, req model.Request, rec map[string]any) error {
	if rec[OneRunKey] == nil { // optional in the schema so a create may leave it out; never stored empty
		rec[OneRunKey] = true
	}
	if req.Old == nil || versionlife.SameJSON(req.Old[OneRunKey], rec[OneRunKey]) {
		return nil
	}
	live := make([]any, len(LiveRun))
	for i, s := range LiveRun {
		live[i] = s
	}
	runs, err := model.ReaderFrom(ctx).List(ResRun, 1, model.CondEq("flow_id", versionlife.Str(req.Old, "id")), model.CondIn("status", live...))
	if err != nil {
		return err
	}
	if len(runs) > 0 {
		return model.FieldError{Field: "/" + OneRunKey, Code: "run_live", Detail: "a flow's option changes only while none of its runs is live"}
	}
	return nil
}

// isEngine says req is the engine's own bookkeeping: made through the api of its handler, which only core hands out.
func isEngine(req model.Request) bool { return req.Internal && req.Handler == HandlerName }

// hook is a Hook of a resource only the engine writes. A create is first asked of the rules (mayCreate), as core's other create hooks do, so a
// caller with no right is told by the rule, not by this refusal, that the resource is there.
type hook = func(context.Context, model.Request, map[string]any) error

func engineOnly(mayCreate hook) hook {
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if isEngine(req) {
			return nil
		}
		if err := mayCreate(ctx, req, rec); err != nil {
			return err
		}
		return fmt.Errorf("%s is written by the flow engine alone: a client reads it", req.Resource)
	}
}

// runServer are the fields of a run that no client writes, not even with a move: the move changes the status and nothing else.
var runServer = []string{"flow_id", "flow_version_id", "input", "started_by", "started_via", "trigger_key", "record_id", "one_per_record", "node", "paused_at"}

// runHook lets the engine write a run, and a client only a move of one that already exists (retry, pause, resume, compensate, terminate:
// who may is a row of the permission table of flow_runs), which changes its status and nothing else.
func runHook(mayCreate hook, ops Ops, read ReadAs) hook {
	refuse := engineOnly(mayCreate)
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if isEngine(req) {
			if req.Op != model.OpCreate {
				return nil
			}
			// the option is the flow's as this transaction reads it, never what the engine's body says: the owner may turn it on between the
			// engine's read of the flow and this insert, and a run that did not ask for it must not go live while the option is on
			if _, ok := rec["flow_id"]; !ok {
				rec["flow_id"] = nil // so that the pointer of a fault names a member
			}
			f, found, err := model.ReaderFrom(ctx).Get(ResFlow, versionlife.Str(rec, "flow_id"))
			switch {
			case err != nil:
				return err
			case !found:
				return model.FieldError{Field: "/flow_id", Code: "not_found", Detail: "no such flow"}
			}
			rec["one_per_record"] = f[OneRunKey] != false
			return nil
		}
		if req.Op == model.OpCreate { // a person starts a run by hand
			return startByHand(ctx, req, rec, mayCreate, ops, read)
		}
		if req.Old == nil || req.Move == "" || req.Op != model.OpUpdate && req.Op != model.OpPatch {
			return refuse(ctx, req, rec)
		}
		for _, k := range runServer {
			if !versionlife.SameJSON(req.Old[k], rec[k]) {
				return errors.New(k + ": a move changes the status of a run and nothing else")
			}
		}
		return nil
	}
}
