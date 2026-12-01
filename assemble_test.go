// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// stdioSession runs `z0 mcp` on in and returns what it wrote, until it has answered the three lines of the session.
func stdioSession(t *testing.T, in string, opts ...Option) (out, errs string, code int) {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"mcp"}, envOf("Z0_STORE", "memory"), pr, &o, &e, []Interface{Order{}}, opts...)
	}()
	go func() { _, _ = io.WriteString(pw, in) }()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		select {
		case code = <-done:
			return o.String(), e.String(), code
		case <-time.After(10 * time.Millisecond):
			if strings.Count(o.String(), "\n") >= 2 {
				_ = pw.Close()
				return o.String(), e.String(), <-done
			}
		}
	}
	_ = pw.Close()
	return o.String(), e.String(), <-done
}

// A z0 mcp session is a production surface: its requests run through the WithMiddleware functions as an HTTP request does.
func TestStdioRunsTheMiddleware(t *testing.T) {
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/orders","control":"create","input":{"number":"n1"}}}}` + "\n"
	actor := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), "by-middleware")))
		})
	}
	out, errs, code := stdioSession(t, in, WithMiddleware(actor))
	if code != 0 || !strings.Contains(out, `created_by\":\"by-middleware`) {
		t.Fatalf("the middleware did not run for stdio: exit %d %s: %s", code, errs, out)
	}
}

// One check refuses a wrong option for every entry: New, serve, mcp, ddl and migrate.
func TestACheckRefusesAWrongOptionEverywhere(t *testing.T) {
	const want = "WithMiddleware is given a nil function"
	if _, err := New([]Interface{Memo{}}, InMemory(), WithMiddleware(nil)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("New: %v", err)
	}
	for _, cmd := range [][]string{{"ddl"}, {"mcp"}, {"serve"}, {"migrate", "check"}} {
		var o, e syncBuffer
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		code := run(ctx, cmd, envOf("Z0_STORE", "memory"), strings.NewReader(""), &o, &e, []Interface{Memo{}}, WithMiddleware(nil))
		cancel()
		if code != 2 || !strings.Contains(e.String(), want) {
			t.Errorf("%v: exit %d: %s", cmd, code, e.String())
		}
	}
}

// A z0 mcp session purges the Idempotency-Keys as the HTTP server does.
func TestStdioPurgesTheKeys(t *testing.T) {
	oldEvery, oldPurge := purgeEvery, purgeStore
	defer func() { purgeEvery, purgeStore = oldEvery, oldPurge }()
	purgeEvery = 5 * time.Millisecond
	ran := make(chan struct{}, 1)
	purgeStore = func(context.Context, model.Store, time.Time) (int, error) {
		select {
		case ran <- struct{}{}:
		default:
		}
		return 0, nil
	}
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"mcp"}, envOf("Z0_STORE", "memory"), pr, &o, &e, []Interface{Order{}})
	}()
	select {
	case <-ran:
	case <-time.After(10 * time.Second):
		t.Error("the keys were not purged during a z0 mcp session")
	}
	_ = pw.Close()
	if code := <-done; code != 0 {
		t.Errorf("exit %d: %s", code, e.String())
	}
}

// The test hook of the outbox runner is a variable of the tests, never a field of the config a user fills with options.
func TestTheConfigCarriesNoRunnerHook(t *testing.T) {
	ct := reflect.TypeOf(config{})
	for i := range ct.NumField() {
		if f := ct.Field(i); strings.Contains(f.Type.String(), "outbox.") {
			t.Errorf("config.%s is %s: a test hook does not belong in the production config", f.Name, f.Type)
		}
	}
}
