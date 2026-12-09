// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An Immutable resource (core's decision_approval) has list, create, get and delete only: a PUT or PATCH of a record answers 405, its
// restore path does not exist (404), a DELETE (the withdrawal) is routed, and no OpenAPI path, catalogue row or operation of Operations offers an update, patch or
// restore of it.
func TestImmutableHasNoChange(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Mailing{}}, InMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ts := httptest.NewServer(a)
	defer ts.Close()
	item := ts.URL + "/decision_approvals/9b2f1c3e-0d4a-4f5e-8a6b-7c8d9e0f1a2b"
	for _, m := range []string{"PUT", "PATCH"} {
		if code, b := send(t, m, item, `{}`, ""); code != http.StatusMethodNotAllowed {
			t.Errorf("%s of an approval: %d %s", m, code, b)
		}
	}
	if code, b := send(t, "POST", item+"/restore", `{}`, ""); code != http.StatusNotFound { // no restore path at all
		t.Errorf("restore of an approval: %d %s", code, b)
	}
	if code, b := send(t, "DELETE", item, "", ""); code == http.StatusMethodNotAllowed {
		t.Errorf("DELETE of an approval (its withdrawal): %d %s", code, b)
	}
	res, err := http.Get(ts.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	for _, name := range []string{"create", "delete"} {
		if !strings.Contains(string(spec), `"`+name+`_decision_approval"`) {
			t.Errorf("the OpenAPI document has no %s of an approval", name)
		}
	}
	for _, name := range []string{"update", "patch", "restore"} {
		if strings.Contains(string(spec), `"`+name+`_decision_approval"`) {
			t.Errorf("the OpenAPI document has the %s of an approval", name)
		}
	}
	ops, err := Operations([]Interface{Mailing{}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range ops {
		if o.Resource == "decision_approval" {
			names = append(names, o.Name)
		}
	}
	if b, _ := json.Marshal(names); string(b) != `["list","create","delete","get"]` {
		t.Errorf("the operations of an approval: %s", b)
	}
}
