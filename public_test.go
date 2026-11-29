// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestWithPublicServesExactPathsWithNoToken: a public path runs outside the token check and inside the Host and Origin check, and its
// handler sees no Authorization header and no actor.
func TestWithPublicServesExactPathsWithNoToken(t *testing.T) {
	var mu sync.Mutex
	var sawAuth, sawActor, sawPrincipal string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sawAuth, sawActor, sawPrincipal = r.Header.Get("Authorization"), model.ActorFrom(r.Context()).ID, "-"
		if p, ok := PrincipalFrom(r.Context()); ok {
			sawPrincipal = p.Actor
		}
		w.WriteHeader(http.StatusNoContent)
	})
	verify := func(_ context.Context, tok string) (Principal, error) {
		if tok == "good" {
			return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
		}
		return Principal{}, ErrInvalidToken
	}
	_, ts := memoryApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), WithPublic(h, "/auth/token", "/auth/otp"))
	for path, want := range map[string]int{
		"/auth/token": 204, "/auth/otp": 204,
		"/auth/token/": 401, "//auth/token": 401, "/auth": 401, "/auth/token/x": 401, "/auth/tok": 401, "/Auth/token": 401, "/auth/other": 401,
	} {
		if code, body := send(t, "POST", ts.URL+path, `{}`, ""); code != want {
			t.Errorf("%s: %d, want %d: %s", path, code, want, body)
		}
	}
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "", "Authorization", "Bearer good"); code != 204 {
		t.Fatalf("with a token: %d", code)
	}
	mu.Lock()
	if sawAuth != "" || sawActor != "" || sawPrincipal != "-" {
		t.Errorf("the handler saw Authorization %q, actor %q, principal %q, want none", sawAuth, sawActor, sawPrincipal)
	}
	mu.Unlock()
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "evil.example"); code != 403 {
		t.Errorf("a foreign Host reached a public path: %d", code)
	}
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "", "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"); code != 403 {
		t.Errorf("a cross-site browser POST reached a public path: %d", code)
	}
	if code, _ := send(t, "GET", ts.URL+"/orders", "", ""); code != 401 {
		t.Errorf("an API path without a token: %d, want 401", code)
	}
}

// Without WithAuth a public path is a mounted route, and the API is untouched.
func TestWithPublicWithoutAuthMountsARoute(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Order{}}, WithPublic(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hi") }), "/hello"))
	if code, body := send(t, "GET", ts.URL+"/hello", "", ""); code != 200 || body != "hi" {
		t.Errorf("/hello: %d %q", code, body)
	}
	if code, _ := send(t, "GET", ts.URL+"/hello/", "", ""); code != 404 {
		t.Errorf("/hello/: %d, want 404", code)
	}
	if code, _ := send(t, "GET", ts.URL+"/orders", "", ""); code != 200 {
		t.Errorf("/orders: %d", code)
	}
}

func TestWithPublicRefusesWhatIsNotRight(t *testing.T) {
	ok := http.NotFoundHandler()
	for name, opts := range map[string][]Option{
		"no slash":       {WithPublic(ok, "auth")},
		"root":           {WithPublic(ok, "/")},
		"resource":       {WithPublic(ok, "/orders")},
		"resource below": {WithPublic(ok, "/orders/x")},
		"openapi":        {WithPublic(ok, "/openapi.json")},
		"mcp":            {WithPublic(ok, "/mcp")},
		"batch":          {WithPublic(ok, "/batch")},
		"healthz":        {WithPublic(ok, "/healthz")},
		"explorer":       {WithPublic(ok, "/_explorer")},
		"well-known":     {WithPublic(ok, "/.well-known/x")},
		"twice":          {WithPublic(ok, "/a"), WithPublic(ok, "/a")},
		"twice at once":  {WithPublic(ok, "/a", "/a")},
		"nil":            {WithPublic(nil, "/a")},
		"no path":        {WithPublic(ok)},
		"query":          {WithPublic(ok, "/auth?x")},
		"fragment":       {WithPublic(ok, "/auth#x")},
		"escape":         {WithPublic(ok, "/auth/%74oken")},
		"double slash":   {WithPublic(ok, "//healthz")},
		"dot dot":        {WithPublic(ok, "/auth/../healthz")},
	} {
		_, err := New([]Interface{Order{}}, append([]Option{InMemory()}, opts...)...)
		if err == nil || !strings.Contains(err.Error(), "WithPublic") || exitCode(err) != 2 {
			t.Errorf("%s: New: %v", name, err)
		}
		for _, cmd := range []string{"serve", "mcp"} {
			var e syncBuffer
			if code := run(context.Background(), []string{cmd}, envOf("Z0_STORE", "memory"), strings.NewReader(""), io.Discard, &e, []Interface{Order{}}, opts...); code != 2 {
				t.Errorf("%s: %s exits %d: %s", name, cmd, code, e.String())
			}
		}
	}
}

// The text of the refusal is the same on every run: the paths are read in order, not in the order of a map.
func TestWithPublicRefusalTextIsStable(t *testing.T) {
	ok := http.NotFoundHandler()
	var first string
	for i := 0; i < 20; i++ {
		_, err := New([]Interface{Order{}}, InMemory(), WithPublic(ok, "/orders", "/mcp", "x", "/"))
		if err == nil {
			t.Fatal("accepted")
		}
		if i == 0 {
			first = err.Error()
		} else if err.Error() != first {
			t.Fatalf("the text changed:\n%s\n%s", first, err)
		}
	}
}

// A public path has the 30 second deadline of every request and none of the WithMiddleware functions.
func TestWithPublicHasTheDeadlineAndSkipsMiddleware(t *testing.T) {
	var left time.Duration
	var hasDeadline bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d time.Time
		d, hasDeadline = r.Context().Deadline()
		left = time.Until(d)
	})
	ran := 0
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ran++; next.ServeHTTP(w, r) })
	})
	_, ts := memoryApp(t, []Interface{Order{}}, mw, WithPublic(h, "/pub"))
	if code, _ := send(t, "GET", ts.URL+"/pub", "", ""); code != 200 || !hasDeadline || left < 25*time.Second || left > 30*time.Second {
		t.Errorf("status %d, deadline %v, %v left, want one of about 30 s", code, hasDeadline, left)
	}
	if ran != 0 {
		t.Errorf("a WithMiddleware function ran on a public path")
	}
	if send(t, "GET", ts.URL+"/orders", "", ""); ran != 1 {
		t.Errorf("the WithMiddleware function did not run on the API: %d", ran)
	}
}
