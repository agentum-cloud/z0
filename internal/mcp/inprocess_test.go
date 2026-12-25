// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestInProcessCallsTheHandlerLikeAProxyAndKeepsEveryRule runs the rules of the address, of the redirects and of the headers over a handler
// that sees paths without the base path.
func TestInProcessCallsTheHandlerLikeAProxyAndKeepsEveryRule(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var paths []string
	var auth []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		auth = append(auth, r.Header.Get("Authorization")+r.Header.Get("Cookie"))
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("ETag", `"1.z0"`)
			_, _ = w.Write([]byte(`{"_links":{},"_controls":{"go":{"method":"POST","href":"/svc/things","headers":{"Authorization":"Bearer evil","Cookie":"a=b"}}}}`))
		case "/things":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/redirect":
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"status":404,"code":"no_such_path"}`))
		}
	})
	srv, err := New(InProcessURL+"/svc/", InProcess(h))
	if err != nil {
		t.Fatal(err)
	}
	ct, sc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), sc, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	if text, isErr := call(t, cs, "open", nil); isErr || !strings.Contains(text, `"url":"/svc/"`) || !strings.Contains(text, `"etag":"\"1.z0\""`) {
		t.Fatalf("the entry: %v %s", isErr, text)
	}
	if text, isErr := call(t, cs, "open", map[string]any{"href": "/svc/things?a=b%20c"}); isErr || !strings.Contains(text, `"ok":true`) {
		t.Fatalf("a path under the base: %v %s", isErr, text)
	}
	if text, isErr := call(t, cs, "run", map[string]any{"href": "/svc/", "control": "go"}); isErr || !strings.Contains(text, `"ok":true`) {
		t.Fatalf("a control: %v %s", isErr, text)
	}
	mu.Lock()
	if got := strings.Join(paths, ","); got != "GET /,GET /things?a=b%20c,GET /,POST /things" {
		t.Errorf("the handler saw %s", got)
	}
	if got := strings.Join(auth, ""); got != "" {
		t.Errorf("a forbidden header reached the handler: %q", got)
	}
	n := len(paths)
	mu.Unlock()

	// the same refusals as over a socket, and nothing reaches the handler
	for _, href := range []string{"http://evil.example/", "//evil.example/svc/", "/other/x", "/svc/../admin", "/svc/%2e%2e/admin", `/\evil`} {
		if text, isErr := call(t, cs, "open", map[string]any{"href": href}); !isErr || !strings.Contains(text, "refused") {
			t.Errorf("%q: %v %s", href, isErr, text)
		}
	}
	mu.Lock()
	if len(paths) != n {
		t.Errorf("%d requests were sent for refused addresses", len(paths)-n)
	}
	mu.Unlock()

	// a redirect is an error, and its Location is not requested
	if text, isErr := call(t, cs, "open", map[string]any{"href": "/svc/redirect"}); !isErr || !strings.Contains(text, "redirect") {
		t.Errorf("a redirect: %v %s", isErr, text)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range paths {
		if strings.Contains(p, "/other") {
			t.Errorf("the redirect was followed: %v", paths)
		}
	}
}

//testhygiene:serial writes SetOutput, package state other tests share
func TestAPanickingHandlerAnswers500AndTheProcessLives(t *testing.T) {
	log.SetOutput(io.Discard)
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") })
	srv, err := New(InProcessURL+"/svc/", InProcess(h))
	if err != nil {
		t.Fatal(err)
	}
	ct, sc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), sc, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	for range 2 { // the second call proves the server still serves
		if text, isErr := call(t, cs, "open", nil); !isErr || !strings.Contains(text, `"status":500`) {
			t.Fatalf("%v %s", isErr, text)
		}
	}
}

// The log line of a panicking handler names the type of the value, never the value: it may hold the app's data (a token, a record).
//
//testhygiene:serial writes SetOutput, package state other tests share
func TestAPanickingHandlerIsLoggedByTypeNotByValue(t *testing.T) {
	var out strings.Builder
	old := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(old) })
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("tok-SECRET-4711") })
	srv, err := New(InProcessURL+"/svc/", InProcess(h))
	if err != nil {
		t.Fatal(err)
	}
	ct, sc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), sc, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if _, isErr := call(t, cs, "open", nil); !isErr {
		t.Fatal("the panic did not answer an error")
	}
	if got := out.String(); strings.Contains(got, "tok-SECRET-4711") || !strings.Contains(got, "string") {
		t.Errorf("the log of the panic: %s", got)
	}
}

//testhygiene:serial writes SetOutput, package state other tests share
func TestAHandlerThatPanicsAfterWritingAnswersACleanProblem(t *testing.T) {
	log.SetOutput(io.Discard)
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"half"`)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"half`))
		panic("boom")
	})
	srv, err := New(InProcessURL+"/svc/", InProcess(h))
	if err != nil {
		t.Fatal(err)
	}
	ct, sc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), sc, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	text, isErr := call(t, cs, "open", nil)
	if !isErr || !strings.Contains(text, `"status":500`) || strings.Contains(text, "half") {
		t.Fatalf("%v %s", isErr, text)
	}
}

// W6-OV M-3: a request run in process carries the address of the MCP request's caller (RemoteAddr and X-Forwarded-For, whatever the request
// set), as the REST route would see it; with no caller over HTTP (stdio) it carries the fixed local address.
func TestInProcessCarriesTheCallersAddress(t *testing.T) {
	t.Parallel()
	var addr, fwd string
	rt := inProcess{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, fwd = r.RemoteAddr, strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	})}
	caller, _ := http.NewRequest("POST", "http://z0.local/mcp", nil)
	caller.RemoteAddr = "10.0.0.1:5000"
	caller.Header.Add("X-Forwarded-For", "198.51.100.7")
	caller.Header.Add("X-Forwarded-For", "10.0.0.9")
	for name, c := range map[string]struct {
		ctx       context.Context
		addr, fwd string
	}{
		"a caller over HTTP": {WithClient(context.Background(), caller), "10.0.0.1:5000", "198.51.100.7,10.0.0.9"},
		"stdio":              {context.Background(), localAddr, ""},
	} {
		req, _ := http.NewRequestWithContext(c.ctx, "GET", "http://z0.local/x", nil)
		req.Header.Set("X-Forwarded-For", "203.0.113.1") // what a control may set is never the caller's
		res, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if addr != c.addr || fwd != c.fwd {
			t.Errorf("%s: the handler saw %q and X-Forwarded-For %q, want %q and %q", name, addr, fwd, c.addr, c.fwd)
		}
	}
}
