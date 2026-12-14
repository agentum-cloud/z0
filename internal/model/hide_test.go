// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

func TestHideCutsOnlySecretsAndNeverChangesTheStoredRecord(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "a", Fields: []Field{{Name: "x", Type: String}, {Name: "pin", Type: String, Secret: true}}}
	rec := Record{"id": "1", "x": "v", "pin": "p"}
	got := Hide(r, rec)
	if _, has := got["pin"]; has || got["x"] != "v" || rec["pin"] != "p" {
		t.Errorf("Hide: %v, stored %v", got, rec)
	}
	plain := Record{"id": "1", "x": "v"}
	if out := Hide(Resource{Name: "a", Fields: r.Fields[:1]}, plain); len(out) != len(plain) {
		t.Errorf("a resource with no Secret: %v", out)
	}
}

// The edge refusal: an edge is a Ref field, and the builder offers no Secret for it, so only a model can hold one.
func TestASecretRefIsRefused(t *testing.T) {
	t.Parallel()
	f := Field{Name: "owner", Type: Ref, Target: "b", Secret: true}
	if err := f.validateRules(); err == nil || !strings.Contains(err.Error(), "Secret") {
		t.Errorf("a Secret Ref: %v, want a refusal", err)
	}
}
