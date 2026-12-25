// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// 18.27b F4: a PUT shares the PATCH's refusal (another value of a HookSet field is 400 generated) and keeps what it omits.
func TestAPutNamingAHookSetFieldIsRefusedAndAnOmissionKeepsThem(t *testing.T) {
	t.Parallel()
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	code, m := h.call("ann", "PUT", "/settings/"+id, `{"key":"shop.api.rate","value":"50","status":"inactive"}`)
	if code != 400 || !hasCode(m, "generated") {
		t.Errorf("a PUT naming status: %d %v, want 400 generated", code, m)
	}
	h.must(200, "ann", "PUT", "/settings/"+id, `{"key":"shop.api.rate","value":"50"}`)
	_, m = h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "status") != "active" || str(m, "base") != "shop.api.rate" || m["redacted"] != false {
		t.Errorf("a PUT that omits the three changed them: %v", m)
	}
}

// The three fields the Hook keeps are HookSet (RT81 S3): a body that names one with another value is the 400 generated, on a create, a
// PATCH and a PUT, where it used to be overwritten without a word.
func TestABodyNamingAHookSetFieldIsRefused(t *testing.T) {
	t.Parallel()
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	for _, f := range []struct{ field, create, patch string }{ // each value is another than the default (a create) and than the stored one (a patch)
		{"status", `"active"`, `"inactive"`},
		{"base", `"shop.api.x"`, `"shop.api.x"`},
		{"redacted", `true`, `true`},
	} {
		for _, c := range []struct{ method, path, body string }{
			{"POST", "/settings", `{"key":"shop.api.rate","` + f.field + `":` + f.create + `}`},
			{"PATCH", "/settings/" + id, `{"` + f.field + `":` + f.patch + `}`},
		} {
			code, m := h.call("ann", c.method, c.path, c.body)
			if code != 400 || !hasCode(m, "generated") {
				t.Errorf("%s naming %s: %d %v, want 400 generated", c.method, f.field, code, m)
			}
		}
	}
	if _, m := h.call("ann", "GET", "/settings/"+id, ""); str(m, "status") != "active" || m["redacted"] != false {
		t.Errorf("a refused body changed the record: %v", m)
	}
	// what a GET showed may be sent back: a repeat of the stored value is no change
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"status":"active","base":"shop.api.rate"}`)
}

// hasCode says an invalid_record answer lists a field fault with code.
func hasCode(m map[string]any, code string) bool {
	errs, _ := m["errors"].([]any)
	for _, e := range errs {
		if f, _ := e.(map[string]any); str(f, "code") == code {
			return true
		}
	}
	return false
}

// OpenAPI marks the three read only: a client reads what the module keeps and never writes it; the value is the client's, and no field of a
// proposal is left (a change that needs approval cites an approval_request).
func TestTheDocumentMarksTheHookSetFieldsReadOnly(t *testing.T) {
	t.Parallel()
	h := newHI(t)
	_, doc := h.call("ann", "GET", "/openapi.json", "")
	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	found := false
	for _, s := range schemas {
		props, _ := s.(map[string]any)["properties"].(map[string]any)
		if props["base"] == nil || props["status"] == nil {
			continue
		}
		found = true
		for _, f := range []string{"status", "base", "redacted"} {
			if p, _ := props[f].(map[string]any); p["readOnly"] != true {
				t.Errorf("%s is not readOnly: %v", f, p)
			}
		}
		if p, _ := props["value"].(map[string]any); p["readOnly"] == true {
			t.Errorf("value is a client's field: %v", p)
		}
		for _, f := range []string{"proposal", "proposed_value", "proposed_by", "proposed_via"} {
			if props[f] != nil {
				t.Errorf("the schema of a setting still has %s", f)
			}
		}
	}
	if !found {
		t.Fatal("no schema of a setting in the document")
	}
}
