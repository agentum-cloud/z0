// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// trail records what the middlewares saw, from the goroutines of a server too.
type trail struct {
	mu  sync.Mutex
	got []string
}

func (tr *trail) add(s string) { tr.mu.Lock(); tr.got = append(tr.got, s); tr.mu.Unlock() }
func (tr *trail) all() string  { tr.mu.Lock(); defer tr.mu.Unlock(); return strings.Join(tr.got, ",") }

// stampUser is an authentication middleware: the user is the header X-User; it records its name, path and whether the deadline is set.
func stampUser(tr *trail, name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := r.Context().Deadline(); !ok {
				tr.add("no deadline")
			}
			tr.add(name + " " + r.URL.Path)
			if u := r.Header.Get("X-User"); u != "" {
				r = r.WithContext(WithActor(r.Context(), u))
			}
			next.ServeHTTP(w, r)
		})
	}
}

type addUser struct{ user string }

func (a addUser) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-User", a.user)
	return http.DefaultTransport.RoundTrip(r)
}

// mcpSessionAs connects the SDK's client to url, sending X-User: user on every request.
func mcpSessionAs(t *testing.T, url, user string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	tp := &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: addUser{user}}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, tp, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func newMiddlewareApp(t *testing.T, opts ...Option) *App {
	t.Helper()
	a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), append([]Option{InMemory()}, opts...)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func TestWithMiddlewareRunsInsideTheGuardAndTheDeadline(t *testing.T) {
	t.Parallel()
	tr := &trail{}
	a := newMiddlewareApp(t, WithMiddleware(stampUser(tr, "mw")))
	bad := httptest.NewRequest("GET", "http://evil.example/orders", nil)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, bad)
	if w.Code != 403 || tr.all() != "" {
		t.Fatalf("a foreign Host: %d, the middleware saw %q", w.Code, tr.all())
	}
	for _, path := range []string{"/orders", "/healthz", "/openapi.json", "/_explorer"} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 200 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	if got, want := tr.all(), "mw /orders,mw /healthz,mw /openapi.json,mw /_explorer"; got != want {
		t.Errorf("the middleware saw %q, want %q", got, want)
	}
}

func TestTwoMiddlewaresTheFirstGivenIsOutermost(t *testing.T) {
	t.Parallel()
	tr := &trail{}
	a := newMiddlewareApp(t, WithMiddleware(stampUser(tr, "outer")), WithMiddleware(stampUser(tr, "inner")))
	a.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://localhost/orders", nil))
	if got, want := tr.all(), "outer /orders,inner /orders"; got != want {
		t.Errorf("order %q, want %q", got, want)
	}
}

func TestWithMiddlewareNilIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), InMemory(), WithMiddleware(nil))...); err == nil || exitCode(err) != 2 {
		t.Errorf("New: %v", err)
	}
	var e strings.Builder
	if code := run(context.Background(), []string{"serve"}, envOf("Z0_STORE", "memory"), strings.NewReader(""), io.Discard, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), WithMiddleware(nil))...); code != 2 || !strings.Contains(e.String(), "WithMiddleware") {
		t.Errorf("Run: exit %d %s", code, e.String())
	}
}

func TestTheMiddlewareActorStampsCreatedByOverRestAndMcpOnce(t *testing.T) {
	t.Parallel()
	tr := &trail{}
	a := newMiddlewareApp(t, WithMiddleware(stampUser(tr, "mw")))
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)

	req, _ := http.NewRequest("POST", ts.URL+"/orders", strings.NewReader(`{"number":"A1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User", "alice")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 201 || !strings.Contains(string(b), `"created_by":"alice"`) {
		t.Fatalf("rest: %d %s", res.StatusCode, b)
	}

	// The SDK client sends X-User on every request of the session.
	cs := mcpSessionAs(t, ts.URL+"/mcp", "bob")
	before := tr.all()
	text, isErr := tool(t, cs, "run", map[string]any{"href": "/orders", "control": "create", "input": map[string]any{"number": "B1"}})
	if isErr || !strings.Contains(text, `"created_by":"bob"`) {
		t.Fatalf("mcp: %v %s", isErr, text)
	}
	// What the call added is /mcp only: the hop to the API did not run the middleware again.
	if added := strings.TrimPrefix(tr.all(), before); strings.Contains(added, "/orders") || !strings.Contains(added, "mw /mcp") {
		t.Errorf("the middleware saw %q during the call", added)
	}
	if strings.Contains(tr.all(), "no deadline") {
		t.Error("a request reached the middleware without the deadline")
	}
}

func TestTheMcpCommandActsAsZ0Actor(t *testing.T) {
	t.Parallel()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/orders","control":"create","input":{"number":"A1"}}}}` + "\n"
	out, errs, code := mcpCommandRun(t, in, 2, envOf("Z0_STORE", "memory", "Z0_ACTOR", "ann"))
	if code != 0 || !strings.Contains(out, `created_by\":\"ann`) {
		t.Fatalf("exit %d %s: %s", code, errs, out)
	}
	for _, bad := range []string{"a\x00b", "a\xffb"} {
		if _, errs, code := mcpCommandRun(t, "", 0, envOf("Z0_STORE", "memory", "Z0_ACTOR", bad)); code != 2 || !strings.Contains(errs, "Z0_ACTOR") {
			t.Errorf("%q: exit %d %s", bad, code, errs)
		}
	}
}
