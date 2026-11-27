// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/agentum-cloud/z0/internal/model"

	"github.com/agentum-cloud/z0/internal/engine"
)

// Batch: POST /{plural}/batch makes up to maxBatch changes in one transaction,
// all of them or none. The body is
//
//	{"operations": [{"op": "create", "body": {...}},
//	                {"op": "update", "id": "...", "if_match": 3, "body": {...}},
//	                {"op": "patch",  "id": "...", "if_match": 3, "body": {...}},
//	                {"op": "delete", "id": "...", "if_match": 3},
//	                {"op": "restore", "id": "...", "if_match": 3}]}
//
// Each operation does what the request of the same name does, in order, so a
// later one sees the earlier ones; if_match, needed by every operation but a create, is the version of the record. The
// answer is {"results": [{"op", "status", "record"}]}, one per operation. If any
// operation fails the whole batch is rolled back and the answer is one problem,
// whose status is that of the failed operation and whose errors member says which.
//
// ponytail: atomic only; there is no mode in which the good operations stand and
// the others fail. One resource per batch. At most 100 operations.

const maxBatch = 100

// batchOp is one operation of a batch, after its checks.
type batchOp struct {
	op      string
	id      string
	ifMatch int64
	body    model.Record
}

// itemError is the error of the operation at index of a batch.
type itemError struct {
	index int
	err   error
}

func (e *itemError) Error() string { return fmt.Sprintf("operation %d: %v", e.index, e.err) }
func (e *itemError) Unwrap() error { return e.err }

var batchOps = map[string]bool{"create": true, "update": true, "patch": true, "delete": true, "restore": true}

func (h resourceHandler) batch(w http.ResponseWriter, req *http.Request) {
	raw, ok := readObject(w, req)
	if !ok {
		return
	}
	ops, bad, err := h.parseBatch(raw)
	if err != nil {
		problem(w, http.StatusBadRequest, codeInvalidBatch, err.Error())
		return
	}
	if len(bad) > 0 {
		faulty := map[any]bool{} // an operation with several faults is one operation
		for _, b := range bad {
			faulty[b["index"]] = true
		}
		problemWith(w, http.StatusBadRequest, codeInvalidBatch, fmt.Sprintf("%d of the %d operations are not valid; nothing was done", len(faulty), len(ops)),
			map[string]any{"errors": bad})
		return
	}
	by := model.StampOf(req)
	h.write(w, req, http.StatusOK, raw, func(tx model.Tx) (model.Record, bool, error) { return h.runBatch(tx, ops, by) })
}

// parseBatch checks the whole request before anything is written, so that every
// operation that is wrong is named at once. err is a fault of the request as a
// whole; bad lists the operations at fault.
func (h resourceHandler) parseBatch(raw model.Record) (ops []batchOp, bad []map[string]any, err error) {
	for k := range raw {
		if k != "operations" {
			return nil, nil, fmt.Errorf("unknown member %q; a batch has only operations", k)
		}
	}
	list, ok := raw["operations"].([]any)
	if !ok || len(list) == 0 || len(list) > maxBatch {
		return nil, nil, fmt.Errorf("operations must be a list of 1 to %d operations", maxBatch)
	}
	fault := func(i int, format string, args ...any) {
		bad = append(bad, map[string]any{"index": i, "status": http.StatusBadRequest, "code": codeInvalidOperation, "detail": fmt.Sprintf(format, args...)})
	}
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			fault(i, "an operation must be an object")
			ops = append(ops, batchOp{})
			continue
		}
		op, problem, fields := h.parseOp(m)
		if problem != "" {
			fault(i, "%s", problem)
		}
		if _, has := m["if_match"]; !has && op.op != "" && op.op != "create" { // the write names the version it changes
			bad = append(bad, map[string]any{"index": i, "status": http.StatusPreconditionRequired, "code": codePreconditionNeeded, "detail": op.op + " needs if_match, the version of the record"})
		}
		for _, fe := range fields { // a fault of a field of the body is an item of its own
			bad = append(bad, map[string]any{"index": i, "status": http.StatusBadRequest, "code": fe.code, "field": fe.field, "detail": fe.detail})
		}
		ops = append(ops, op)
	}
	return ops, bad, nil
}

// parseOp checks one operation; the second result is what is wrong with it, or "",
// and the third the faults of the fields of its body.
func (h resourceHandler) parseOp(m map[string]any) (batchOp, string, []fieldError) {
	for k := range m {
		if k != "op" && k != "id" && k != "if_match" && k != "body" {
			return batchOp{}, fmt.Sprintf("unknown member %q", k), nil
		}
	}
	name, _ := m["op"].(string)
	if !batchOps[name] {
		return batchOp{}, `op must be "create", "update", "patch", "delete" or "restore"`, nil
	}
	op := batchOp{op: name}
	if _, has := m["id"]; has != (name != "create") {
		if name == "create" {
			return op, "a create has no id; the record gets one", nil
		}
		return op, name + " needs the id of the record", nil
	}
	if name != "create" {
		id, _ := m["id"].(string)
		if op.id = model.CanonicalID(id); op.id == "" {
			return op, "id must be a UUID", nil
		}
	}
	if v, has := m["if_match"]; has {
		n, ok := v.(json.Number)
		version, err := n.Int64()
		if name == "create" || !ok || err != nil || version < 1 {
			return op, "if_match must be the version of the record, a whole number from 1, and a create has none", nil
		}
		op.ifMatch = version
	}
	body, hasBody := m["body"]
	if needsBody := name == "create" || name == "update" || name == "patch"; hasBody != needsBody {
		if needsBody {
			return op, name + " needs a body", nil
		}
		return op, name + " has no body", nil
	}
	if hasBody {
		rec, ok := body.(map[string]any)
		if !ok {
			return op, "body must be an object", nil
		}
		op.body = model.Record(rec)
		model.StripSystem(op.body)
		h.normalize(op.body)
		if name != "patch" { // a patch is checked after it is merged
			h.defaults(op.body)
			if inv, ok := errors.AsType[*invalid](h.check(op.body)); ok {
				return op, "", inv.errs
			}
		}
	}
	return op, "", nil
}

// runBatch does the operations in order inside tx. It may run more than once,
// like any function given to Do.
func (h resourceHandler) runBatch(tx model.Tx, ops []batchOp, by model.Stamp) (model.Record, bool, error) {
	results := make([]any, 0, len(ops))
	for i, op := range ops {
		by := by
		by.At = by.At.Add(time.Duration(i) * time.Microsecond) // records made by one batch keep their order in a list
		var rec model.Record
		found, status := true, http.StatusOK
		var err error
		switch op.op {
		case "create":
			rec, err = engine.OpCreate(tx, h.r.Name, op.body, by)
			status = http.StatusCreated
		case "update":
			rec, found, err = engine.OpReplace(tx, h.r.Name, op.id, op.body, by, op.ifMatch)
		case "patch":
			rec, found, err = engine.OpPatch(tx, h.r.Name, op.id, op.body, h.check, by, op.ifMatch)
		case "delete":
			_, found, err = engine.OpDelete(tx, h.r.Name, op.id, by, op.ifMatch)
			status = http.StatusNoContent
		case "restore":
			rec, found, err = engine.OpRestore(tx, h.r.Name, op.id, by, op.ifMatch)
		}
		if err == nil && !found {
			err = errMissing
		}
		if err != nil {
			return nil, false, &itemError{i, err}
		}
		result := map[string]any{"op": op.op, "status": status}
		if rec != nil {
			result["record"] = rec
		}
		results = append(results, result)
	}
	return model.Record{"results": results}, true, nil
}

// batchRequestBody is the request body of the batch of r for OpenAPI.
func batchRequestBody(r model.Resource) obj {
	ref := obj{"$ref": "#/components/schemas/" + r.Name}
	patchRef := obj{"$ref": "#/components/schemas/" + r.Name + "_patch"}
	id := obj{"type": "string", "format": "uuid"}
	ifMatch := obj{"type": "integer", "minimum": 1, "description": "the version of the record the operation expects; if it has changed the batch fails with 412"}
	variant := func(op string, properties obj, required ...string) obj {
		properties["op"] = obj{"const": op}
		return obj{"type": "object", "properties": properties, "required": append([]string{"op"}, required...), "additionalProperties": false}
	}
	ops := []obj{
		variant("create", obj{"body": ref}, "body"),
		variant("update", obj{"id": id, "if_match": ifMatch, "body": ref}, "id", "if_match", "body"),
		variant("patch", obj{"id": id, "if_match": ifMatch, "body": patchRef}, "id", "if_match", "body"),
		variant("delete", obj{"id": id, "if_match": ifMatch}, "id", "if_match"),
		variant("restore", obj{"id": id, "if_match": ifMatch}, "id", "if_match"),
	}
	return obj{"required": true, "content": obj{"application/json": obj{"schema": obj{
		"type": "object", "required": []string{"operations"}, "additionalProperties": false,
		"properties": obj{"operations": obj{"type": "array", "minItems": 1, "maxItems": maxBatch, "items": obj{"oneOf": ops}}},
	}}}}
}

// batchResult is the schema of what a batch answers with.
func batchResult(ref obj) obj {
	names := make([]string, 0, len(batchOps))
	for n := range batchOps {
		names = append(names, n)
	}
	sort.Strings(names)
	return obj{
		"type": "object", "required": []string{"results"},
		"properties": obj{"results": obj{"type": "array", "items": obj{
			"type": "object", "required": []string{"op", "status"},
			"properties": obj{
				"op":     obj{"type": "string", "enum": names},
				"status": obj{"type": "integer", "description": "the status the same operation alone would answer with"},
				"record": ref,
			},
		}}},
	}
}
