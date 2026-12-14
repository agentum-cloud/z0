// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Journal is a schema whose rule writes down every operation it is asked about.
type Journal struct{ Schema }

func (Journal) Fields() []Field { return []Field{String("name").MaxLen(20)} }

var journalSeen struct {
	sync.Mutex
	ops []string
}

// journalSpy writes down the operation of each request the rule of Journal is asked (spyOf); the allow-all row answers.
func journalSpy(_ context.Context, req Request) {
	journalSeen.Lock()
	defer journalSeen.Unlock()
	journalSeen.ops = append(journalSeen.ops, string(req.Op))
}

// seenSince returns the operations the rule was asked about since the last call.
func seenSince() []string {
	journalSeen.Lock()
	defer journalSeen.Unlock()
	defer func() { journalSeen.ops = nil }()
	return slices.Clone(journalSeen.ops)
}

// TestTheActionStringsAreFixed: the seven action strings are spelled as docs/stability.md says, on every surface they show on:
// the Go constants, the Request.Op a rule sees through a real write, the Event.Op a handler gets, the op of a batch and the names
// of the hypermedia controls. A change of the spelling of one fails here. The outbox op column of a stored row is pinned on the
// PostgreSQL by the suite of internal/postgres (emissionOfTheOps). "An unknown action is denied" has no test here: a rule is never asked one (the set is
// these seven) and a batch with an unknown op answers 400 invalid_operation before any rule.
//
//testhygiene:serial writes journalSeen, package state other tests share
func TestTheActionStringsAreFixed(t *testing.T) {
	seven := []string{"get", "list", "create", "update", "patch", "delete", "restore"}
	for i, a := range []model.Op{model.OpGet, model.OpList, model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore} {
		if string(a) != seven[i] {
			t.Errorf("model.Op %d is %q, want %q", i, a, seven[i])
		}
	}
	for i, a := range []Op{OpGet, OpList, OpCreate, OpUpdate, OpPatch, OpDelete, OpRestore} {
		if string(a) != seven[i] {
			t.Errorf("z0.Op %d is %q, want %q", i, a, seven[i])
		}
	}

	s := &sink{}
	_, ts := postgresApp(t, []Interface{Journal{}}, withHandler(th("h1", s.handle)), quick)
	url := ts.URL + "/journals"
	seenSince()
	// a real write of each operation: the rule is asked with that string (it may be asked about get too, to see the record)
	var id string
	step := func(op, method, path, body, version string) string {
		t.Helper()
		h := []string{"Accept", "application/json"}
		if version != "" {
			h = append(h, "If-Match", `"`+version+`"`)
		}
		c, b := send(t, method, url+path, body, "", h...)
		if c/100 != 2 {
			t.Fatalf("%s: %d %s", op, c, b)
		}
		if got := seenSince(); !slices.Contains(got, op) || slices.ContainsFunc(got, func(s string) bool { return !slices.Contains(seven, s) && s != "erase" }) { // the rule is asked about an erase too (erase_test.go)
			t.Errorf("%s: the rule was asked about %v", op, got)
		}
		return b
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(step("create", "POST", "", `{"name":"a"}`, "")), &rec)
	id = "/" + rec.ID
	step("get", "GET", id, "", "")
	step("list", "GET", "", "", "")
	step("update", "PUT", id, `{"name":"b"}`, "1")
	step("patch", "PATCH", id, `{"name":"c"}`, "2")
	if got := controlNamesOf(t, url+id); !slices.Equal(got, []string{"delete", "patch", "update"}) {
		t.Errorf("a live record offers the controls %v", got)
	}
	step("delete", "DELETE", id, "", "3")
	if got := controlNamesOf(t, url+id+"?include_deleted=true"); !slices.Equal(got, []string{"erase", "restore"}) {
		t.Errorf("a deleted record offers the controls %v", got)
	}
	step("restore", "POST", id+"/restore", "", "4")
	s.ops(t, "create", "update", "patch", "delete", "restore") // Event.Op of a handler

	// the op of a batch: the five writes
	for _, o := range []string{
		`{"resource":"journals","op":"create","body":{"name":"d"}}`,
		`{"resource":"journals","op":"update","id":"` + rec.ID + `","if_match":5,"body":{"name":"e"}}`,
		`{"resource":"journals","op":"patch","id":"` + rec.ID + `","if_match":6,"body":{"name":"f"}}`,
		`{"resource":"journals","op":"delete","id":"` + rec.ID + `","if_match":7}`,
		`{"resource":"journals","op":"restore","id":"` + rec.ID + `","if_match":8}`,
	} {
		if c, b := send(t, "POST", ts.URL+"/batch", `{"operations":[`+o+`]}`, ""); c != 200 {
			t.Errorf("the batch operation %s: %d %s", o, c, b)
		}
	}
}

// controlNamesOf is the sorted names of the controls of the hypermedia document at url.
func controlNamesOf(t *testing.T, url string) []string {
	t.Helper()
	c, b := send(t, "GET", url, "", "", "Accept", "application/vnd.z0+json")
	var d struct {
		Controls map[string]any `json:"_controls"`
	}
	if c != 200 || json.Unmarshal([]byte(b), &d) != nil {
		t.Fatalf("GET %s: %d %s", url, c, b)
	}
	var out []string
	for n := range d.Controls {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}
