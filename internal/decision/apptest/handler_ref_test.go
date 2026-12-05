// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"strings"
	"testing"
)

// The reference $request.handler is NULL for no handler wherever it stands, an aggregate's where too, and the name it is bound under is no
// document's to say.
func TestTheBoundNameOfTheHandlerReference(t *testing.T) {
	in := []byte(`[{"name":"n","value":{"count":{"resource":"item","where":{"field":"owner","eq":{"ref":"$request.handler"}}}}}]`)
	if got := string(boundRefs(in)); !strings.Contains(got, `"$request.handler_ref"`) || strings.Contains(got, `"$request.handler"`) {
		t.Errorf("an aggregate's where keeps the reference: %s", got)
	}
	cat := itemCatalogue(t)
	for _, when := range []string{`{"field":"owner","eq":{"ref":"$request.handler_ref"}}`, `{"field":"$request.handler_ref","eq":"flow"}`} {
		if err := checkOnly(cat, "item", tableJSON("", rowJSON("mine", "allow", when))); err == nil || !strings.Contains(err.Error(), "handler_ref") {
			t.Errorf("%s: %v, want a fault naming handler_ref", when, err)
		}
	}
}
