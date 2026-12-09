// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Squatter is an app resource whose Hook writes, through the Writer, what only the activation of a version writes: the pointer of a flow
// (what "pointer") or the retirement of a version (what "retire").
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
		case "retire":
			return w.Patch("flow_version", rec["target"].(string), map[string]any{"status": "retired"})
		case "activate":
			return w.Patch("flow_version", rec["target"].(string), map[string]any{"status": "active"})
		}
		return nil
	}
}

// An activation step is the write core queues with model.QueueStep under the activation: a Hook of the app that asks for the same writes
// through its Writer makes no step, so the pointer and the status stay as the activation left them and the create of the Hook is refused.
func TestAnAppHookCannotMakeAnActivationStep(t *testing.T) {
	t.Parallel()
	onBothStores(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Squatter{}}, withOpenRules(), withOpenFlowRules(), withOpenFlowRules("squatter"), asAnn)
		flow, v1 := flowFixture(t, ts.URL, "squat")
		_, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
		v2 := idOf(t, b)
		_, h, _ := hdo(t, "GET", ts.URL+"/flow_versions/"+v1, "")
		if code, _, b := hdo(t, "POST", ts.URL+"/flow_versions/"+v1+"/activate", "", "If-Match", h.Get("ETag")); code != 200 {
			t.Fatalf("activate v1: %d %s", code, b)
		}
		field := func(path, k string) any {
			_, _, b := hdo(t, "GET", ts.URL+path, "")
			var m map[string]any
			_ = json.Unmarshal([]byte(b), &m)
			return m[k]
		}
		for _, what := range []string{"pointer", "retire"} {
			version := map[string]string{"pointer": v2, "retire": v1}[what]
			if code, _, b := hdo(t, "POST", ts.URL+"/squatters", `{"flow":"`+flow+`","target":"`+version+`","what":"`+what+`"}`); code != 400 && code != 422 { // the Hook's refusal, not a closed resource (403)
				t.Errorf("a Hook that writes the %s of an activation: %d %s, want 400 or 422", what, code, b)
			}
		}
		if got := field("/flows/"+flow, "active_version_id"); got != v1 {
			t.Errorf("the pointer is %s, want %s", got, v1)
		}
		if got := field("/flow_versions/"+v1, "status"); got != "active" {
			t.Errorf("v1 is %s, want active", got)
		}
	})
}

// A nested move is a move judged by the table as the actor (18.2c, F2): a Hook's Writer.Patch with status active activates the version
// (the pointer moves), and a deny row on activate refuses it, 403, with the version left as it was.
func TestAHookActivatesAVersionAsTheActor(t *testing.T) {
	t.Parallel()
	onBothStores(t, func(t *testing.T, mk appMaker) {
		status := func(base, v string) any {
			_, _, b := hdo(t, "GET", base+"/flow_versions/"+v, "")
			var m map[string]any
			_ = json.Unmarshal([]byte(b), &m)
			return m["status"]
		}
		_, ts := mk(t, []Interface{Squatter{}}, withOpenRules(), withOpenFlowRules(), withOpenFlowRules("squatter"), asAnn)
		flow, v1 := flowFixture(t, ts.URL, "nest-ok")
		if code, _, b := hdo(t, "POST", ts.URL+"/squatters", `{"flow":"`+flow+`","target":"`+v1+`","what":"activate"}`); code != 201 {
			t.Fatalf("a Hook that activates: %d %s", code, b)
		}
		if got := status(ts.URL, v1); got != "active" {
			t.Errorf("the version is %v, want active", got)
		}
		_, _, b := hdo(t, "GET", ts.URL+"/flows/"+flow, "")
		var m map[string]any
		_ = json.Unmarshal([]byte(b), &m)
		if m["active_version_id"] != v1 {
			t.Errorf("the pointer is %v, want %s", m["active_version_id"], v1)
		}

		deny := func(c *config) {
			b, _ := json.Marshal([]map[string]any{{"name": "deny-activate", "resource": "flow_version", "table": tableOf(denyAction("activate"))}})
			WithSeed(b)(c)
		}
		_, ts2 := mk(t, []Interface{Squatter{}}, withOpenRules(), withOpenFlowRules("flow", "flow_run", "flow_step", "flow_wait"), withOpenFlowRules("squatter"), deny, asAnn)
		flow2, w1 := flowFixture(t, ts2.URL, "nest-deny")
		if code, _, b := hdo(t, "POST", ts2.URL+"/squatters", `{"flow":"`+flow2+`","target":"`+w1+`","what":"activate"}`); code != 403 {
			t.Errorf("a Hook that activates under a deny row: %d %s, want 403", code, b)
		}
		if got := status(ts2.URL, w1); got == "active" {
			t.Error("the version is active after the refusal")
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
	onBothStores(t, func(t *testing.T, mk appMaker) {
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
