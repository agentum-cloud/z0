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

// An AppendOnly resource (core's decision_approval) has list, create and get only: a PUT, PATCH or DELETE of a record answers 405, and
// no OpenAPI path, catalogue row or operation of Operations offers an update, patch, delete or restore of it.
func TestAppendOnlyHasNoChange(t *testing.T) {
	a, err := New([]Interface{Mailing{}}, InMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ts := httptest.NewServer(a)
	defer ts.Close()
	item := ts.URL + "/decision_approvals/9b2f1c3e-0d4a-4f5e-8a6b-7c8d9e0f1a2b"
	for _, m := range []string{"PUT", "PATCH", "DELETE"} {
		if c, b := send(t, m, item, `{}`, ""); c != http.StatusMethodNotAllowed {
			t.Errorf("%s of an approval: %d %s", m, c, b)
		}
	}
	res, err := http.Get(ts.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if !strings.Contains(string(spec), `"create_decision_approval"`) {
		t.Error("the OpenAPI document has no create of an approval")
	}
	for _, name := range []string{"update", "patch", "delete", "restore"} {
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
	if b, _ := json.Marshal(names); string(b) != `["list","create","get"]` {
		t.Errorf("the operations of an approval: %s", b)
	}
}
