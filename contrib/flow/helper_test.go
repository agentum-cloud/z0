// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"context"
	"encoding/json"
	"io"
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

// Kick is an app resource whose Hook plays the engine: it writes a run and a task of it through its Writer.
type Kick struct{ z0.Schema }

func (Kick) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(120)} }
func (Kick) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op != z0.OpCreate {
			return nil
		}
		w := z0.WriterFrom(ctx)
		if f, v, ok := strings.Cut(strings.TrimPrefix(str(rec, "name"), "head:"), ":"); ok && strings.HasPrefix(str(rec, "name"), "head:") { // another resource's hook sets the head of a flow
			return w.Patch("flow", f, map[string]any{"active_version_id": v})
		}
		run, err := w.Create("flow_run", map[string]any{"flow_version_id": rec["name"], "status": "stuck", "at": req.At.UTC().Format(time.RFC3339Nano)})
		if err != nil {
			return err
		}
		_, err = w.Create("flow_task", map[string]any{"run_id": run, "kind": "stuck"})
		return err
	}
}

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
		p.Actor, p.Kind, p.Scopes = "ann", z0.KindPerson, []string{"orders:ship", "flow_versions:read"}
	case "svc":
		p.Actor, p.Kind = "svc", z0.KindService
	case "unk":
		p.Actor, p.Kind = "unk", z0.KindUnknown
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

// flowUngoverned makes the source of rules answer that it does not rule flow_version (as with no engine for it).
var flowUngoverned, annDisabled atomic.Bool

var allow = func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }

type harness struct {
	t   *testing.T
	app *z0.App
}

// start runs an app of the Order and the module over the memory store; governed says a source of rules rules it (as a policy engine does).
func start(t *testing.T, governed bool) harness {
	t.Helper()
	all, err := flow.Schemas(app)
	if err != nil {
		t.Fatal(err)
	}
	opts := append(flow.Options(), z0.InMemory(), z0.WithAuth(aud, verify, "https://idp.test"))
	if governed {
		opts = append(opts, z0.WithRules(func(name string) z0.Rule {
			if name != "flow_version" {
				return allow
			}
			return func(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
				if flowUngoverned.Load() && z0.Governing(ctx) { // the Hook asks whether a rule judges the moves: none does; every request is let through
					return z0.Decision{}, z0.ErrUngoverned
				}
				return allow(ctx, rd, req)
			}
		}))
	}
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
