// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

const someID = "00000000-0000-4000-8000-000000000000"

func TestOperationsTableIsConsistent(t *testing.T) {
	t.Parallel()
	for _, r := range []model.Resource{order, product, {Name: "thing", Plural: "things"}} {
		names, ids, routes := map[string]bool{}, map[string]bool{}, map[string]bool{}
		ops := operations(r)
		if len(ops) != 8 {
			t.Errorf("%s has %d operations, want 8", r.Name, len(ops))
		}
		for _, op := range ops {
			route := op.Method + " " + op.Path
			if names[op.Name] || ids[op.ID] || routes[route] {
				t.Errorf("%s: %s repeats a name, an operationId or a route", r.Name, op.Key(r))
			}
			names[op.Name], ids[op.ID], routes[route] = true, true, true
			if op.Key(r) != r.Name+"."+op.Name || op.Summary == "" || op.SuccessMsg == "" || op.Success < 200 || op.Success > 299 {
				t.Errorf("%s: an incomplete row: %+v", r.Name, op)
			}
			if op.Writes == (op.Method == http.MethodGet) {
				t.Errorf("%s: writes is %v for %s", op.Key(r), op.Writes, op.Method)
			}
			if op.Version && (op.On != model.OnRecord || !op.Writes) {
				t.Errorf("%s takes If-Match but is not a write on a record", op.Key(r))
			}
			if (op.On == model.OnRecord) != strings.Contains(op.Path, "{id}") {
				t.Errorf("%s: On is %v for the path %q", op.Key(r), op.On, op.Path)
			}
			if (op.Needs != model.StateAny) && op.On != model.OnRecord {
				t.Errorf("%s needs a state of a record but is on the collection", op.Key(r))
			}
			if (op.Result == model.ResultNone) != (op.Success == http.StatusNoContent) {
				t.Errorf("%s: result %v and success %d disagree", op.Key(r), op.Result, op.Success)
			}
		}
	}
}

// TestTheTableSaysWhatEachOperationNeeds pins the meaning of the states, which the
// controls of a hypermedia answer will be made from.
func TestTheTableSaysWhatEachOperationNeeds(t *testing.T) {
	t.Parallel()
	want := map[string]struct {
		needs      model.RecState
		version    bool
		idempotent bool
	}{
		"list": {model.StateAny, false, false}, "create": {model.StateAny, false, true}, "get": {model.StateLive, false, false},
		"update": {model.StateLive, true, true}, "patch": {model.StateLive, true, true}, "delete": {model.StateLive, true, true},
		"restore": {model.StateDeleted, true, true}, "erase": {model.StateDeleted, true, true},
	}
	for _, op := range operations(order) {
		w, ok := want[op.Name]
		if !ok {
			t.Errorf("an operation %s that the test does not know", op.Name)
			continue
		}
		if op.Needs != w.needs || op.Version != w.version || op.Idempotent != w.idempotent {
			t.Errorf("%s: needs %v, version %v, idempotent %v; want %v, %v, %v", op.Name, op.Needs, op.Version, op.Idempotent, w.needs, w.version, w.idempotent)
		}
	}
}

// TestTheHandlerServesTheTable: every row is a route that is there, and a method the
// table does not give for a path is refused by the router.
func TestTheHandlerServesTheTable(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	known := map[string]map[string]bool{} // path to the methods of the table
	for _, op := range operations(order) {
		path := strings.ReplaceAll("/orders"+op.Path, "{id}", someID)
		if known[path] == nil {
			known[path] = map[string]bool{}
		}
		known[path][op.Method] = true
		w := withType(h, op.Method, path, `{}`, "application/json")
		if w.Code == 405 || w.Code == 404 && strings.Contains(w.Body.String(), "no such path") {
			t.Errorf("%s %s is a row of the table and the router does not know it: %d %s", op.Method, path, w.Code, w.Body)
		}
	}
	for path, methods := range known {
		for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			if methods[m] {
				continue
			}
			w := withType(h, m, path, `{}`, "application/json")
			if w.Code != 405 {
				t.Errorf("%s %s is not in the table and answers %d, want 405", m, path, w.Code)
			}
			for have := range methods { // Allow says what the path does take
				if !strings.Contains(w.Header().Get("Allow"), have) {
					t.Errorf("%s %s: Allow %q lacks %s", m, path, w.Header().Get("Allow"), have)
				}
			}
		}
	}
}

// TestTheSpecIsTheTable: the document has exactly the operations of the table, with
// the headers and answers the row says.
func TestTheSpecIsTheTable(t *testing.T) {
	t.Parallel()
	for _, r := range []model.Resource{order, product} {
		raw, err := OpenAPI([]model.Resource{r})
		if err != nil {
			t.Fatal(err)
		}
		var spec struct {
			Paths map[string]map[string]json.RawMessage
		}
		unmarshal(t, raw, &spec)
		inSpec := 0
		for path, item := range spec.Paths {
			if path == "/" || path == "/batch" { // the entry and the batch of the service, not operations of a resource
				continue
			}
			for method := range item {
				if method != "parameters" {
					inSpec++
				}
			}
		}
		if inSpec != len(operations(r)) {
			t.Errorf("%s: %d operations in the spec, %d in the table", r.Name, inSpec, len(operations(r)))
		}
		for _, op := range operations(r) {
			raw := spec.Paths["/"+r.Plural+op.Path][strings.ToLower(op.Method)]
			if raw == nil {
				t.Errorf("%s is not in the spec", op.Key(r))
				continue
			}
			var o struct {
				OperationID string `json:"operationId"`
				Summary     string
				Parameters  []struct{ Name string }
				Responses   map[string]json.RawMessage
			}
			unmarshal(t, raw, &o)
			has := func(name string) bool {
				for _, p := range o.Parameters {
					if p.Name == name {
						return true
					}
				}
				return false
			}
			if o.OperationID != op.ID || o.Summary != op.Summary || has("If-Match") != op.Version || has("Idempotency-Key") != op.Idempotent {
				t.Errorf("%s: the spec says %s %q, If-Match %v, key %v", op.Key(r), o.OperationID, o.Summary, has("If-Match"), has("Idempotency-Key"))
			}
			if o.Responses[strconv.Itoa(op.Success)] == nil || o.Responses["default"] == nil {
				t.Errorf("%s has no answer for its success %d", op.Key(r), op.Success)
			}
			if (o.Responses["415"] != nil) != (op.Body != model.BodyNone) || (o.Responses["413"] != nil) != (op.Body != model.BodyNone) || (o.Responses["412"] != nil && !op.Version) ||
				(o.Responses["422"] != nil) != op.Idempotent {
				t.Errorf("%s: 415, 412 or 422 do not follow from its row", op.Key(r))
			}
			for _, oc := range op.Outcomes {
				applies := oc.When == model.Always || oc.When == model.IfUnique && len(r.UniqueIndexes()) > 0 || oc.When == model.IfNotUnique && len(r.UniqueIndexes()) == 0
				if applies && o.Responses[strconv.Itoa(oc.Status)] == nil {
					t.Errorf("%s: the outcome %d is not in the spec", op.Key(r), oc.Status)
				}
			}
		}
	}
}

// TestARowRunsByItsOpNotItsName: attach reads the row's Op, so what a row is called does not say what runs it.
func TestARowRunsByItsOpNotItsName(t *testing.T) {
	t.Parallel()
	for _, op := range []model.Op{model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore} {
		if attach(model.Operation{Name: "other", Op: op}).run == nil {
			t.Errorf("a row of op %s has no run", op)
		}
	}
	for _, op := range []model.Op{model.OpList, model.OpGet} {
		if attach(model.Operation{Name: "other", Op: op}).serve == nil {
			t.Errorf("a row of op %s has no serve", op)
		}
	}
}
