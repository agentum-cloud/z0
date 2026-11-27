// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"reflect"
	"testing"
)

// TestMergePatchMergesObjects is the example of RFC 7396 §3: an object member is
// merged, any other value replaces, and null removes below the top.
func TestMergePatchMergesObjects(t *testing.T) {
	target := map[string]any{"a": "b", "c": map[string]any{"d": "e", "f": "g"}}
	patch := map[string]any{"a": "z", "c": map[string]any{"f": nil}}
	got := MergePatch(target, patch, true)
	want := map[string]any{"a": "z", "c": map[string]any{"d": "e"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("merged to %v, want %v", got, want)
	}
	if target["c"].(map[string]any)["f"] != "g" {
		t.Error("the target was changed")
	}
}
