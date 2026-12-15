// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

func overrideJob() model.Resource {
	return model.Resource{Name: "job", Plural: "jobs", Moves: []model.Move{{Name: "go", Field: "state", To: "done", From: []string{"new"}}},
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
		switch {
		case model.CitationFrom(req.Context()) != "": // the raw citation binds nothing: only the first Do takes the Pending
			w.WriteHeader(http.StatusTeapot)
		case req.ContentLength > 0: // a body asks for the handler's own refusal
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"status":409,"code":"busy_job","detail":"the job is busy","job":"j1"}`)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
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
			// W6-OV (Go-must 7): the citation reaches the first Do as the row's own, for its record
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
			if c.called > 0 && !covered { // the mark of W5-OD, on the checked and the unchecked path alike
				t.Error("h got no mark of the request's actor and Via: its Do would stay checked")
			}
		})
	}

	// W6-OV (OverridePaths.batch_as_alone, Go-must 3): a batch item of the row is run as the route runs it, through the same checks; its scope
	// is its own, and the mark of one item covers no other.
	t.Run("a batch runs the action as its route", func(t *testing.T) {
		const item = `{"resource":"jobs","op":"go","id":"00000000-0000-4000-8000-000000000001"}`
		for name, c := range map[string]struct {
			actor  model.Actor
			body   string
			hdr    map[string]string
			want   int
			called int
			has    []string
		}{
			"the scope held":                   {token(row.Scope), `{"operations":[` + item + `]}`, nil, 200, 1, []string{`"status":202`, `"op":"go"`}},
			"no scope of the row":              {token("jobs:read", "jobs:create"), `{"operations":[` + item + `]}`, nil, 403, 0, []string{"insufficient_scope", `"scope":"` + row.Scope + `"`, `"index":0`}},
			"a plain item the token lacks":     {token(row.Scope), `{"operations":[` + item + `,{"resource":"jobs","op":"create","body":{"s":"x"}}]}`, nil, 403, 1, []string{"insufficient_scope", `"scope":"jobs:create"`, `"index":1`}},
			"an Idempotency-Key":               {token(row.Scope), `{"operations":[` + item + `]}`, map[string]string{"Idempotency-Key": "k"}, 400, 0, []string{"invalid_header"}},
			"a cited item":                     {token(row.Scope), `{"operations":[` + strings.Replace(item, `"}`, `","approval_request":"00000000-0000-4000-8000-000000000002"}`, 1) + `]}`, nil, 200, 1, []string{`"status":202`}},
			"the handler's own refusal":        {token(row.Scope), `{"operations":[` + strings.Replace(item, `"}`, `","body":{"x":1}}`, 1) + `]}`, nil, 409, 1, []string{`"code":"busy_job"`, `"job":"j1"`, `"index":0`}},
			"an item that is no object body":   {token(row.Scope), `{"operations":[` + strings.Replace(item, `"}`, `","body":1}`, 1) + `]}`, nil, 400, 0, []string{"invalid_batch"}},
			"no actor id":                      {model.Actor{}, `{"operations":[` + item + `]}`, nil, 403, 0, nil},
			"an item of no if_match is no 428": {token(row.Scope), `{"operations":[` + item + `]}`, nil, 200, 1, nil},
		} {
			t.Run(name, func(t *testing.T) {
				called, pending = 0, nil
				w := call(as(c.actor), "POST", "/batch", c.body, c.hdr)
				if w.Code != c.want || called != c.called {
					t.Fatalf("%d %s (h called %d times), want %d (%d times)", w.Code, w.Body, called, c.want, c.called)
				}
				for _, s := range c.has {
					if !strings.Contains(w.Body.String(), s) {
						t.Errorf("the answer %s lacks %s", w.Body, s)
					}
				}
				if cited := strings.Contains(c.body, "approval_request"); c.called > 0 && cited != (pending != nil) || cited && pending != nil && pending.ID != "00000000-0000-4000-8000-000000000002" {
					t.Errorf("h got the citation %+v", pending)
				}
			})
		}
	})

	// W6-OV (OverridePaths.mcp_as_rest, Go-must 2): the document offers the control of the row on the row's scope for the token alone, never to a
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

// TestAnEmptyBodyOfAnyFramingPassesAnActionWithNoInput: no body, a body of unknown length that ends at once (chunked), and a body of
// length 0 are all "no body"; a chunked body that holds a member is still refused.
func TestAnEmptyBodyOfAnyFramingPassesAnActionWithNoInput(t *testing.T) {
	t.Parallel()
	r := overrideJob()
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
