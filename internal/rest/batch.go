// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"

	"github.com/agentum-cloud/z0/internal/engine"
)

// Batch: POST /batch makes up to model.MaxBatch changes, to any resources, in one transaction,
// all of them or none. The body is
//
//	{"operations": [{"resource": "customers", "op": "create", "body": {...}},
//	                {"resource": "orders", "op": "update", "id": "...", "if_match": 3, "body": {...}},
//	                {"resource": "orders", "op": "patch",  "id": "...", "if_match": 3, "body": {...}},
//	                {"resource": "orders", "op": "delete", "id": "...", "if_match": 3},
//	                {"resource": "orders", "op": "restore", "id": "...", "if_match": 3}]}
//
// resource is the plural of the URL. Each operation does what the request of the same name does, in order, so a
// later one sees the earlier ones; if_match, needed by every operation but a create, is the version of the record. The
// answer is {"results": [{"op", "status", "record"}]}, one per operation. If any
// operation fails the whole batch is rolled back and the answer is one problem,
// whose status is that of the failed operation and whose errors member says which.
//
// An operation a module serves (WithOverride) runs as its route runs it, alone: its own scope, its own mark, its own citation, its handler's Do
// on the batch's transaction; its body and if_match are its handler's. Core's outbox moves (WithOutside) run outside that transaction, so a
// batch holds them only (a bulk requeue is a batch of retries), or none.
//
// ponytail: atomic only; there is no mode in which the good operations stand and
// the others fail. At most 100 operations.

// batchOp is one operation of a batch, after its checks.
type batchOp struct {
	r       model.Resource
	row     operation // what it does, and the status the same operation alone answers with
	id      string
	ifMatch int64
	body    model.Record
	cites   string // the id of the approval_request the operation cites, "" for none
	path    string // the path of the row's route, for the handler of an override item
}

// itemError is the error of the operation at index of a batch.
type itemError struct {
	index int
	err   error
}

func (e *itemError) Error() string { return fmt.Sprintf("operation %d: %v", e.index, e.err) }
func (e *itemError) Unwrap() error { return e.err }

// batchRows are the operations a batch may hold: every write of the table. What a batch operation needs (id, if_match, body),
// answers with and does is read from its row, the same row the route runs.
func batchRows(ops []operation) []operation {
	return slices.DeleteFunc(slices.Clone(ops), func(op operation) bool { return !op.Writes && op.Read == nil })
}

// batchNames are the names of batchRows.
func batchNames(ops []operation) []string {
	var names []string
	for _, op := range batchRows(ops) {
		names = append(names, op.Name)
	}
	return names
}

// batchHandler serves POST /batch: its resourceHandler has the store and no resource of its own,
// byPlural the resources an operation may name.
type batchHandler struct {
	resourceHandler
	byPlural map[string]resourceHandler
	outside  Outside // WithOutside: the runner of a batch of the overrides that write outside a SERIALIZABLE transaction
}

func (h batchHandler) batch(w http.ResponseWriter, req *http.Request) {
	if len(req.Header.Values(headerApproval)) > 0 { // a batch cites nothing as a whole: each operation names its own request, so a header here would silently bind none
		problem(w, http.StatusBadRequest, codeInvalidHeader, headerApproval+" on a batch is not read: name the request in the member approval_request of each operation")
		return
	}
	raw, ok := readObject(w, req, maxBody)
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
		msg := fmt.Sprintf("%d of the %d operations are not valid; nothing was done", len(faulty), len(ops))
		if len(bad) > engine.MaxFaults {
			msg += fmt.Sprintf("; the first %d are in errors", engine.MaxFaults)
		}
		problemWith(w, http.StatusBadRequest, codeInvalidBatch, msg, map[string]any{"errors": bad[:min(len(bad), engine.MaxFaults)]}) // like a record's
		return
	}
	dry, _ := raw["dry_run"].(bool) // parseBatch has checked the type
	keyed := strings.TrimSpace(req.Header.Get("Idempotency-Key")) != ""
	if dry && keyed {
		problem(w, http.StatusBadRequest, codeInvalidHeader, "a dry run keeps nothing; send it without Idempotency-Key")
		return
	}
	served, outside := 0, 0
	for i, op := range ops {
		if op.row.override != nil {
			served++
			ops[i].path = rootOf(h.base, req) + "/" + op.r.Plural + strings.ReplaceAll(op.row.Path, "{id}", op.id)
		}
		if op.row.outside {
			outside++
		}
	}
	switch {
	case served > 0 && keyed: // as the route of an override refuses one
		problem(w, http.StatusBadRequest, codeInvalidHeader, "Idempotency-Key is not offered for a batch that holds an operation a module serves: it is not replayed")
		return
	case outside > 0 && outside < len(ops):
		problem(w, http.StatusBadRequest, codeInvalidBatch, "the operations need two isolations: a move of an outbox row runs outside the transaction of the other writes, so a batch holds those moves only, or none")
		return
	case outside > 0:
		h.runOutside(w, req, ops, dry)
		return
	}
	by := model.StampOf(req.Context())
	rh := h.resourceHandler
	for _, op := range ops {
		rh.batched = append(rh.batched, op.r)
	}
	rh.write(w, req, batchOperation(nil), hideBatchSecrets(raw, ops), func(ctx context.Context, tx model.Tx) (model.Record, bool, error) {
		rec, ok, err := runBatch(ctx, tx, ops, by)
		if err != nil || !dry {
			return rec, ok, err
		}
		return nil, false, &dryRun{model.Record{"dry_run": true, "results": rec["results"]}} // the answer is made in the transaction; the error rolls it back
	})
}

// runOutside runs a batch whose operations are all overrides that write outside a SERIALIZABLE transaction (WithOutside: core's outbox
// moves) by the runner, all together: each item asked and judged, every citation bound, then the statements in one transaction of their own,
// all of them or none. The answer is a batch's: the results, or the problem of the item that failed, with its index.
// Law: OverridePaths.req_batch_all_or_none
func (h batchHandler) runOutside(w http.ResponseWriter, req *http.Request, ops []batchOp, dry bool) {
	if h.outside == nil {
		h.fail(w, req, errors.New("z0: no runner for the batch of outbox moves"))
		return
	}
	items := make([]OutsideItem, len(ops))
	for i, op := range ops {
		items[i] = OutsideItem{Row: op.row.ID, ID: op.id, Cites: op.cites}
	}
	failed, err := h.outside(req.Context(), items, dry)
	if err != nil {
		if failed >= 0 {
			err = &itemError{failed, err}
		}
		h.refuse(w, req, err)
		return
	}
	results := make([]any, len(ops))
	for i, op := range ops {
		results[i] = map[string]any{"op": op.row.Name, "status": http.StatusNoContent} // the answer of the route alone
	}
	rec := model.Record{"results": results}
	if dry {
		rec["dry_run"] = true
	}
	h.send(w, req, h.respond(req, http.StatusOK, rec), false)
}

// runOverride runs the item op of a batch, a row a module serves, as its route runs it (overridden: its own scope asked, its own mark, its own
// citation), its handler's Do on tx, the batch's own transaction (model.OpenTx), which the handler may use until it returns. The answer of
// the handler is the item's: a status of 400 or more is its error, with the problem the handler wrote; otherwise its status, and its body as
// the record. The mark of one item is in no other item's context.
// Law: OverridePaths.batch_as_alone
func runOverride(ctx context.Context, tx model.Tx, op batchOp) (map[string]any, error) {
	ictx, err := overridden(ctx, op.r, op.row, op.id, op.cites)
	if err != nil {
		return nil, err
	}
	open := model.NewOpenTx(tx)
	defer open.Close()
	var body io.Reader = http.NoBody
	if op.body != nil {
		b, err := json.Marshal(op.body)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(model.WithOpenTx(ictx, open), op.row.Method, op.path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if op.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if op.ifMatch > 0 {
		req.Header.Set("If-Match", etagOf(op.ifMatch, false))
	}
	req.SetPathValue("id", op.id)
	w := httptest.NewRecorder()
	op.row.override.ServeHTTP(w, req)
	var doc map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &doc) // an answer that is no JSON object is answered with no record
	if w.Code >= http.StatusBadRequest {
		a := &model.Answer{Status: w.Code, Members: map[string]any{}}
		a.Code, _ = doc["code"].(string)
		a.Detail, _ = doc["detail"].(string)
		for k, v := range doc {
			if k != "status" && k != "title" && k != "code" && k != "detail" && k != "errors" {
				a.Members[k] = v
			}
		}
		if a.Code == "" {
			a.Code, a.Detail = codeInternal, http.StatusText(w.Code)
		}
		return nil, a
	}
	res := map[string]any{"op": op.row.Name, "status": w.Code}
	if doc != nil {
		res["record"] = doc
	}
	return res, nil
}

// hideBatchSecrets is raw with the Secret values of every operation's body cut (hideSecrets); ops are the operations of
// raw["operations"], in order, parsed.
func hideBatchSecrets(raw model.Record, ops []batchOp) map[string]any {
	list, _ := raw["operations"].([]any) // parseBatch has checked the type
	shown := make([]any, len(list))
	for i, item := range list {
		shown[i] = item
		m, _ := item.(map[string]any)
		body, ok := m["body"].(map[string]any)
		if !ok {
			continue
		}
		cut := maps.Clone(m)
		cut["body"] = hideSecrets(ops[i].r, body)
		shown[i] = cut
	}
	out := maps.Clone(raw)
	out["operations"] = shown
	return out
}

// dryRun is the error that ends a dry run: it carries the answer and makes Store.Do roll the transaction back, as a refusal does.
type dryRun struct{ answer model.Record }

func (*dryRun) Error() string { return "z0: dry run, nothing kept" }

// parseBatch checks the whole request before anything is written, so that every
// operation that is wrong is named at once. err is a fault of the request as a
// whole; bad lists the operations at fault.
func (h batchHandler) parseBatch(raw model.Record) (ops []batchOp, bad []map[string]any, err error) {
	for k, v := range raw {
		if _, isBool := v.(bool); k == "dry_run" && !isBool {
			return nil, nil, errors.New("dry_run must be true or false")
		}
		if k != "operations" && k != "dry_run" {
			return nil, nil, fmt.Errorf("unknown member %q; a batch has only operations and dry_run", k)
		}
	}
	list, ok := raw["operations"].([]any)
	if !ok || len(list) == 0 || len(list) > model.MaxBatch {
		return nil, nil, fmt.Errorf("operations must be a list of 1 to %d operations", model.MaxBatch)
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
		op, problem, inv := h.parseOp(m)
		if problem != "" {
			fault(i, "%s", problem)
		}
		if _, has := m["if_match"]; !has && op.row.Name != "" && op.row.Version && op.row.override == nil { // the write names the version it changes (an override's If-Match is its handler's, as on its route)
			bad = append(bad, map[string]any{"index": i, "status": http.StatusPreconditionRequired, "code": codePreconditionNeeded, "detail": op.row.Name + " needs if_match, the version of the record"})
		}
		if inv != nil {
			if inv.Total > len(inv.Errs) { // the body had more faults than Prepare lists: say how many, first, so that the cut of the batch keeps it
				fault(i, "%s", inv.Msg)
			}
			for _, fe := range inv.Errs { // a fault of a field of the body is an item of its own
				bad = append(bad, map[string]any{"index": i, "status": http.StatusBadRequest, "code": fe.Code, "field": fe.Field, "detail": fe.Detail})
			}
		}
		ops = append(ops, op)
	}
	return ops, bad, nil
}

// parseOp checks one operation; the second result is what is wrong with it, or "",
// and the third the faults of the fields of its body.
func (h batchHandler) parseOp(m map[string]any) (batchOp, string, *engine.Invalid) {
	for k := range m {
		if k != "resource" && k != "op" && k != "id" && k != "if_match" && k != "body" && k != "approval_request" {
			return batchOp{}, fmt.Sprintf("unknown member %q", k), nil
		}
	}
	plural, _ := m["resource"].(string)
	rh, ok := h.byPlural[plural]
	r := rh.r
	if !ok {
		names := slices.Sorted(maps.Keys(h.byPlural))
		for i, n := range names {
			names[i] = strconv.Quote(n)
		}
		return batchOp{}, "resource must be " + strings.Join(names, ", ") + ", as the entry lists them", nil
	}
	name, _ := m["op"].(string)
	rows := batchRows(rh.ops)
	i := slices.IndexFunc(rows, func(op operation) bool { return op.Name == name })
	if i < 0 {
		names := batchNames(rh.ops)
		for i, n := range names {
			names[i] = strconv.Quote(n)
		}
		return batchOp{}, "op must be " + strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1], nil
	}
	row := rows[i]
	op := batchOp{r: r, row: row}
	onRecord := row.On == model.OnRecord
	if _, has := m["id"]; has != onRecord {
		if !onRecord {
			return op, "a " + name + " has no id; the record gets one", nil
		}
		return op, name + " needs the id of the record", nil
	}
	if onRecord {
		id, _ := m["id"].(string)
		if op.id = model.CanonicalID(id); op.id == "" {
			return op, "id must be a UUID", nil
		}
	}
	if v, has := m["if_match"]; has {
		n, ok := v.(json.Number)
		version, err := n.Int64()
		if !row.Version || !ok || err != nil || version < 1 {
			return op, "if_match must be the version of the record, a whole number from 1, and a create has none", nil
		}
		op.ifMatch = version
	}
	if v, has := m["approval_request"]; has {
		s, _ := v.(string)
		if op.cites = model.CanonicalID(s); op.cites == "" || !row.Writes {
			return op, "approval_request must be the id of an approval request, and only a write cites one", nil
		}
	}
	body, hasBody := m["body"]
	if row.override != nil { // the handler reads its own body, as on its route: any object, or none
		if hasBody {
			rec, ok := body.(map[string]any)
			if !ok {
				return op, "body must be an object", nil
			}
			op.body = model.Record(rec)
		}
		return op, "", nil
	}
	if needsBody := row.Body != model.BodyNone; hasBody != needsBody {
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
		if row.Read != nil { // its own run reads it
			return op, "", nil
		}
		if inv, ok := errors.AsType[*engine.Invalid](engine.PrepareBody(r, row.Body, op.body)); ok {
			return op, "", inv
		}
	}
	return op, "", nil
}

// runBatch does the operations in order inside tx. It may run more than once,
// like any function given to Do.
func runBatch(ctx context.Context, tx model.Tx, ops []batchOp, by model.Stamp) (model.Record, bool, error) {
	results := make([]any, 0, len(ops))
	ctx = engine.WithBudget(ctx) // the bound of inner writes is the request's, every operation together
	for i, op := range ops {
		if op.row.override != nil {
			result, err := runOverride(ctx, tx, op)
			if err != nil {
				return nil, false, &itemError{i, err}
			}
			results = append(results, result)
			continue
		}
		by := by
		by.At = by.At.Add(time.Duration(i) * time.Microsecond) // records made by one batch keep their order in a list
		// each operation names its own request, or none: the header of the batch cites nothing
		rec, found, err := op.row.run(model.Cite(ctx, op.cites), tx, op.r, op.id, op.body, by, op.ifMatch)
		if op.row.Result == model.ResultNone { // a delete answers with no record
			rec = nil
		}
		if err == nil && !found {
			err = model.ErrNotFound
		}
		if err != nil {
			return nil, false, &itemError{i, err}
		}
		result := map[string]any{"op": op.row.Name, "status": op.row.Success}
		if rec != nil {
			result["record"] = rec
		}
		results = append(results, result)
	}
	return model.Record{"results": results}, true, nil
}

// batchRequestBody is the request body of the batch for OpenAPI: one variant for each operation of each resource.
func batchRequestBody(rs []model.Resource) obj {
	id := obj{"type": "string", "format": "uuid"}
	ifMatch := obj{"type": "integer", "minimum": 1, "description": "the version of the record the operation expects; if it has changed the batch fails with 412"}
	var ops []obj
	for _, r := range rs {
		for _, row := range batchRows(operations(r)) {
			props, required := obj{"op": obj{"const": row.Name}, "resource": obj{"const": r.Plural}}, []string{"resource", "op"}
			if row.On == model.OnRecord {
				props["id"] = id
				required = append(required, "id")
			}
			if row.Version {
				props["if_match"] = ifMatch
				required = append(required, "if_match")
			}
			if row.Writes {
				props["approval_request"] = obj{"type": "string", "format": "uuid", "description": "the approval_request this operation is the one run of (the header Approval-Request of the same write)"}
			}
			switch row.Body {
			case model.BodyCreate:
				props["body"] = obj{"$ref": "#/components/schemas/" + r.Name + "_create"}
			case model.BodyRecord:
				props["body"] = obj{"$ref": "#/components/schemas/" + r.Name + "_replace"}
			case model.BodyPatch:
				props["body"] = obj{"$ref": "#/components/schemas/" + r.Name + "_patch"}
			case model.BodyMove:
				props["body"] = model.MoveSchema(r, *row.Move)
			case model.BodyRead:
				props["body"] = row.Read.Body
			}
			if row.Body != model.BodyNone {
				required = append(required, "body")
			}
			variant := obj{"type": "object", "properties": props, "required": required, "additionalProperties": false}
			if row.Effect == model.EffectHighImpact { // as on the operation's own path: the catalogue row is the one source
				variant["x-z0-high-impact"] = true
			}
			ops = append(ops, variant)
		}
	}
	return obj{"required": true, "content": obj{"application/json": obj{"schema": obj{
		"type": "object", "required": []string{"operations"}, "additionalProperties": false,
		"properties": obj{
			"operations": obj{"type": "array", "minItems": 1, "maxItems": model.MaxBatch, "items": obj{"oneOf": ops}},
			"dry_run":    obj{"type": "boolean", "default": false, "description": "run the whole batch, rules and hooks included, answer what it would answer and keep nothing; not with an Idempotency-Key"},
		},
	}}}}
}

// batchResult is the schema of what a batch answers with.
func batchResult(rs []model.Resource) obj {
	var names []string
	var records []obj
	for _, r := range rs {
		if r.Unstored { // no operation and no record schema
			continue
		}
		names = append(names, batchNames(operations(r))...)
		records = append(records, obj{"$ref": "#/components/schemas/" + r.Name})
		for _, q := range r.Reads { // a read-only op answers its own object, no record
			records = append(records, q.Answer)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	return obj{
		"type": "object", "required": []string{"results"},
		"properties": obj{"dry_run": obj{"type": "boolean", "description": "true when the request was a dry run: the results are what the batch would answer, and nothing was kept"}, "results": obj{"type": "array", "items": obj{
			"type": "object", "required": []string{"op", "status"},
			"properties": obj{
				"op":     obj{"type": "string", "enum": names},
				"status": obj{"type": "integer", "description": "the status the same operation alone would answer with"},
				"record": obj{"anyOf": records},
			},
		}}},
	}
}
