// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The snapshot and the item's answer survived a restart. The answer has a
// real version but kept text for a decimal. Even when the incident PATCH
// succeeds, the item cannot finish and compensation cannot start a plan.
func TestStaleDecisionStopsEachAndCompensation(t *testing.T) {
	t.Parallel()
	vid := model.NewID()
	sig := versionlife.SignatureOf(map[string]any{"outputs": []any{map[string]any{"name": "per", "type": "decimal"}}})
	ask := fl.Step{ID: "ask", Operation: fl.EvaluateID, Parameters: map[string]any{"id": "prices"},
		Signature: &sig, Outputs: map[string]string{"price": "outputs/per"}}
	each := fl.Step{ID: "orders", Each: &fl.EachOf{Operation: "list_orders", Body: []fl.Step{ask}}}
	steps := []fl.Step{each}
	node := fl.ItemNode(each.ID, 0, ask.ID)
	saved := map[string]any{"version_id": vid, "row": "unit", "price": "10.5"}
	item := map[string]any{"id": "first"}
	rows := map[string]map[string]any{
		fl.SnapshotNode(each.ID): {"status": fl.StepCompleted, "outcome": map[string]any{"ok": map[string]any{"items": []any{item}}}},
		node:                     {"status": fl.StepCompleted, "outcome": map[string]any{"ok": saved}},
	}
	for _, path := range []string{"item", "each", "undo"} {
		t.Run(path, func(t *testing.T) {
			reads, writes := 0, 0
			host := Host{AnswerSource: func(_ context.Context, id string) (versionlife.Evaluation, error) {
				reads++
				if id != vid {
					t.Fatalf("looked up version %q, want %q", id, vid)
				}
				return versionlife.Evaluation{Version: vid, Decision: "prices", Signature: sig}, nil
			}}
			api := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				writes++
				var body map[string]any
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				want := map[string]any{"status": fl.RunIncident, fl.FieldIncidentCode: fl.IncidentValue, "node": node}
				if req.Method != http.MethodPatch || req.URL.Path != "/flow_runs/run" || !maps.Equal(body, want) {
					t.Fatalf("unexpected request %s %s %v", req.Method, req.URL.Path, body)
				}
				w.WriteHeader(http.StatusOK)
			})
			r := &Runner{Engine: &Engine{Host: host}, Ctx: t.Context(), ID: "run", API: api}
			rd := fl.Reading{Done: map[string]map[string]any{}}
			run := map[string]any{"try": json.Number("1")}
			const tag = `"1"`
			switch path {
			case "item":
				rd.Item, rd.Each = item, each.ID
				failed, done, err := r.item(run, tag, nil, steps, each, 0, rd, rows)
				if failed || done || err != nil || len(rd.Done) != 0 {
					t.Fatalf("failed=%t done=%t err=%v kept=%v", failed, done, err, rd.Done)
				}
			case "each":
				if again, err := r.each(run, tag, nil, steps, each, rows, rd); again || err != nil {
					t.Fatalf("each again=%t err=%v", again, err)
				}
			case "undo":
				if again, err := r.undo(run, tag, nil, steps, rows); again || err != nil {
					t.Fatalf("undo again=%t err=%v", again, err)
				}
			}
			if reads != 1 || writes != 1 {
				t.Fatalf("got %d version reads and %d requests, want one read and only the incident", reads, writes)
			}
		})
	}
}
