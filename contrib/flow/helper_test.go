// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/flow"
)

// Order is the app's own resource the flows of the tests call.
type Order struct{ z0.Schema }

func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(80),
		z0.Int("amount").Default(0),
		z0.Text("note").Secret().Optional(),
		z0.Enum("status").Values("new", "paid", "shipped").Default("new").Strict().Filter(),
	}
}

func (Order) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("pay", "status", "paid").From("new").HighImpact(), z0.MoveTo("ship", "status", "shipped").From("paid")}
}

// Kick is an app resource: a write of one with a version id as its name starts the engine of the tests (engineHandler), which writes a run and a
// task of it through its api; a name "head:<flow>:<version>" has its hook set the head of a flow, as another resource's hook may.
type Kick struct{ z0.Schema }

func (Kick) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(120)} }
func (Kick) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op != z0.OpCreate {
			return nil
		}
		if f, v, ok := strings.Cut(strings.TrimPrefix(str(rec, "name"), "head:"), ":"); ok && strings.HasPrefix(str(rec, "name"), "head:") { // another resource's hook sets the head of a flow
			return z0.WriterFrom(ctx).Patch("flow", f, map[string]any{"active_version_id": v})
		}
		if v, ok := strings.CutPrefix(str(rec, "name"), "run:"); ok { // a hook of the app writes a run through its Writer: not the engine
			_, err := z0.WriterFrom(ctx).Create("flow_run", map[string]any{"flow_version_id": v, "status": "pending", "at": req.At.UTC().Format(time.RFC3339Nano)})
			return err
		}
		return nil
	}
}

// apiCall sends one request through the api of a handler and answers its status and body.
func apiCall(ctx context.Context, api http.Handler, method, path, body string) (int, string) {
	r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// engineHandler plays the engine as the module's handler does: on a Kick it writes a run and a task of it through its api.
var engineHandler = z0.Handler{Name: flow.HandlerName, Resources: []string{"kick"}, Func: func(ctx context.Context, api http.Handler, e z0.Event) error {
	if e.Op != z0.OpCreate {
		return nil
	}
	c, b := apiCall(ctx, api, "GET", "/kicks/"+e.RecordID, "")
	var k map[string]any
	if err := json.Unmarshal([]byte(b), &k); err != nil || c != 200 {
		return errors.New("the kick cannot be read: " + b)
	}
	name := str(k, "name")
	if strings.HasPrefix(name, "head:") {
		return nil
	}
	c, b = apiCall(ctx, api, "POST", "/flow_runs", `{"flow_version_id":"`+name+`","status":"stuck","at":"`+e.At.UTC().Format(time.RFC3339Nano)+`"}`)
	var run map[string]any
	if err := json.Unmarshal([]byte(b), &run); err != nil || c != 201 {
		return errors.New("the run cannot be written: " + b)
	}
	if c, b = apiCall(ctx, api, "POST", "/flow_tasks", `{"run_id":"`+str(run, "id")+`","kind":"stuck"}`); c != 201 {
		return errors.New("the task cannot be written: " + b)
	}
	if c, b = apiCall(ctx, api, "POST", "/flow_steps", `{"flow_run_id":"`+str(run, "id")+`","node":"n","phase":"do","try":1}`); c != 201 {
		return errors.New("the step cannot be written: " + b)
	}
	// the effect of a call is sent without the mark: it is judged as its principal, and the module's own rows are not its to write
	plainRun.Store(int32(codeOf(apiCall(z0.WithoutInternal(ctx), api, "POST", "/flow_runs", `{"flow_version_id":"`+name+`","status":"running","at":"2026-12-04T00:00:00Z"}`))))
	return nil
}}

// plainRun is the status the engine of the tests got for a run written through its api without the mark.
var plainRun atomic.Int32

func codeOf(c int, _ string) int { return c }

// Line is an app resource with an edge: its field order_id is a field a condition may test.
type Line struct{ z0.Schema }

func (Line) Fields() []z0.Field { return []z0.Field{z0.Int("qty").Default(1)} }
func (Line) Edges() []z0.Edge   { return []z0.Edge{z0.To("order", Order{})} }

// Bare is a schema z0 refuses: it has no field.
type Bare struct{ z0.Schema }

func (Bare) Fields() []z0.Field { return nil }

// app is the schemas of the app the tests run.
var app = []z0.Interface{Order{}, Kick{}, Line{}}

const aud = "https://api.test"

// verify: tokens by name. ann and bob are people with every scope; bot is an agent that acts for ann; narrow is ann with only the scope of ship.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	if tok == "ann" && annDisabled.Load() { // the publisher's account is disabled: its tokens verify no more
		return z0.Principal{}, z0.ErrInvalidToken
	}
	all := []string{"flows:read", "flows:create", "flow_versions:read", "flow_versions:create", "flow_versions:update", "flow_versions:delete", "flow_versions:publish", "flow_versions:activate", "flow_versions:retire", "flow_versions:discard", "flow_versions:renew", "flow_versions:adopt", "orders:create", "orders:pay", "orders:ship", "orders:read", "lines:read"}
	p := z0.Principal{Audience: []string{aud, aud + "/mcp"}, Scopes: all, Claims: map[string]any{"token_kind": "access"}}
	switch tok {
	case "ann":
		p.Actor, p.Kind = "ann", z0.KindPerson
	case "bob":
		p.Actor, p.Kind = "bob", z0.KindPerson
	case "bot":
		p.Actor, p.Via, p.Kind = "ann", "bot", z0.KindAgent
	case "botself":
		p.Actor, p.Kind = "bot", z0.KindAgent
	case "narrow":
		p.Actor, p.Kind, p.Scopes = "ann", z0.KindPerson, []string{"orders:read", "orders:ship", "flow_versions:read"}
	case "svc":
		p.Actor, p.Kind = "svc", z0.KindService
	case "unk":
		p.Actor, p.Kind = "unk", z0.KindUnknown
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

var annDisabled atomic.Bool

// resources are the resources of the app the tests run: the app's own and the module's.
var resources = []string{"order", "kick", "line", "flow", "flow_version", "flow_run", "flow_step", "flow_connection", "flow_task", "flow_trigger"}

// seedOf is a seed of one permission table per resource: rows[resource] when given, else one row that allows everything.
func seedOf(rows map[string]string) []byte {
	var b strings.Builder
	for i, r := range resources {
		rs, ok := rows[r]
		if !ok {
			rs = `{"key":"all","then":{"effect":"allow"}}`
		}
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"` + r + `","resource":"` + r + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
			`"default":{"effect":"deny"},"rows":[` + rs + `]}}`)
	}
	return []byte("[" + b.String() + "]")
}

type harness struct {
	t   *testing.T
	app *z0.App
}

// start runs an app of the Order and the module over the memory store, every resource judged by a table that allows everything.
func start(t *testing.T) harness { return startWith(t) }

// startWith is start with more options of the app (a handler of the test, a seed of its own).
func startWith(t *testing.T, more ...z0.Option) harness { return startSeeded(t, seedOf(nil), more...) }

// startSeeded is startWith with the seed of the test given (WithSeed concatenates: a second seed of a resource would stop the start).
func startSeeded(t *testing.T, seed []byte, more ...z0.Option) harness {
	t.Helper()
	all, err := flow.Schemas(app)
	if err != nil {
		t.Fatal(err)
	}
	opts := append(flow.Options(), z0.InMemory(), z0.WithAuth(aud, verify, "https://idp.test"), z0.WithHandler(engineHandler), z0.WithSeed(seed))
	opts = append(opts, more...)
	app, err := z0.New(all, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return harness{t, app}
}

func (h harness) call(tok, method, path, body string) (int, map[string]any) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "localhost"
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	if method != "GET" && (method != "POST" || strings.Count(path, "/") == 3) { // a write to a record, and a move, need its ETag
		rec := path
		if method == "POST" {
			rec = path[:strings.LastIndex(path, "/")] // a move: the record is the path without the move
		}
		g := httptest.NewRequest("GET", rec, nil)
		g.Host = "localhost"
		g.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		h.app.ServeHTTP(w, g)
		r.Header.Set("If-Match", w.Header().Get("ETag"))
	}
	w := httptest.NewRecorder()
	h.app.ServeHTTP(w, r)
	b, _ := io.ReadAll(w.Body)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return w.Code, m
}

// kick writes a Kick named name and waits until the engine of the tests has written the task of its run.
func (h harness) kick(name string) {
	h.t.Helper()
	h.must(201, "ann", "POST", "/kicks", `{"name":"`+name+`"}`)
	for range 100 {
		if items, _ := h.must(200, "ann", "GET", "/flow_tasks", "")["items"].([]any); len(items) > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.t.Fatal("the engine of the tests wrote no task")
}

func (h harness) must(code int, tok, method, path, body string) map[string]any {
	h.t.Helper()
	c, m := h.call(tok, method, path, body)
	if c != code {
		h.t.Fatalf("%s %s as %s: %d %v, want %d", method, path, tok, c, m, code)
	}
	return m
}

func s(m map[string]any, k string) string { v, _ := m[k].(string); return v }

func str(m map[string]any, k string) string { return s(m, k) }

var _ = time.Second

// draft is a valid definition: capture the payment, then ship; if shipping fails, undo nothing (the compensation of a pay is a ship here, a stand-in).
const good = `{"schema":1,"on":"order","nodes":[
 {"name":"capture","kind":"call","target":{"resource":"order","control":"pay"},"compensate":{"resource":"order","control":"ship"}},
 {"name":"send","kind":"call","after":["capture"],"target":{"resource":"order","control":"ship"},"retry":{"max":3,"backoff":"5s"}}]}`

func (h harness) newFlow(name string) string {
	return s(h.must(201, "ann", "POST", "/flows", `{"name":"`+name+`","title":"t"}`), "id")
}

func (h harness) draft(tok, flowID, def string) map[string]any {
	d, _ := json.Marshal(json.RawMessage(def))
	return h.must(201, tok, "POST", "/flow_versions", `{"flow_id":"`+flowID+`","definition":`+string(d)+`,"reason":"r"}`)
}
