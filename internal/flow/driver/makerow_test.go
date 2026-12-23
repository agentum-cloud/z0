// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"fmt"
	"net/http"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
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
