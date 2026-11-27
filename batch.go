package z0

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Batch: POST /{plural}/batch makes up to maxBatch changes in one transaction,
// all of them or none. The body is
//
//	{"operations": [{"op": "create", "body": {...}},
//	                {"op": "update", "id": "...", "if_match": 3, "body": {...}},
//	                {"op": "patch",  "id": "...", "body": {...}},
//	                {"op": "delete", "id": "..."},
//	                {"op": "restore", "id": "..."}]}
//
// Each operation does what the request of the same name does, in order, so a
// later one sees the earlier ones; if_match is the version of the record. The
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
	body    Record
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
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(bad) > 0 {
		problemWith(w, http.StatusBadRequest, fmt.Sprintf("%d of the %d operations are not valid; nothing was done", len(bad), len(ops)),
			map[string]any{"errors": bad})
		return
	}
	by := stampOf(req)
	h.write(w, req, http.StatusOK, raw, func(tx Tx) (Record, bool, error) { return h.runBatch(tx, ops, by) })
}

// parseBatch checks the whole request before anything is written, so that every
// operation that is wrong is named at once. err is a fault of the request as a
// whole; bad lists the operations at fault.
func (h resourceHandler) parseBatch(raw Record) (ops []batchOp, bad []map[string]any, err error) {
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
		bad = append(bad, map[string]any{"index": i, "status": http.StatusBadRequest, "detail": fmt.Sprintf(format, args...)})
	}
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			fault(i, "an operation must be an object")
			ops = append(ops, batchOp{})
			continue
		}
		op, problem := h.parseOp(m)
		if problem != "" {
			fault(i, "%s", problem)
		}
		ops = append(ops, op)
	}
	return ops, bad, nil
}

// parseOp checks one operation; the second result is what is wrong with it, or "".
func (h resourceHandler) parseOp(m map[string]any) (batchOp, string) {
	for k := range m {
		if k != "op" && k != "id" && k != "if_match" && k != "body" {
			return batchOp{}, fmt.Sprintf("unknown member %q", k)
		}
	}
	name, _ := m["op"].(string)
	if !batchOps[name] {
		return batchOp{}, `op must be "create", "update", "patch", "delete" or "restore"`
	}
	op := batchOp{op: name}
	if _, has := m["id"]; has != (name != "create") {
		if name == "create" {
			return op, "a create has no id; the record gets one"
		}
		return op, name + " needs the id of the record"
	}
	if name != "create" {
		id, _ := m["id"].(string)
		if op.id = canonicalID(id); op.id == "" {
			return op, "id must be a UUID"
		}
	}
	if v, has := m["if_match"]; has {
		n, ok := v.(json.Number)
		version, err := n.Int64()
		if name == "create" || !ok || err != nil || version < 1 {
			return op, "if_match must be the version of the record, a whole number from 1, and a create has none"
		}
		op.ifMatch = version
	}
	body, hasBody := m["body"]
	if needsBody := name == "create" || name == "update" || name == "patch"; hasBody != needsBody {
		if needsBody {
			return op, name + " needs a body"
		}
		return op, name + " has no body"
	}
	if hasBody {
		rec, ok := body.(map[string]any)
		if !ok {
			return op, "body must be an object"
		}
		op.body = Record(rec)
		stripSystem(op.body)
		h.normalize(op.body)
		if name != "patch" { // a patch is checked after it is merged
			if err := h.check(op.body); err != nil {
				return op, err.Error()
			}
		}
	}
	return op, ""
}

// runBatch does the operations in order inside tx. It may run more than once,
// like any function given to Do.
func (h resourceHandler) runBatch(tx Tx, ops []batchOp, by Stamp) (Record, bool, error) {
	results := make([]any, 0, len(ops))
	for i, op := range ops {
		by := by
		by.At = by.At.Add(time.Duration(i) * time.Microsecond) // records made by one batch keep their order in a list
		var rec Record
		found, status := true, http.StatusOK
		var err error
		switch op.op {
		case "create":
			rec, err = opCreate(tx, h.r.Name, op.body, by)
			status = http.StatusCreated
		case "update":
			rec, found, err = opReplace(tx, h.r.Name, op.id, op.body, by, op.ifMatch)
		case "patch":
			rec, found, err = opPatch(tx, h.r.Name, op.id, op.body, h.check, by, op.ifMatch)
		case "delete":
			found, err = opDelete(tx, h.r.Name, op.id, by, op.ifMatch)
			status = http.StatusNoContent
		case "restore":
			rec, found, err = opRestore(tx, h.r.Name, op.id, by, op.ifMatch)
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
	return Record{"results": results}, true, nil
}

// batchSpec describes the batch path of r for OpenAPI.
func batchSpec(r Resource) obj {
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
		variant("update", obj{"id": id, "if_match": ifMatch, "body": ref}, "id", "body"),
		variant("patch", obj{"id": id, "if_match": ifMatch, "body": patchRef}, "id", "body"),
		variant("delete", obj{"id": id, "if_match": ifMatch}, "id"),
		variant("restore", obj{"id": id, "if_match": ifMatch}, "id"),
	}
	names := make([]string, 0, len(batchOps))
	for n := range batchOps {
		names = append(names, n)
	}
	sort.Strings(names)
	return obj{"post": obj{
		"operationId": "batch_" + r.Plural,
		"summary":     fmt.Sprintf("Make up to %d changes to %s, all or none", maxBatch, strings.ReplaceAll(r.Plural, "_", " ")),
		"requestBody": obj{"required": true, "content": obj{"application/json": obj{"schema": obj{
			"type": "object", "required": []string{"operations"}, "additionalProperties": false,
			"properties": obj{"operations": obj{"type": "array", "minItems": 1, "maxItems": maxBatch, "items": obj{"oneOf": ops}}},
		}}}},
		"responses": obj{
			"200": obj{"description": "every operation was done", "headers": obj{}, "content": obj{"application/json": obj{"schema": obj{
				"type": "object", "required": []string{"results"},
				"properties": obj{"results": obj{"type": "array", "items": obj{
					"type": "object", "required": []string{"op", "status"},
					"properties": obj{
						"op":     obj{"type": "string", "enum": names},
						"status": obj{"type": "integer", "description": "the status the same operation alone would answer with"},
						"record": ref,
					},
				}}},
			}}}},
			"400": problemResp("the request or an operation is not valid; errors lists the operations at fault, and nothing was done"),
			"404": problemResp("an operation names a record that is not there; nothing was done"),
			"409": problemResp("an operation clashes with a Unique field, or the records kept changing; nothing was done"),
			"412": problemResp("an operation's if_match is not the version of its record; nothing was done"),
		},
	}}
}
