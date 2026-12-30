// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestDecisionAnswer(t *testing.T) {
	t.Parallel()
	values := map[string]any{"price": json.Number("10.5"), "zero": json.Number("0"), "flag": false, "empty": "", "nil": nil}
	body := map[string]any{"row": "r1", "version_id": "v1", "outputs": values}
	want := map[string]any{"row": "r1", "version_id": "v1", "a": values["price"], "b": values["zero"], "c": false, "d": ""}
	got := map[string]any{}
	if !decisionAnswer(got, body, map[string]string{"a": "outputs/price", "b": "outputs/zero", "c": "outputs/flag", "d": "outputs/empty"}) || !maps.Equal(got, want) {
		t.Fatal(got)
	}
	for _, outputs := range []map[string]string{{"row": "outputs/price"}, {"version_id": "outputs/price"}, {"a": "outputs/missing"}, {"a": "outputs/nil"}, {"a": "effect"}} {
		if decisionAnswer(map[string]any{}, body, outputs) {
			t.Errorf("kept %v", outputs)
		}
	}
	delete(body, "version_id")
	if decisionAnswer(map[string]any{}, body, nil) {
		t.Fatal("missing version")
	}
}
