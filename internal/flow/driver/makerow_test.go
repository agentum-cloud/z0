// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// TestAStepRefusedForWhereItsRunStandsIsNoFault: a row of a step refused because its run no longer runs, no longer compensates or never planned that
// undo ends the drive with no error, so the run is no incident; a refusal of another code is an error.
func TestAStepRefusedForWhereItsRunStandsIsNoFault(t *testing.T) {
	t.Parallel()
	for code, quiet := range map[string]bool{fl.FaultRunNotRunning: true, fl.FaultRunNotCompensating: true, fl.FaultNotUndone: true, "not_running": false} {
		r := &Runner{Engine: &Engine{}, Ctx: t.Context(), ID: "r", API: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = fmt.Fprintf(w, `{"code":"invalid_record","errors":[{"field":"/status","code":%q}]}`, code)
		})}
		if again, err := r.MakeRow(map[string]any{"node": "mk"}); again || (err == nil) != quiet {
			t.Errorf("%s: again %v, %v, want no error %v", code, again, err, quiet)
		}
	}
}

// TestAWriteThatTakesNoKeyIsNotSent: a flow that was saved while the engine served an action, and is run after a route has come to serve it, does not
// call the route: it takes no Idempotency-Key, so a send after a lost answer would be done twice. The operation is gone for it: a step with no row is
// refused, and one that may have been sent makes the run an incident, its row as it is. The control: the action the engine serves goes on to be asked.
func TestAWriteThatTakesNoKeyIsNotSent(t *testing.T) {
	t.Parallel()
	seal := fl.Step{ID: "seal", Operation: "seal_bag"}
	drive := func(served *model.Served, row map[string]any) (sent []string) {
		bag := model.Resource{Name: "bag", Plural: "bags", Fields: []model.Field{{Name: "s", Type: model.String}}, Actions: []model.Action{{Name: "seal", Served: served}}}
		r := &Runner{Engine: &Engine{Tune: new(Tuning), Ops: fl.NewOps([]model.Resource{bag})}, Ctx: t.Context(), ID: "r", API: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var b map[string]any
			_ = json.NewDecoder(req.Body).Decode(&b)
			said, _ := json.Marshal(b)
			sent = append(sent, req.Method+" "+req.URL.Path+" "+string(said))
			w.WriteHeader(map[string]int{http.MethodPost: http.StatusCreated, http.MethodPatch: http.StatusOK}[req.Method])
			_, _ = w.Write([]byte(`{}`))
		})}
		defer func() { _ = recover() }() // the control goes on to the host, and this engine has none
		_, _ = r.call(map[string]any{}, `"1"`, nil, []fl.Step{seal}, seal, row, fl.Reading{}, time.Now())
		return sent
	}
	if sent := drive(&model.Served{}, nil); len(sent) != 1 || !strings.HasPrefix(sent[0], "POST /flow_steps ") || !strings.Contains(sent[0], fl.IncidentOperationGone) {
		t.Errorf("a step with no row: %q, want its row made refused", sent)
	}
	if sent := drive(&model.Served{}, map[string]any{"id": "s1", "status": fl.StepActive}); len(sent) != 1 || !strings.HasPrefix(sent[0], "PATCH /flow_runs/r ") || !strings.Contains(sent[0], fl.IncidentOperationGone) {
		t.Errorf("a step that may have been sent: %q, want the run an incident and nothing else", sent)
	}
	if sent := drive(nil, nil); len(sent) != 0 {
		t.Errorf("an action of the engine's: %q, want it asked of the host", sent)
	}
}
