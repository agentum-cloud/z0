// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// The Errors of the catalogue are what the server answers: every code of a row is a problem code, and a probe per operation and code
// makes the server answer it, or shows the row names a code it never sends. Codes every request can meet (unauthorized,
// insufficient_scope, body_too_large, not_acceptable, invalid_host, invalid_origin, internal_error, no_such_path, method_not_allowed)
// and the field codes of invalid_record (action_refused ...) are not listed by any row.

func TestEveryCatalogueErrorIsAProblemCode(t *testing.T) {
	t.Parallel()
	rows := append(model.Catalogue(order), model.BatchOperation(newPbWorld(t).rs))
	rows = append(rows, model.Catalogue(model.Resource{Name: "job", Plural: "jobs", Actions: []model.Action{{Name: "go", Field: "s", To: "x"}}})...)
	for _, o := range rows {
		for _, c := range o.Errors {
			if !slices.Contains(problemCodes, c) {
				t.Errorf("%s lists %q, which is no problem code", o.Name, c)
			}
		}
	}
}

type pbWorld struct {
	t                          *testing.T
	fail, failRead             error
	refuse, deny, scope, table atomic.Bool
	ids                        map[string][]string
	rs                         []model.Resource
	serve                      func(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder
}

type pbStore struct {
	model.Store
	w *pbWorld
}

func (s pbStore) Do(ctx context.Context, f func(model.Tx) error) error {
	if s.w.fail != nil {
		return s.w.fail
	}
	return s.Store.Do(ctx, f)
}

func (s pbStore) View(ctx context.Context, f func(model.Tx) error) error {
	if s.w.failRead != nil {
		return s.w.failRead
	}
	return s.Store.View(ctx, f)
}

func newPbWorld(t *testing.T) *pbWorld {
	t.Helper()
	w := &pbWorld{t: t, ids: map[string][]string{}}
	rule := func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if w.deny.Load() && req.Op == model.OpDelete {
			return model.Deny(), nil
		}
		if w.table.Load() && req.Op == model.OpDelete {
			return model.Refuse("deals-access", "default", "undetermined", ""), nil
		}
		if w.scope.Load() && req.Op == model.OpDelete {
			return model.Verdict{}, &model.ScopeError{Scopes: []string{"admin"}}
		}
		return model.Allow(), nil
	}
	hook := func(context.Context, model.Request, map[string]any) error {
		if w.refuse.Load() {
			return &engine.HookRefusal{Msg: "no"}
		}
		return nil
	}
	rs := []model.Resource{
		{Name: "client", Plural: "clients", Judge: rule, Hook: hook, Fields: []model.Field{{Name: "name", Type: model.String, Unique: true, MaxLength: 50}}},
		{Name: "deal", Plural: "deals", Judge: rule, Hook: hook, Fields: []model.Field{
			{Name: "client_id", Type: model.Ref, Target: "client"},
			{Name: "status", Type: model.String, Enum: []string{"new", "paid", "closed"}, Default: "new", Strict: true},
			{Name: "note", Type: model.String, Optional: true}},
			Actions: []model.Action{{Name: "pay", Field: "status", To: "paid", From: []string{"new"}, Input: []string{"note"}}, // a move with a body, and one without
				{Name: "close", Field: "status", To: "closed", From: []string{"new"}}}},
		{Name: "tag", Plural: "tags", Judge: rule, Fields: []model.Field{{Name: "label", Type: model.String, MaxLength: 50}}}, // no Hook, no edge
	}
	w.rs = model.Link(rs)
	h, err := Handler(rs, pbStore{testdb.NewStore(t, rs...), w})
	if err != nil {
		t.Fatal(err)
	}
	w.serve = func(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		return call(h, method, path, body, hdr)
	}
	for i := 0; i < 4; i++ { // 0 and 1 are live; 2 and 3 are deleted at once, for the restores
		w.make("client", fmt.Sprintf(`{"name":"r%d"}`, i))
		w.make("deal", fmt.Sprintf(`{"client_id":%q,"note":"r%d"}`, w.ids["client"][0], i))
		w.make("tag", fmt.Sprintf(`{"label":"r%d"}`, i))
	}
	del := func(path string) {
		if r := w.setup("DELETE", path, "", map[string]string{"If-Match": `"1"`}); r.Code/100 != 2 {
			t.Fatalf("setup %s: %d %s", path, r.Code, r.Body)
		}
	}
	for i := 2; i < 4; i++ {
		del("/deals/" + w.ids["deal"][i])
		del("/tags/" + w.ids["tag"][i])
	}
	for i := 4; i < 6; i++ { // two clients no deal names, deleted, for the restores of a client
		del("/clients/" + w.make("client", fmt.Sprintf(`{"name":"r%d"}`, i)))
	}
	return w
}

// setup is serve for a write that only prepares a probe (not the answer the probe is about): a write that lost its retries to load (409
// "contention", 503 "timeout") rolled back whole, so it is sent again, for a minute. A 503 "outcome_unknown" (the write may have happened)
// or any other answer is returned as it is.
func (w *pbWorld) setup(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	r := w.serve(method, path, body, hdr)
	for end := time.Now().Add(time.Minute); lostRetries(r) && time.Now().Before(end); {
		r = w.serve(method, path, body, hdr)
	}
	return r
}

// lostRetries is the answer of a write that rolled back whole by the code of its problem.
func lostRetries(r *httptest.ResponseRecorder) bool {
	var p struct{ Code string }
	_ = json.Unmarshal(r.Body.Bytes(), &p)
	return r.Code == 503 && p.Code == "timeout" || r.Code == 409 && p.Code == "contention"
}

func (w *pbWorld) make(res, body string) string {
	r := w.setup("POST", "/"+res+"s", body, nil)
	var rec map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &rec); err != nil || r.Code != 201 {
		w.t.Fatalf("setup %s: %d %s", res, r.Code, r.Body)
	}
	id := rec["id"].(string)
	w.ids[res] = append(w.ids[res], id)
	return id
}

// answered is the code of a problem and the codes of its errors.
func answered(r *httptest.ResponseRecorder) []string {
	var p struct {
		Code   string
		Errors []struct{ Code string }
	}
	_ = json.Unmarshal(r.Body.Bytes(), &p)
	out := []string{p.Code}
	for _, e := range p.Errors {
		out = append(out, e.Code)
	}
	return out
}

type pbReq struct {
	method, path, body, id string
	hdr                    map[string]string
}

func (w *pbWorld) run(q pbReq) *httptest.ResponseRecorder {
	return w.serve(q.method, q.path, q.body, q.hdr)
}

// good is a request of the row that succeeds: v 0 or 1 picks the record (the deleted ones, 2 and 3 of a deal, 2 and 3 of a client from the
// extra two, for a restore).
func (w *pbWorld) good(res string, row model.Operation, v int) pbReq {
	if row.Needs == model.StateDeleted {
		v += 2
	}
	id := w.ids[res][v]
	if row.Needs == model.StateDeleted && res == "client" {
		id = w.ids["client"][v+2]
	}
	q := pbReq{method: row.Method, path: "/" + res + "s" + strings.ReplaceAll(row.Path, "{id}", id), id: id, hdr: map[string]string{}}
	body := func(tag string) string {
		if res == "client" {
			return fmt.Sprintf(`{"name":"%s%d"}`, tag, v)
		}
		if res == "tag" {
			return fmt.Sprintf(`{"label":"%s%d"}`, tag, v)
		}
		return fmt.Sprintf(`{"client_id":%q,"note":"%s%d"}`, w.ids["client"][0], tag, v)
	}
	switch row.Body {
	case model.BodyCreate:
		q.body = body("n")
	case model.BodyRecord:
		q.body = body("u")
	case model.BodyPatch:
		q.body = body("p")
	case model.BodyAction:
		q.body = `{"note":"m"}`
	}
	if row.Version {
		q.hdr["If-Match"] = `"1"`
		if row.Needs == model.StateDeleted {
			q.hdr["If-Match"] = `"2"` // a delete bumps the version
		}
	}
	return q
}

// probe makes the server answer code for the row of res, nil when no request of the row can.
func (w *pbWorld) probe(res string, row model.Operation, code string) *httptest.ResponseRecorder {
	q := w.good(res, row, 0)
	switch code {
	case "invalid_body":
		q.body = `[1]`
	case "unsupported_media":
		q.hdr["Content-Type"] = "text/plain"
	case "precondition_required":
		delete(q.hdr, "If-Match")
	case "precondition_failed":
		q.hdr["If-Match"] = `"99"`
	case "invalid_header":
		if row.Version {
			q.hdr["If-Match"] = "garbage"
		} else {
			q.hdr["Idempotency-Key"] = "a b"
		}
	case "key_reused":
		q = w.good(res, row, 1) // the first record of a client is named by a deal, so a delete of it answers 409 and keeps no key
		q.hdr["Idempotency-Key"] = "k1"
		if first := w.run(q); first.Code >= 300 {
			w.t.Fatalf("%s %s: the first request answered %d %s", res, row.Name, first.Code, first.Body)
		}
		q = w.good(res, row, 0)
		q.hdr["Idempotency-Key"] = "k1"
	case "contention":
		w.fail = model.ErrContention
	case "outcome_unknown":
		w.fail = model.ErrOutcomeUnknown
	case "timeout":
		if row.Method == "GET" {
			w.failRead = model.ErrTimeout
		} else { // a write whose first try outlasted the budget
			w.fail = fmt.Errorf("%w: %w", model.ErrTimeout, model.ErrContention)
		}
	case "too_many_parameters":
		w.failRead = &model.TooManyParameters{N: model.MaxParameters + 1}
	case "database_refused":
		w.fail = &model.DatabaseRefusal{Msg: "no"}
	case "hook_refused":
		w.refuse.Store(true)
	case "not_found":
		q.path = strings.Replace(q.path, q.id, someID, 1)
	case "invalid_query":
		q.path += map[string]string{"list": "?limit=zzz", "get": "?expand=zzz"}[row.Name]
	case "referenced":
		if row.Name == "erase" { // a deleted client that a deleted deal still names
			c := w.make("client", `{"name":"named"}`)
			d := w.make("deal", fmt.Sprintf(`{"client_id":%q,"note":"x"}`, c))
			w.serve("DELETE", "/deals/"+d, "", map[string]string{"If-Match": `"1"`})
			w.serve("DELETE", "/clients/"+c, "", map[string]string{"If-Match": `"1"`})
			q.path, q.id = "/clients/"+c+"/erase", c
			break
		}
		q.path = "/clients/" + w.ids["client"][0]
	case "invalid_record":
		if row.Action != nil && row.Body == model.BodyNone { // the second step from the same state
			q.hdr["If-Match"] = w.run(q).Header().Get("ETag")
		} else {
			q.body = `{"bogus":1}`
		}
	case "unknown_reference":
		q.body = fmt.Sprintf(`{"client_id":%q,"note":"x"}`, someID)
	case "unique_conflict":
		if res == "deal" { // a client-chosen id that is taken
			q.body = fmt.Sprintf(`{"id":%q,"client_id":%q,"note":"x"}`, w.ids["deal"][0], w.ids["client"][0])
			break
		}
		if res == "tag" {
			q.body = fmt.Sprintf(`{"id":%q,"label":"x"}`, w.ids["tag"][0])
			break
		}
		q.body = `{"name":"r1"}`
		if row.Needs == model.StateDeleted {
			w.make("client", `{"name":"r4"}`)
		}
		if row.Name == "update" || row.Name == "patch" {
			q.path = "/clients/" + w.ids["client"][0]
		}
	default:
		w.t.Fatalf("no probe for %q", code)
	}
	return w.run(q)
}

func TestTheServerAnswersTheCodesOfARowAndOnlyThose(t *testing.T) {
	t.Parallel()
	candidates := []string{"invalid_body", "unsupported_media", "precondition_required", "precondition_failed", "invalid_header", "key_reused", "contention",
		"outcome_unknown", "timeout", "too_many_parameters", "database_refused", "hook_refused", "not_found", "invalid_query", "referenced", "invalid_record", "unknown_reference", "unique_conflict"}
	for _, res := range []string{"client", "deal", "tag"} {
		for _, row := range model.Catalogue(newPbWorld(t).resource(res)) {
			for _, code := range candidates {
				listed := slices.Contains(row.Errors, code)
				if !possible(res, row, code) {
					if listed {
						t.Errorf("%s.%s lists %s, and no request of it can make the server answer it", res, row.Name, code)
					}
					continue
				}
				// one subtest, so one database, for each probe: its pool and its database go when the subtest ends (some 500 of them
				// kept to the end of one test overrun the connections of the server)
				t.Run(res+"."+row.Name+"."+code, func(t *testing.T) {
					r := newPbWorld(t).probe(res, row, code)
					if r == nil {
						if listed {
							t.Errorf("%s.%s lists %s, and no request of it can make the server answer it", res, row.Name, code)
						}
						return
					}
					if got := slices.Contains(answered(r), code); got != listed {
						t.Errorf("%s.%s: the probe for %s answered %d %v, the row lists %v", res, row.Name, code, r.Code, answered(r), row.Errors)
					}
				})
			}
		}
	}
}

// possible says whether the row has the part a probe needs (a body, a version, an edge ...).
func possible(res string, row model.Operation, code string) bool {
	switch code {
	case "invalid_body", "unsupported_media":
		return row.Body != model.BodyNone
	case "precondition_required", "precondition_failed":
		return row.Version
	case "invalid_header":
		return row.Version || row.Idempotent
	case "key_reused":
		return row.Idempotent
	case "contention", "outcome_unknown", "database_refused":
		return row.Writes
	case "timeout":
		return row.Method == "GET" || row.Writes
	case "too_many_parameters":
		return row.Method == "GET"
	case "hook_refused":
		return row.Hooked
	case "not_found":
		return row.On == model.OnRecord
	case "invalid_query":
		return row.Name == "list" || row.Name == "get"
	case "referenced":
		return (row.Name == "delete" || row.Name == "erase") && res == "client"
	case "invalid_record":
		return row.Body != model.BodyNone || row.Action != nil
	case "unknown_reference":
		return res == "deal" && (row.Body == model.BodyCreate || row.Body == model.BodyRecord || row.Body == model.BodyPatch)
	case "unique_conflict":
		return row.Name == "create" || res == "client" && slices.Contains([]string{"update", "patch", "restore"}, row.Name)
	}
	return false
}

func (w *pbWorld) resource(name string) model.Resource {
	return w.rs[slices.IndexFunc(w.rs, func(r model.Resource) bool { return r.Name == name })]
}

// The batch lists the union of the codes of its operations, and each is answered by a probe of POST /batch.
func TestTheServerAnswersTheCodesOfTheBatchAndOnlyThose(t *testing.T) {
	t.Parallel()
	op := func(s string) string { return `{"operations":[` + s + `]}` }
	del := func(w *pbWorld, res, id, rest string) string {
		return op(`{"resource":"` + res + `","op":"delete","id":"` + id + `"` + rest + `}`)
	}
	create := func(res, body string) string {
		return op(`{"resource":"` + res + `","op":"create","body":` + body + `}`)
	}
	type probe func(w *pbWorld) (string, map[string]string)
	probes := map[string]probe{
		"invalid_batch": func(w *pbWorld) (string, map[string]string) { return `{"operations":[]}`, nil },
		"invalid_body":  func(w *pbWorld) (string, map[string]string) { return `[1]`, nil },
		"unsupported_media": func(w *pbWorld) (string, map[string]string) {
			return op(``), map[string]string{"Content-Type": "text/plain"}
		},
		"invalid_header": func(w *pbWorld) (string, map[string]string) {
			return create("clients", `{"name":"i"}`), map[string]string{"Idempotency-Key": "a b"}
		},
		"invalid_operation": func(w *pbWorld) (string, map[string]string) { return create("nothing", `{}`), nil },
		"invalid_record": func(w *pbWorld) (string, map[string]string) {
			return create("deals", `{"client_id":"`+w.ids["client"][0]+`","status":"paid"}`), nil // a Strict field starts at its Default
		},
		"unique_conflict": func(w *pbWorld) (string, map[string]string) { return create("clients", `{"name":"r1"}`), nil },
		"not_found":       func(w *pbWorld) (string, map[string]string) { return del(w, "deals", someID, `,"if_match":1`), nil },
		"precondition_failed": func(w *pbWorld) (string, map[string]string) {
			return del(w, "deals", w.ids["deal"][0], `,"if_match":99`), nil
		},
		"precondition_required": func(w *pbWorld) (string, map[string]string) { return del(w, "deals", w.ids["deal"][0], ``), nil },
		"referenced": func(w *pbWorld) (string, map[string]string) {
			return del(w, "clients", w.ids["client"][0], `,"if_match":1`), nil
		},
		"unknown_reference": func(w *pbWorld) (string, map[string]string) {
			return create("deals", `{"client_id":"`+someID+`"}`), nil
		},
		"hook_refused": func(w *pbWorld) (string, map[string]string) {
			w.refuse.Store(true)
			return create("clients", `{"name":"h"}`), nil
		},
		"forbidden": func(w *pbWorld) (string, map[string]string) {
			w.deny.Store(true)
			return del(w, "deals", w.ids["deal"][0], `,"if_match":1`), nil
		},
		"undetermined": func(w *pbWorld) (string, map[string]string) {
			w.table.Store(true)
			return del(w, "deals", w.ids["deal"][0], `,"if_match":1`), nil
		},
		"contention": func(w *pbWorld) (string, map[string]string) {
			w.fail = model.ErrContention
			return create("clients", `{"name":"c"}`), nil
		},
		"timeout": func(w *pbWorld) (string, map[string]string) {
			w.fail = fmt.Errorf("%w: %w", model.ErrTimeout, model.ErrContention)
			return create("clients", `{"name":"c"}`), nil
		},
		"outcome_unknown": func(w *pbWorld) (string, map[string]string) {
			w.fail = model.ErrOutcomeUnknown
			return create("clients", `{"name":"c"}`), nil
		},
		"database_refused": func(w *pbWorld) (string, map[string]string) {
			w.fail = &model.DatabaseRefusal{Msg: "no"}
			return create("clients", `{"name":"c"}`), nil
		},
		"key_reused": func(w *pbWorld) (string, map[string]string) {
			h := map[string]string{"Idempotency-Key": "k1"}
			if first := w.serve("POST", "/batch", create("clients", `{"name":"k"}`), h); first.Code != 200 {
				w.t.Fatalf("the first batch answered %d %s", first.Code, first.Body)
			}
			return create("clients", `{"name":"k2"}`), h
		},
	}
	listed := model.BatchOperation(newPbWorld(t).rs).Errors
	for code, f := range probes {
		w := newPbWorld(t)
		body, hdr := f(w)
		r := w.serve("POST", "/batch", body, hdr)
		got := answered(r)
		if !slices.Contains(got, code) {
			t.Errorf("the probe for %s answered %d %s", code, r.Code, r.Body)
		}
		for _, c := range got {
			if c != model.CodeActionRefused && slices.Contains(problemCodes, c) && !slices.Contains(listed, c) { // the other codes are the field codes of an operation at fault, action_refused too (an answer's own code only of an outbox action, and this world has no outbox)
				t.Errorf("the probe for %s answered %q, which the batch does not list (%v)", code, c, listed)
			}
		}
	}
	for _, c := range listed {
		if _, ok := probes[c]; !ok && c != "approval_refused" { // this world has no approval_request: TestSecondUseRefused (root) answers it for two items of a batch
			t.Errorf("the batch lists %s, and no probe makes the server answer it", c)
		}
	}
}
