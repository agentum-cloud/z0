// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// stdioSession runs `z0 mcp` on in and returns what it wrote, until it has answered the three lines of the session.
func stdioSession(t *testing.T, in string, opts ...Option) (out, errs string, code int) {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"mcp"}, pgEnv(t, []Interface{Order{}}), pr, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
	}()
	go func() { _, _ = io.WriteString(pw, in) }()
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); {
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
	t.Parallel()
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
	t.Parallel()
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for _, c := range []struct {
		name, want string
		opt        Option
	}{
		{"nil middleware", "WithMiddleware is given a nil function", WithMiddleware(nil)},
		{"handler of no resource", `Plugin.Handler names "nope", which is no resource of the app`, withHandler(Handler{Name: "ok", Func: nop, Resources: []string{"nope"}})},
	} {
		if _, err := pgNew(t, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), c.opt)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: New: %v", c.name, err)
		}
		for _, cmd := range [][]string{{"ddl"}, {"mcp"}, {"serve"}, {"migrate", "check"}} {
			var o, e syncBuffer
			ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
			code := run(ctx, cmd, pgEnv(t, []Interface{Memo{}}), strings.NewReader(""), &o, &e, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), c.opt)...)
			cancel()
			if code != 2 || !strings.Contains(e.String(), c.want) {
				t.Errorf("%s: %v: exit %d: %s", c.name, cmd, code, e.String())
			}
		}
	}
}

// A wrong option is refused before any database is opened: with an unreachable one, the answer is the option's, not the connection's.
func TestACheckRunsBeforeTheStoreIsOpened(t *testing.T) {
	t.Parallel()
	const want = "WithMiddleware is given a nil function"
	env := envOf("DATABASE_URL", "postgres://nobody@127.0.0.1:1/none", "Z0_DEV_DATABASE_URL", "postgres://nobody@127.0.0.1:1/none")
	for _, cmd := range [][]string{{"mcp"}, {"serve"}, {"migrate", "check"}} {
		var o, e syncBuffer
		ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
		code := run(ctx, cmd, env, strings.NewReader(""), &o, &e, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), WithMiddleware(nil))...)
		cancel()
		if code != 2 || !strings.Contains(e.String(), want) {
			t.Errorf("%v: exit %d: %s", cmd, code, e.String())
		}
	}
}

// countPurges replaces the purge of the Idempotency-Keys by a counter, every 5 ms, until the test ends.
func countPurges(t *testing.T) *atomic.Int32 {
	t.Helper()
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0); tuneOf(t).purgeStore.Store(nil) })
	tuneOf(t).purgeEvery.Set(5 * time.Millisecond)
	var n atomic.Int32
	countOnly := func(context.Context, model.Store, time.Time) (int, error) { n.Add(1); return 0, nil }
	tuneOf(t).purgeStore.Store(&countOnly)
	return &n
}

// stoppedCounting says n no longer grows: a purge that survived its App would go on for a few purgeEvery.
func stoppedCounting(t *testing.T, n *atomic.Int32, what string) {
	t.Helper()
	before := n.Load()
	time.Sleep(10 * tuneOf(t).purge())
	if after := n.Load(); after != before {
		t.Errorf("%s: the purge goes on after the App is closed (%d calls, then %d)", what, before, after)
	}
}

// A z0 mcp session purges the Idempotency-Keys as the HTTP server does, and stops when the session ends.
func TestStdioPurgesTheKeys(t *testing.T) {
	t.Parallel()
	n := countPurges(t)
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"mcp"}, pgEnv(t, []Interface{Order{}}), pr, &o, &e, []Interface{Order{}}, append([]Option{withTuning(tuneOf(t))}, allowAllSeed([]Interface{Order{}})...)...)
	}()
	for end := time.Now().Add(pgtest.Patience); n.Load() == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if n.Load() == 0 {
		t.Error("the keys were not purged during a z0 mcp session")
	}
	_ = pw.Close()
	if code := <-done; code != 0 {
		t.Errorf("exit %d: %s", code, e.String())
	}
	stoppedCounting(t, n, "stdio")
}

// Close stops the purge of an App made by New.
func TestCloseStopsThePurge(t *testing.T) {
	t.Parallel()
	n := countPurges(t)
	a, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(pgtest.Patience); n.Load() == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	a.Close()
	stoppedCounting(t, n, "New")
}

// Close waits for a purge in flight.
func TestCloseWaitsForThePurge(t *testing.T) {
	t.Parallel()
	countPurges(t) // restores purgeEvery and purgeStore at the end
	var inflight, finished atomic.Bool
	slow := func(context.Context, model.Store, time.Time) (int, error) {
		inflight.Store(true)
		time.Sleep(100 * time.Millisecond) // a statement that does not look at its context
		finished.Store(true)
		return 0, nil
	}
	tuneOf(t).purgeStore.Store(&slow)
	a, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(pgtest.Patience); !inflight.Load() && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	a.Close()
	if !finished.Load() {
		t.Error("Close returned while a purge was still running")
	}
}

// The stdio server reaches the API in process: the HTTP /mcp endpoint is not mounted behind it (a hop to it answers 404, not 405).
func TestStdioMountsNoHTTPMCP(t *testing.T) {
	t.Parallel()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"open","arguments":{"href":"/mcp"}}}` + "\n"
	out, errs, code := stdioSession(t, in)
	if code != 0 || !strings.Contains(out, "404") || strings.Contains(out, "405") {
		t.Errorf("exit %d %s: %s", code, errs, out)
	}
}

// The test hook of the outbox runner is in the tuning only the tests give (withTuning), never a field of the config a user fills with options.
func TestTheConfigCarriesNoRunnerHook(t *testing.T) {
	t.Parallel()
	ct := reflect.TypeOf(config{})
	for i := range ct.NumField() {
		if f := ct.Field(i); strings.Contains(f.Type.String(), "outbox.") {
			t.Errorf("config.%s is %s: a test hook does not belong in the production config", f.Name, f.Type)
		}
	}
}
