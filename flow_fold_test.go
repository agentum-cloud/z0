// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// W5-F F5 (560 M1): a flow folds with the fold of the app, as a table row does: the criteria of its trigger and the `when` of its steps judge
// `fold` of a literal with WithSearchFold, never with DefaultFold alone. The app's fold maps "đ" to "d" (DefaultFold leaves it), so "Đức" folds to
// "duc" in the app and to "đuc" by default: a refund noted "duc" starts the flow only in the app that has the fold.
func TestAFlowFoldsWithTheFoldOfTheApp(t *testing.T) {
	t.Parallel()
	own := func(s string) string { return strings.NewReplacer("đ", "d").Replace(model.DefaultFold(s)) }
	for _, custom := range []bool{false, true} {
		onPostgres(t, func(t *testing.T, mk appMaker) {
			var opts []Option
			if custom {
				opts = append(opts, WithSearchFold(own))
			}
			w := newFlowWorld(t, mk, opts...)
			def := `{"trigger":{"type":"refund.create","criteria":{"field":"$input.note","eq":{"fold":["Đức"]}}},"steps":[` +
				`{"stepId":"hold","delay":"1s","when":{"field":"$input.note","eq":{"fold":["Đức"]}}}]}`
			fid, vid := w.flow("folds", def)
			w.rows(fid)
			w.activateVersion(vid)
			w.make("/refunds", `{"amount":7,"note":"duc"}`)
			if !custom {
				w.quiet()
				if runs := w.runsOf(fid, 0); len(runs) != 0 {
					t.Fatalf("the default fold makes %v of Đức and the note is duc: %d runs, want none", model.DefaultFold("Đức"), len(runs))
				}
				return
			}
			run := w.waitRuns(fid, 1)[0]["id"].(string)
			if got := w.ends(run); got != fl.RunCompleted || w.steps(run)["hold"]["status"] != "completed" {
				t.Errorf("the run is %s, its steps %v: the `when` must fold as the criteria do", got, w.steps(run))
			}
		})
	}
}
