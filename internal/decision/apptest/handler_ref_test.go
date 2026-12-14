// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/decision"
)

// The reference $request.handler is NULL for no handler wherever it stands, an aggregate's where too, and the name it is bound under is no
// document's to say.
func TestTheBoundNameOfTheHandlerReference(t *testing.T) {
	t.Parallel()
	in := []byte(`[{"name":"n","value":{"count":{"resource":"item","where":{"field":"owner","eq":{"ref":"$request.handler"}}}}}]`)
	bound, err := decision.ParseInputs(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(bound)
	if got := string(b); !strings.Contains(got, `"$request.handler_ref"`) || strings.Contains(got, `"$request.handler"`) {
		t.Errorf("an aggregate's where keeps the reference: %s", got)
	}
	cat := itemCatalogue(t)
	for _, when := range []string{`{"field":"owner","eq":{"ref":"$request.handler_ref"}}`, `{"field":"$request.handler_ref","eq":"flow"}`} {
		if err := CheckOnly(cat, "item", TableJSON("", RowJSON("mine", "allow", when))); err == nil || !strings.Contains(err.Error(), "handler_ref") {
			t.Errorf("%s: %v, want a fault naming handler_ref", when, err)
		}
	}
}
