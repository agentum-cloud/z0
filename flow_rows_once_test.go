// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// The driver reads the rows of a run's steps once for a delivery and keeps them up to date from its own writes: a run of one step and a run of four
// list /flow_steps the same number of times. (A write another drive made first is met by the Hook or the version and the rows are read again:
// TestSendRaceReadsAgain, TestSendRaceUndoReadsAgain.)
func TestADeliveryListsTheStepsAConstantNumberOfTimes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var lists atomic.Int32
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/flow_steps" {
				lists.Add(1)
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		listsOf := func(n int) int32 {
			steps := make([]string, n)
			for i := range steps {
				steps[i] = `{"stepId":"mk` + strconv.Itoa(i) + `","operationId":"create_refund","requestBody":{"amount":40}}`
			}
			fid, vid := w.flow("refund"+strconv.Itoa(n), defOf(steps...))
			w.rows(fid)
			w.quiet()
			lists.Store(0)
			if run := w.start(fid, vid, "ann", "", "k"+strconv.Itoa(n)); w.ends(run) != fl.RunCompleted {
				t.Fatalf("%d steps: %v", n, w.steps(run))
			}
			w.quiet()
			return lists.Load()
		}
		one, four := listsOf(1), listsOf(4)
		if one < 1 || four != one {
			t.Errorf("a run of one step listed its rows %d times, a run of four %d times: want the same", one, four)
		}
	})
}
