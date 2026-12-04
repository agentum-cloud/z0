// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// The runs and the steps are written by the module's own handler through its api, and by nobody else: not a client, not another handler of the
// app, not a hook of the app through its Writer, and not the module's handler when the request is sent without the mark (the effect of a call,
// which is judged as the run's principal).
func TestOnlyTheModulesHandlerWritesRunsAndSteps(t *testing.T) {
	var strangerRun, strangerStep atomic.Int32
	plainRun.Store(0)
	stranger := z0.Handler{Name: "stranger", Resources: []string{"kick"}, Func: func(ctx context.Context, api http.Handler, e z0.Event) error {
		c, b := apiCall(ctx, api, "GET", "/kicks/"+e.RecordID, "")
		var k map[string]any
		if json.Unmarshal([]byte(b), &k) != nil || c != 200 || str(k, "name") == "" {
			return nil
		}
		run, _ := apiCall(ctx, api, "POST", "/flow_runs", `{"flow_version_id":"`+str(k, "name")+`","status":"running","at":"2026-12-04T00:00:00Z"}`)
		step, _ := apiCall(ctx, api, "POST", "/flow_steps", `{"flow_run_id":"00000000-0000-4000-8000-000000000000","node":"n","phase":"do","try":1}`)
		strangerRun.Store(int32(run))
		strangerStep.Store(int32(step))
		return nil
	}}
	h := startWith(t, true, z0.WithHandler(stranger))
	vid := s(h.draft("ann", h.newFlow("f"), good), "id")

	// a hook of the app writing a run through its Writer is no engine
	if c, m := h.call("ann", "POST", "/kicks", `{"name":"run:`+vid+`"}`); c < 400 {
		t.Errorf("a hook of the app wrote a run through its Writer: %d %v", c, m)
	}
	// the module's handler writes a run, a step and a task; another handler, though through its api too, writes none
	h.kick(vid)
	for i := 0; i < 100 && (strangerRun.Load() == 0 || plainRun.Load() == 0); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	for _, res := range []string{"flow_runs", "flow_steps", "flow_tasks"} {
		if items, _ := h.must(200, "ann", "GET", "/"+res, "")["items"].([]any); len(items) != 1 {
			t.Errorf("%s: %d rows, want the one the module's handler wrote (a refused write leaves none)", res, len(items))
		}
	}
	if strangerRun.Load() != 422 || strangerStep.Load() == 201 {
		t.Errorf("another handler: run %d, step %d, want 422 and a refusal", strangerRun.Load(), strangerStep.Load())
	}
	if plainRun.Load() != 422 {
		t.Errorf("the module's handler without the mark wrote a run: %d, want 422", plainRun.Load())
	}
}
