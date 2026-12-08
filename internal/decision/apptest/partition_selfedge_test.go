// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A self edge stays inside the partition like any other: a node of firm A re-parented onto a node of firm B, by a person who may enter both,
// is the 400 unknown_reference of an id that names nothing (never the key violation of the database, and never stored), on a patch and on a
// create; a parent of its own firm is taken.
func TestAParentOfAnotherPartitionIsUnknownReferenceOnASelfEdge(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		node := func(firm, parent string) string {
			body := fmt.Sprintf(`{"name":"n","firm_id":%q}`, firm)
			if parent != "" {
				body = fmt.Sprintf(`{"name":"n","firm_id":%q,"parent_id":%q}`, firm, parent)
			}
			return w.create(w.mai, "/nodes", body)
		}
		inA, inB := node(w.A, ""), node(w.B, "")
		child := node(w.A, inA) // a parent of the same firm is taken
		path := "/nodes/" + child
		tag := w.etagOf(w.mai, path)
		wantCode, wantBody := w.Call(w.mai, "PATCH", path, fmt.Sprintf(`{"parent_id":%q}`, model.NewID()), "If-Match", tag)
		if wantCode != 400 || !strings.Contains(string(wantBody), model.CodeUnknownReference) || !strings.Contains(string(wantBody), `"/parent_id"`) {
			t.Fatalf("an id that names nothing: %d %s, want 400 unknown_reference at /parent_id", wantCode, wantBody)
		}
		if code, out := w.Call(w.mai, "PATCH", path, fmt.Sprintf(`{"parent_id":%q}`, inB), "If-Match", tag); code != wantCode || cutIDs(out) != cutIDs(wantBody) {
			t.Errorf("mai re-parents a node of A onto a node of B: %d %s, want the answer for an absent id: %d %s", code, out, wantCode, wantBody)
		}
		if got := w.etagOf(w.mai, path); got != tag {
			t.Error("a refused re-parent changed the node")
		}
		if code, out := w.Call(w.mai, "POST", "/nodes", fmt.Sprintf(`{"name":"n","firm_id":%q,"parent_id":%q}`, w.A, inB)); code != wantCode || cutIDs(out) != cutIDs(wantBody) {
			t.Errorf("mai creates a node of A under a node of B: %d %s, want the answer for an absent id: %d %s", code, out, wantCode, wantBody)
		}
	})
}
