// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import "testing"

// Every route that takes a JSON body has its body schema in the served OpenAPI document: an object with members, that refuses a member
// it does not name (the schemas come from the structs the routes decode into).
func TestEveryJSONRouteHasItsBodySchemaInTheDocument(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	c, doc, _ := r.do(t, "GET", "/openapi.json", s(tk, "access_token"), "")
	if c != 200 {
		t.Fatal(c)
	}
	at := func(v any, keys ...string) any {
		for _, k := range keys {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		return v
	}
	for _, p := range []string{"signup", "otp", "otp/verify", "login", "login/mfa", "login/mfa/enrol", "login/mfa/enrol/confirm", "keys", "password", "email"} {
		ref, _ := at(doc, "paths", "/auth/"+p, "post", "requestBody", "content", "application/json", "schema", "$ref").(string)
		if ref == "" {
			t.Errorf("/auth/%s has no body schema", p)
			continue
		}
		name := ref[len("#/components/schemas/"):]
		sch := at(doc, "components", "schemas", name)
		if props, _ := at(sch, "properties").(map[string]any); len(props) == 0 || at(sch, "additionalProperties") != false {
			t.Errorf("/auth/%s: %s is %v", p, name, sch)
		}
	}
}
