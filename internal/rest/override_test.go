// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

func overrideJob() model.Resource {
	return model.Resource{Name: "job", Plural: "jobs", Actions: []model.Action{{Name: "go", Field: "state", To: "done", From: []string{"new"}, Served: &model.Served{}}},
		Fields: []model.Field{{Name: "s", Type: model.String, MaxLength: 5, Optional: true}, {Name: "state", Type: model.String, Enum: []string{"new", "done"}, Default: "new", Strict: true}}}
}

// goRow is the row of the action go of the job: its operationId and its scope.
func goRow(t *testing.T, r model.Resource) operation {
	t.Helper()
	for _, op := range operations(r) {
		if op.Name == "go" {
			return op
		}
	}
	t.Fatal("the job has no row go")
	return operation{}
}

// TestAnOverride: a row served by a module's handler (WithOverride) is held to the scope of the row, takes no Idempotency-Key and no
// Approval-Request, needs an actor, and runs h with the check of the token off; the OpenAPI document describes it by the module's operation.
func TestAnOverride(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	row := goRow(t, r)
	var called int
	var checked, covered bool
	var pending *model.Pending
	serve := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		called++
		_, checked = model.ActorFrom(req.Context()).CheckedScopes()
		id, via, ok := model.Covered(req.Context())
		covered = ok && id == model.ActorFrom(req.Context()).ID && via == model.ActorFrom(req.Context()).Via
		pending = model.PendingFrom(req.Context())
		if model.CitationFrom(req.Context()) != "" { // the raw citation binds nothing: only the first Do takes the Pending
			w.WriteHeader(http.StatusTeapot)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	doc := map[string]any{"summary": "the module's own", "operationId": "ignored", "responses": map[string]any{"202": map[string]any{"description": "taken"}}}
	h, err := Handler([]model.Resource{r}, testdb.NewStore(t, r), WithOverride(row.ID, serve, doc))
	if err != nil {
		t.Fatal(err)
	}
	as := func(a model.Actor) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.ServeHTTP(w, req.WithContext(model.WithActor(req.Context(), a)))
		})
	}
	const path = "/jobs/00000000-0000-4000-8000-000000000001/go"
	token := func(scopes ...string) model.Actor {
		return model.Actor{ID: "a1", Token: &model.Token{Scopes: scopes, Check: true}}
	}
	for name, c := range map[string]struct {
		actor  model.Actor
		hdr    map[string]string
		want   int
		called int
		code   string
	}{
		"no scope of the row":          {token("jobs:read"), nil, 403, 0, "insufficient_scope"},
		"the scope held":               {token(row.Scope), nil, 202, 1, ""},
		"an Idempotency-Key":           {token(row.Scope), map[string]string{"Idempotency-Key": "k"}, 400, 0, "invalid_header"},
		"an Approval-Request":          {token(row.Scope), map[string]string{"Approval-Request": "00000000-0000-4000-8000-000000000002"}, 202, 1, ""},
		"a token that is not checked":  {model.Actor{ID: "a1"}, nil, 202, 1, ""},
		"no actor id":                  {model.Actor{}, nil, 403, 0, ""},
		"a visitor":                    {model.Actor{Anonymous: true}, nil, 401, 0, ""},
		"a scope of another row only":  {token("jobs:update", "jobs:delete"), nil, 403, 0, "insufficient_scope"},
		"the scope and the check held": {token(row.Scope, "jobs:read"), nil, 202, 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			called, checked, covered, pending = 0, true, false, nil
			w := call(as(c.actor), "POST", path, "", c.hdr)
			if w.Code != c.want || called != c.called {
				t.Fatalf("%d %s (h called %d times), want %d (%d times)", w.Code, w.Body, called, c.want, c.called)
			}
			// The citation reaches the first Do as the row's own, for its record
			if cited := c.hdr["Approval-Request"]; c.called > 0 && (cited != "") != (pending != nil) ||
				pending != nil && (pending.ID != cited || pending.Op.ID != row.ID || pending.Record != "00000000-0000-4000-8000-000000000001" || pending.Resource != "job") {
				t.Errorf("h got the citation %+v for the header %q", pending, cited)
			}
			if c.code != "" && !strings.Contains(w.Body.String(), `"`+c.code+`"`) {
				t.Errorf("the answer is %s, want the code %s", w.Body, c.code)
			}
			if c.called > 0 && checked {
				t.Error("h got an actor whose token is still checked against the names of the schema")
			}
			if c.called > 0 && !covered { // the mark of an override, on the checked and the unchecked path alike
				t.Error("h got no mark of the request's actor and Via: its Do would stay checked")
			}
		})
	}

	// a module's override runs on its route and on MCP, never in a batch: its handler may commit a refusal of its own, which the
	// batch would roll back. Every item of it is refused 400, the handler not called, whatever else the batch holds.
	t.Run("a batch refuses the action", func(t *testing.T) {
		const item = `{"resource":"jobs","op":"go","id":"00000000-0000-4000-8000-000000000001"}`
		for name, body := range map[string]string{
			"alone":                 `{"operations":[` + item + `]}`,
			"cited":                 `{"operations":[` + strings.Replace(item, `"}`, `","approval_request":"00000000-0000-4000-8000-000000000002"}`, 1) + `]}`,
			"after a plain item":    `{"operations":[{"resource":"jobs","op":"create","body":{"s":"x"}},` + item + `]}`,
			"in a dry run":          `{"operations":[` + item + `],"dry_run":true}`,
			"with a body and match": `{"operations":[` + strings.Replace(item, `"}`, `","if_match":1,"body":{"x":1}}`, 1) + `]}`,
		} {
			called = 0
			w := call(as(token(row.Scope, "jobs:create")), "POST", "/batch", body, nil)
			if w.Code != 400 || called != 0 || !strings.Contains(w.Body.String(), "invalid_batch") || !strings.Contains(w.Body.String(), "served by a module") {
				t.Errorf("%s: %d %s (h called %d times), want 400 invalid_batch and no call", name, w.Code, w.Body, called)
			}
		}
	})

	// OverridePaths.mcp_as_rest: the document offers the control of the row on the row's scope for the token alone, never to a
	// visitor; the rows of the table are not asked of it.
	t.Run("the control is offered on the row's scope alone", func(t *testing.T) {
		var rec model.Record
		unmarshal(t, call(as(model.Actor{ID: "a1"}), "POST", "/jobs", `{"s":"a"}`, nil).Body.Bytes(), &rec)
		for name, c := range map[string]struct {
			actor model.Actor
			want  bool
		}{
			"the scope held":     {token(row.Scope, "jobs:read"), true},
			"a token without it": {token("jobs:read", "jobs:update"), false},
			"an unchecked token": {model.Actor{ID: "a1"}, true},
			"a visitor":          {model.Actor{Anonymous: true}, false},
		} {
			w := call(as(c.actor), "GET", "/jobs/"+rec["id"].(string), "", map[string]string{"Accept": mediaHyper})
			var doc struct {
				Controls map[string]any `json:"_controls"`
			}
			unmarshal(t, w.Body.Bytes(), &doc)
			if _, has := doc.Controls["go"]; w.Code != 200 || has != c.want {
				t.Errorf("%s: %d, the control go offered %v, want %v: %s", name, w.Code, has, c.want, w.Body)
			}
		}
	})

	t.Run("the OpenAPI document", func(t *testing.T) {
		b, err := OpenAPI([]model.Resource{r}, WithOverride(row.ID, serve, doc))
		if err != nil {
			t.Fatal(err)
		}
		var spec struct {
			Paths map[string]map[string]json.RawMessage `json:"paths"` // a path item holds the parameters array beside its operations
		}
		unmarshal(t, b, &spec)
		var got struct {
			Summary     string `json:"summary"`
			OperationID string `json:"operationId"`
		}
		unmarshal(t, spec.Paths["/jobs/{id}/go"]["post"], &got)
		if got.Summary != "the module's own" || got.OperationID != row.ID {
			t.Errorf("the operation is %+v, want the module's summary under the row's operationId %q", got, row.ID)
		}
		if doc["operationId"] != "ignored" {
			t.Error("OpenAPI changed the document the module gave")
		}
	})
}

// Core asks the rows a marked action (model.Served.AsksRows) before the module's handler runs: a yes reaches the handler, once, and its answer is the
// answer; a no is 403, and a record that is not there or that the caller may not read is 404, both with no call of it.
// Law: OverridePaths.hidden_is_refused
func TestAMarkedRowIsAskedBeforeItsHandler(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	r.Actions[0].Served.AsksRows = true
	r.Judge = func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if req.Actor == "refused" && req.Action == "go" || req.Actor == "blind" && req.Op != model.OpCreate {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	called := 0
	h, err := Handler([]model.Resource{r}, testdb.NewStore(t, r), WithOverride("go_job", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called++
		w.WriteHeader(http.StatusAccepted)
	}), nil))
	if err != nil {
		t.Fatal(err)
	}
	as := func(who, method, path, body string) *httptest.ResponseRecorder {
		return call(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.ServeHTTP(w, req.WithContext(model.WithActor(req.Context(), model.Actor{ID: who})))
		}), method, path, body, nil)
	}
	var rec model.Record
	unmarshal(t, as("ann", "POST", "/jobs", `{"s":"a"}`).Body.Bytes(), &rec)
	id := rec["id"].(string)
	for _, c := range []struct {
		who, id      string
		code, called int
	}{{"ann", id, 202, 1}, {"refused", id, 403, 0}, {"blind", id, 404, 0}, {"ann", "00000000-0000-4000-8000-000000000001", 404, 0}} {
		called = 0
		if w := as(c.who, "POST", "/jobs/"+c.id+"/go", ""); w.Code != c.code || called != c.called {
			t.Errorf("%s on %s: %d %s (the handler ran %d times), want %d (%d times)", c.who, c.id, w.Code, w.Body, called, c.code, c.called)
		}
	}
}

// A handler and the mark of its row (model.Action.Served) come together: with one and not the other the control and the catalogue would say that the
// route takes a key, or that the engine's action takes none.
func TestAnOverrideIsAnActionMarkedServed(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	serve := WithOverride("go_job", http.NotFoundHandler(), nil)
	if _, err := Handler([]model.Resource{r}, testdb.NewStore(t, r)); err == nil {
		t.Error("an action that a route serves was mounted with no route")
	}
	if _, err := Handler([]model.Resource{r}, testdb.NewStore(t, r), serve); err != nil {
		t.Error(err)
	}
	r.Actions[0].Served = nil
	if _, err := Handler([]model.Resource{r}, testdb.NewStore(t, r), serve); err == nil {
		t.Error("a route was mounted on an action whose row says that the engine serves it")
	}
}

// What a control says of its row besides how it is sent: that a write takes no key (sent again, it is done again), never of a read, and the words of an
// action that has some.
func TestAControlSaysWhatItsRowSays(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	r.Actions = append(r.Actions, model.Action{Name: "seal", Comment: "The job is sealed."})
	r.Fields = append(r.Fields, model.Field{Name: "scan", Type: model.File, Optional: true, MaxSize: 9, Accept: []string{"application/pdf"}})
	r.Reads = []model.ReadOp{{Name: "weigh"}}
	said := map[string]string{}
	for _, op := range operations(r) {
		c := control(op, "/x")
		if v, has := c["idempotent"]; has {
			said[op.Name] += fmt.Sprintf("idempotent %v", v)
		}
		if v, has := c["description"]; has {
			said[op.Name] += fmt.Sprint(v)
		}
	}
	if want := map[string]string{"go": "idempotent false", "seal": "The job is sealed.", "upload_scan": "idempotent false"}; !maps.Equal(said, want) {
		t.Errorf("the controls say %v, want %v", said, want)
	}
}

// The OpenAPI operation of an action that a module serves has the headers of its row and its high impact beside what the module says: If-Match with its
// two refusals where a control carries it, and none of them for a step of a page, whose version no document gives.
func TestTheOperationOfAnOverrideSaysWhatItsRowSays(t *testing.T) {
	t.Parallel()
	for _, noControl := range []bool{false, true} {
		r := overrideJob()
		r.Actions[0].HighImpact, r.Actions[0].Served = true, &model.Served{NoControl: noControl}
		row := goRow(t, r)
		b, err := OpenAPI([]model.Resource{r}, WithOverride(row.ID, http.NotFoundHandler(), map[string]any{"responses": map[string]any{"202": map[string]any{"description": "taken"}}}))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Paths map[string]map[string]json.RawMessage
		}
		unmarshal(t, b, &doc)
		var op struct {
			High       bool `json:"x-z0-high-impact"`
			Parameters []struct{ Name string }
			Responses  map[string]any
		}
		unmarshal(t, doc.Paths["/jobs/{id}/go"]["post"], &op)
		header := slices.ContainsFunc(op.Parameters, func(p struct{ Name string }) bool { return p.Name == "If-Match" })
		if want := !noControl; !op.High || header != want || (op.Responses["412"] != nil) != want || (op.Responses["428"] != nil) != want || op.Responses["202"] == nil || row.Version != want || slices.Contains(row.Errors, model.CodePreconditionRequired) != want {
			t.Errorf("no control %v: the operation %+v and the row %+v", noControl, op, row.Operation)
		}
		if !slices.Contains(row.Errors, model.CodeInvalidHeader) { // of an Idempotency-Key
			t.Errorf("no control %v: the errors are %v", noControl, row.Errors)
		}
	}
}

// TestABatchOfOutsideMovesIsTheRunners: a batch of the rows WithOutside names goes to its runner whole, each item with its record and
// citation, and answers each item's 204; the runner's refusal of one item is the batch's answer (OverridePaths.req_batch_all_or_none).
func TestABatchOfOutsideMovesIsTheRunners(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	row := goRow(t, r)
	var got []OutsideItem
	var fail error
	run := func(_ context.Context, items []OutsideItem, _ bool) (int, error) {
		got = items
		if fail != nil {
			return 0, fail
		}
		return -1, nil
	}
	serve := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h, err := Handler([]model.Resource{r}, testdb.NewStore(t, r), WithOverride(row.ID, serve, nil), WithOutside(run, row.ID))
	if err != nil {
		t.Fatal(err)
	}
	a := model.Actor{ID: "a1", Token: &model.Token{Scopes: []string{row.Scope}, Check: true}}
	as := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.ServeHTTP(w, req.WithContext(model.WithActor(req.Context(), a)))
	})
	const id, cites = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	body := `{"operations":[{"resource":"jobs","op":"go","id":"` + id + `","approval_request":"` + cites + `","if_match":3}]}`
	w := call(as, "POST", "/batch", body, nil)
	if w.Code != 200 || len(got) != 1 || got[0] != (OutsideItem{Row: row.ID, ID: id, Cites: cites, IfMatch: 3}) || !strings.Contains(w.Body.String(), `"status":204`) {
		t.Fatalf("%d %s, the runner got %+v: want 200 and the one item", w.Code, w.Body, got)
	}
	fail = model.ErrApprovalRefused
	if w := call(as, "POST", "/batch", body, nil); w.Code != http.StatusConflict {
		t.Fatalf("a refusal of the runner answers %d %s, want 409", w.Code, w.Body)
	}
}

// IfMatch is the optional If-Match of an outbox move: none is 0, a version of z0's either form is that version, one z0 did
// not issue is -1, * is no condition (a read of a row that is not there answers 404), a header with no member (empty, or commas alone,
// on one line or two) is -1 too, a condition no row meets (RFC 9110 13.1.1), never 428, and a header that cannot be used is answered (400 for a
// list) and refused.
func TestIfMatchIsOptionalAndReadAsAWritesIs(t *testing.T) {
	t.Parallel()
	const none = "(none)"
	for _, c := range []struct {
		h    string
		want int64
		ok   bool
		code int
	}{{none, 0, true, 200}, {"", -1, true, 200}, {" ", -1, true, 200}, {" ,\t,", -1, true, 200}, {`"3"`, 3, true, 200}, {`"3.z0"`, 3, true, 200}, {`W/"3"`, -1, true, 200}, {`"x"`, -1, true, 200}, {"*", 0, true, 200}, {" * ", 0, true, 200}, {`"1", "2"`, 0, false, 400}, {`*, "2"`, 0, false, 400}} {
		req := httptest.NewRequest("POST", "/outbox_messages/x/retry", nil)
		if c.h != none {
			req.Header.Set("If-Match", c.h)
		}
		w := httptest.NewRecorder()
		got, ok := IfMatch(w, req)
		if got != c.want || ok != c.ok || w.Code != c.code {
			t.Errorf("If-Match %q: %d %v, answered %d; want %d %v %d", c.h, got, ok, w.Code, c.want, c.ok, c.code)
		}
	}
	req := httptest.NewRequest("POST", "/outbox_messages/x/retry", nil)
	req.Header["If-Match"] = []string{"", ""}
	if got, ok := IfMatch(httptest.NewRecorder(), req); got != -1 || !ok {
		t.Errorf("two empty If-Match lines: %d %v, want -1", got, ok)
	}
}

// The batch's node in the catalogue (Nodes) is the batch body of the document, made from the same overrides: a
// variant of every write, none for a module's override, and for an outside move one whose if_match is taken and never required.
func TestTheNodesHoldTheBatchBody(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	row := goRow(t, r)
	serve := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	run := func(context.Context, []OutsideItem, bool) (int, error) { return -1, nil }
	for name, c := range map[string]struct {
		opts     []Option
		variant  bool
		required bool // if_match is among the required members of the variant
	}{
		"no override":         {nil, true, true},
		"a module's override": {[]Option{WithOverride(row.ID, serve, nil)}, false, false},
		"an outside move":     {[]Option{WithOverride(row.ID, serve, nil), WithOutside(run, row.ID)}, true, false},
	} {
		nodes, err := Nodes(model.Link([]model.Resource{r}), c.opts...)
		if err != nil {
			t.Fatal(err)
		}
		var in struct {
			Properties struct {
				Operations struct {
					Items struct {
						OneOf []struct {
							Properties struct {
								Op struct {
									Const string `json:"const"`
								} `json:"op"`
								IfMatch json.RawMessage `json:"if_match"`
							} `json:"properties"`
							Required []string `json:"required"`
						} `json:"oneOf"`
					} `json:"items"`
				} `json:"operations"`
			} `json:"properties"`
		}
		if len(nodes["create_job"].Fields) != 2 || nodes["go_job"].Fields != nil { // the fields of the job, and none for a route that reads nothing
			t.Errorf("%s: the form of a create is %v and the one of go %v", name, nodes["create_job"].Fields, nodes["go_job"].Fields)
		}
		unmarshal(t, nodes["batch"].Input, &in)
		variant, required, takes := false, false, false
		for _, v := range in.Properties.Operations.Items.OneOf {
			if v.Properties.Op.Const == "go" {
				variant, required, takes = true, slices.Contains(v.Required, "if_match"), v.Properties.IfMatch != nil
			}
		}
		if variant != c.variant || required != c.required || variant && !takes {
			t.Errorf("%s: the batch node has the variant of go %v, its if_match required %v (taken %v), want %v and %v", name, variant, required, takes, c.variant, c.required)
		}
	}
}

// TestAnEmptyBodyOfAnyFramingPassesAnActionWithNoInput: no body, a body of unknown length that ends at once (chunked), and a body of
// length 0 are all "no body"; a chunked body that holds a member is still refused.
func TestAnEmptyBodyOfAnyFramingPassesAnActionWithNoInput(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	r.Actions[0].Served = nil // the engine serves it here
	h, err := Handler([]model.Resource{r}, testdb.NewStore(t, r))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		body string
		want int
	}{"a chunked empty body": {"", 200}, "a chunked body with a member": {`{"extra":1}`, 400}} {
		t.Run(name, func(t *testing.T) {
			var rec model.Record
			unmarshal(t, do(h, "POST", "/jobs", `{"s":"a"}`).Body.Bytes(), &rec)
			req := httptest.NewRequest("POST", "/jobs/"+rec["id"].(string)+"/go", io.NopCloser(strings.NewReader(c.body)))
			req.ContentLength = -1 // unknown: chunked
			req.Header.Set("If-Match", `"1"`)
			if c.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != c.want {
				t.Errorf("%d %s, want %d", w.Code, w.Body, c.want)
			}
		})
	}
}

// No body and no Content-Type is an action with nothing said, for an action with an Input too. It is no `{}` for a create, a PUT or a PATCH: each is
// refused, and writes nothing.
func TestNoBodyIsAnActionAndNoOtherWrite(t *testing.T) {
	t.Parallel()
	r := overrideJob()
	r.Actions[0].Served = nil // the engine serves it here
	r.Actions = append(r.Actions, model.Action{Name: "note", Input: []string{"s"}})
	h, err := Handler([]model.Resource{r}, testdb.NewStore(t, r))
	if err != nil {
		t.Fatal(err)
	}
	var rec model.Record
	unmarshal(t, do(h, "POST", "/jobs", `{"s":"a"}`).Body.Bytes(), &rec)
	one := "/jobs/" + rec["id"].(string)
	for _, c := range []struct {
		method, path string
		want         int
	}{{"POST", "/jobs", 415}, {"PUT", one, 415}, {"PATCH", one, 415}, {"POST", one + "/note", 200}} {
		if w := call(h, c.method, c.path, "", map[string]string{"If-Match": `"1"`}); w.Code != c.want {
			t.Errorf("%s %s with no body: %d %s, want %d", c.method, c.path, w.Code, w.Body, c.want)
		}
	}
}

// TestAHookStepUpIsA401WithNoRow: a Hook's z0.StepUp answers 401 step_up with the max_age, and names no table: the problem has no
// "decision" and no "row" member.
func TestAHookStepUpIsA401WithNoRow(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	r.Hook = func(context.Context, model.Request, map[string]any) error { return &model.StepUpError{MaxAge: 600} }
	h, err := Handler([]model.Resource{r}, testdb.NewStore(t, r))
	if err != nil {
		t.Fatal(err)
	}
	w := do(h, "POST", "/notes", `{"title":"t"}`)
	if w.Code != 401 {
		t.Fatalf("%d %s, want 401", w.Code, w.Body)
	}
	var p map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"decision", "row"} {
		if _, has := p[k]; has {
			t.Errorf("the step-up problem has a %q member: %s", k, w.Body)
		}
	}
	if p["max_age"] != float64(600) && !strings.Contains(w.Header().Get("WWW-Authenticate"), "max_age=600") {
		t.Errorf("the step-up names no max_age 600: %s %v", w.Body, w.Header())
	}
}
