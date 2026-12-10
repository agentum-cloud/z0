// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// The five fields the Hook keeps are HookSet (RT81 S3): a body that names one with another value is the 400 generated, on a create, a
// PATCH and a PUT, where it used to be overwritten without a word.
func TestABodyNamingAHookSetFieldIsRefused(t *testing.T) {
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","proposal":"set","proposed_value":"5"}`), "id")
	for field, v := range map[string]string{"status": `"active"`, "proposed_by": `"bob"`, "proposed_via": `"x"`, "base": `"shop.api.x"`, "redacted": `true`} {
		body := `{"` + field + `":` + v + `}`
		for _, c := range []struct{ method, path, body string }{
			{"POST", "/settings", `{"key":"shop.api.rate",` + body[1:]},
			{"PATCH", "/settings/" + id, body},
		} {
			code, m := h.call("ann", c.method, c.path, c.body)
			if code != 400 || !hasCode(m, "generated") {
				t.Errorf("%s naming %s: %d %v, want 400 generated", c.method, field, code, m)
			}
		}
	}
	if _, m := h.call("ann", "GET", "/settings/"+id, ""); str(m, "status") != "inactive" || str(m, "proposed_by") != "ann" || m["redacted"] != false {
		t.Errorf("a refused body changed the record: %v", m)
	}
	// what a GET showed may be sent back: a repeat of the stored value is no change
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"status":"inactive","proposed_by":"ann"}`)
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

// OpenAPI marks the five read only: a client reads what the module keeps and never writes it.
func TestTheDocumentMarksTheHookSetFieldsReadOnly(t *testing.T) {
	h := newHI(t)
	_, doc := h.call("ann", "GET", "/openapi.json", "")
	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	found := false
	for _, s := range schemas {
		props, _ := s.(map[string]any)["properties"].(map[string]any)
		if props["proposed_via"] == nil || props["proposal"] == nil {
			continue
		}
		found = true
		for _, f := range []string{"status", "proposed_by", "proposed_via", "base", "redacted"} {
			if p, _ := props[f].(map[string]any); p["readOnly"] != true {
				t.Errorf("%s is not readOnly: %v", f, p)
			}
		}
		if p, _ := props["proposal"].(map[string]any); p["readOnly"] == true {
			t.Errorf("proposal is a client's field: %v", p)
		}
	}
	if !found {
		t.Fatal("no schema of a setting in the document")
	}
}
