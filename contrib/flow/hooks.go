// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

var flowName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// Hook keeps the name well formed, the head to the moves of its versions, and a flow with a head undeleted.
func (Flow) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpDelete {
			if str(req.Old, "active_version_id") != "" {
				return errors.New("not_available: a flow with an active version is not deleted: retire the version first")
			}
			return nil
		}
		if n := str(rec, "name"); !flowName.MatchString(n) { // the length is the field's MaxLen
			return z0.FieldError{Field: "/name", Code: "bad_name", Detail: "allowed: [a-z][a-z0-9_-]*, at most 80 characters"}
		}
		if equal(req.Old["active_version_id"], rec["active_version_id"]) {
			return nil
		}
		if !headMove(req, rec) {
			return errors.New("server_field: active_version_id is set by the activate and retire moves of a version of this flow, never by a body")
		}
		return nil
	}
}

// headMove says the write of the head is the one a move of a version of this flow asks: activate puts that version at the head, retire frees it.
func headMove(req z0.Request, rec map[string]any) bool {
	o := req.Outer
	if o == nil || o.Resource != "flow_version" || req.Old == nil || str(o.Old, "flow_id") != str(req.Old, "id") {
		return false
	}
	switch o.Move {
	case "activate":
		return str(rec, "active_version_id") == str(o.Old, "id")
	case "retire":
		return rec["active_version_id"] == nil && str(req.Old, "active_version_id") == str(o.Old, "id")
	}
	return false
}

// HandlerName is the Name of the handler the flow engine registers (z0.WithHandler): the one writer of the runs and the steps. A request is the
// engine's own bookkeeping when it comes through the api of that handler, Request.Internal set and Request.Handler this name; no client, no
// other handler and no hook of an app is.
const HandlerName = "flow"

// readOnly refuses every write but the engine's own: the handler HandlerName writing through its api.
func readOnly(_ string) z0.Hook {
	return func(_ context.Context, req z0.Request, _ map[string]any) error {
		if !req.Internal || req.Handler != HandlerName {
			return errors.New("not_available: this resource is read-only to a client: the flow engine writes it")
		}
		return nil
	}
}

// Hook: a run is read by a client and written by the engine alone (its handler, through its api).
func (FlowRun) Hook() z0.Hook { return readOnly("flow_run") }

// Hook: a step is read by a client and written by the engine alone.
func (FlowStep) Hook() z0.Hook { return readOnly("flow_step") }

// Hook keeps who resolved a task, and when, from every body: the resolve move writes them from the request.
func (FlowTask) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		for _, k := range []string{"resolved_by", "resolved_at"} {
			if !equal(req.Old[k], rec[k]) {
				return serverField(k)
			}
		}
		if req.Move != "resolve" && !equal(req.Old["reason"], rec["reason"]) {
			return serverField("reason")
		}
		if req.Move == "resolve" {
			if r, _ := rec["reason"].(string); strings.TrimSpace(r) == "" {
				return errors.New("reason_required: say why the task is resolved, in 1 to 500 characters")
			}
			rec["resolved_by"], rec["resolved_at"] = req.Actor, req.At.UTC().Format(time.RFC3339Nano)
			// ponytail: the run is not touched here; the engine that writes tasks settles it.
		}
		return nil
	}
}

// Hook keeps the principal a trigger carries out of every body. The part that writes triggers stamps it from the request.
func (FlowTrigger) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		for _, k := range []string{"principal_actor", "principal_via", "principal_kind", "principal_token_kind", "principal_scopes", "set_at", "last_due"} {
			if !equal(req.Old[k], rec[k]) {
				return serverField(k)
			}
		}
		return nil
	}
}
