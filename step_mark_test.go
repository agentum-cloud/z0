// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Squatter is an app resource whose Hook writes, through the Writer, what only the activate of a flow writes: its pointer.
type Squatter struct{ Schema }

func (Squatter) Fields() []Field {
	return []Field{String("flow").MaxLen(36), String("target").MaxLen(36), String("what").MaxLen(10)}
}

func (Squatter) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		w := WriterFrom(ctx)
		switch rec["what"] {
		case "pointer":
			return w.Patch("flow", rec["flow"].(string), map[string]any{"active_version_id": rec["target"]})
		}
		return nil
	}
}

// The activate of a flow is a route (a named move), and a Writer has no way to name one: a Hook of the app that asks for the pointer through
// its Writer writes an Immutable field with no route, so the pointer stays as the activate left it and the create of the Hook is refused. (RT98:
// the Writer's nested activate, judged as the actor, went with the status it set; the activate is judged by the parent's table, in versions_test.go.)
func TestAnAppHookCannotMoveThePointer(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Squatter{}}, withOpenRules(), withOpenFlowRules(), withOpenFlowRules("squatter"), asAnn)
		flow, v1 := flowFixture(t, ts.URL, "squat")
		_, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
		v2 := idOf(t, b)
		activateFlowVersion(t, ts.URL, v1)
		if code, _, b := hdo(t, "POST", ts.URL+"/squatters", `{"flow":"`+flow+`","target":"`+v2+`","what":"pointer"}`); code != 400 && code != 422 { // the Hook's refusal, not a closed resource (403)
			t.Errorf("a Hook that writes the pointer: %d %s, want 400 or 422", code, b)
		}
		_, _, b = hdo(t, "GET", ts.URL+"/flows/"+flow, "")
		var m map[string]any
		_ = json.Unmarshal([]byte(b), &m)
		if m["active_version_id"] != v1 {
			t.Errorf("the pointer is %v, want %s", m["active_version_id"], v1)
		}
	})
}

// ForgeTarget is a resource whose table refuses every patch; Forger is an app resource whose Hook tries to patch a ForgeTarget as a step,
// through whatever the value WriterFrom gives it offers (F1 of rev-18-2c: a method Step on that value forged the mark).
type ForgeTarget struct{ Schema }

func (ForgeTarget) Fields() []Field { return []Field{String("secret").MaxLen(20)} }

type Forger struct{ Schema }

func (Forger) Fields() []Field {
	return []Field{String("target").MaxLen(36), String("what").MaxLen(10).Optional()}
}

func (Forger) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		patch := map[string]any{"secret": "pwned"}
		w := WriterFrom(ctx)
		if s, ok := w.(interface {
			Step(resource, id string, patch map[string]any) error
		}); ok {
			return s.Step("forge_target", rec["target"].(string), patch)
		}
		return w.Patch("forge_target", rec["target"].(string), patch)
	}
}

// TestAnAppHookCannotForgeAStep: nothing a Hook of an app can reach makes the mark of a step, so the table of a resource that refuses a
// patch refuses the Hook's, whatever method the Writer it holds has.
func TestAnAppHookCannotForgeAStep(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		opts := append(seedTables(table{ForgeTarget{}, denyAction("patch")}), withOpenFlowRules("forger"), asAnn)
		_, ts := mk(t, []Interface{ForgeTarget{}, Forger{}}, opts...)
		code, _, b := hdo(t, "POST", ts.URL+"/forge_targets", `{"secret":"ok"}`)
		if code != 201 {
			t.Fatalf("create the target: %d %s", code, b)
		}
		id := idOf(t, b)
		if code, _, b := hdo(t, "POST", ts.URL+"/forgers", `{"target":"`+id+`"}`); code != 403 {
			t.Errorf("a Hook that patches the target: %d %s, want 403", code, b)
		}
		_, _, b = hdo(t, "GET", ts.URL+"/forge_targets/"+id, "")
		var m map[string]any
		_ = json.Unmarshal([]byte(b), &m)
		if m["secret"] != "ok" {
			t.Errorf("the target reads %v, want ok", m["secret"])
		}
	})
}

// A request is a step only when core queued it: nothing outside the model builds one.
func TestAZeroRequestIsNoStep(t *testing.T) {
	t.Parallel()
	if model.IsStep(model.Request{Outer: &model.Request{}}) || model.IsStep(model.Request{}) {
		t.Error("a request nobody marked is a step")
	}
}
