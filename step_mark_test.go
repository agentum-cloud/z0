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

// A request is a step only when core queued it: nothing outside the model builds one.
func TestAZeroRequestIsNoStep(t *testing.T) {
	t.Parallel()
	if model.IsStep(model.Request{Outer: &model.Request{}}) || model.IsStep(model.Request{}) {
		t.Error("a request nobody marked is a step")
	}
}
