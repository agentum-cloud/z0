// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// listening starts listen with h and returns the address and what listen returns; a request has read to arrive.
func listening(t *testing.T, ctx context.Context, h http.Handler, read time.Duration) (string, <-chan int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 1)
	go func() { code <- listen(ctx, h, ln, read, io.Discard, io.Discard) }()
	return ln.Addr().String(), code
}

// An open /mcp request does not hold up the end of the server.
func TestShutdownWithStream(t *testing.T) {
	t.Parallel()
	open := make(chan struct{})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	addr, code := listening(t, ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		close(open)
		<-r.Context().Done() // a stream, until the client or the server ends it
	}), readTimeout)
	resp, err := http.Get("http://" + addr + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	<-open
	start := time.Now()
	stop()
	select {
	case c := <-code:
		if c != 0 || time.Since(start) > 2*time.Second*raceScale { // a server that waited for the stream would wait for Patience
			t.Errorf("exit %d after %v with a stream open, want 0 within %v", c, time.Since(start), 2*time.Second*raceScale)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("the server did not end with a stream open")
	}
}

// A body that drips a byte every 0.3 s is cut by a read timeout of 2 s.
func TestASlowBodyIsCut(t *testing.T) {
	t.Parallel()
	read := make(chan error, 1)
	addr, _ := listening(t, t.Context(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		read <- err
	}), 2*time.Second)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	start := time.Now()
	_, _ = fmt.Fprint(conn, "POST /orders HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n")
	go func() {
		for range 100 {
			if _, err := conn.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(300 * time.Millisecond)
		}
	}()
	select {
	case err := <-read:
		if bound := 2*time.Second + time.Second*raceScale; err == nil || time.Since(start) > bound { // the whole body drips for 30 s
			t.Errorf("the body ended with %v after %v, want an error by %v", err, time.Since(start), bound)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("a body dripped a byte per 0.3 s was not cut")
	}
}

// The grace of a shutdown outlasts a request at its limit, or the exit is 1 for a request that was about to end.
func TestShutdownGraceOutlastsARequest(t *testing.T) {
	t.Parallel()
	if shutdownGrace <= requestTimeout {
		t.Errorf("shutdownGrace %v must be longer than requestTimeout %v", shutdownGrace, requestTimeout)
	}
}

// deadlineRecorder remembers the write deadline a handler sets through http.ResponseController.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
}

func (r *deadlineRecorder) SetWriteDeadline(t time.Time) error { r.writeDeadline = t; return nil }

// A request has the deadline of requestTimeout in its context (the App's: New sets it, ServeHTTP gives it), a write deadline unless it
// is /mcp.
func TestLimitsOfARequest(t *testing.T) {
	t.Parallel()
	var deadline time.Time
	var ok bool
	app, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { deadline, ok = r.Context().Deadline() })
	h := limits(app, context.Background())
	for _, path := range []string{"/orders", "/mcp"} {
		deadline, ok = time.Time{}, false
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if !ok || time.Until(deadline) > requestTimeout || time.Until(deadline) < requestTimeout-time.Second {
			t.Errorf("%s: deadline %v (set: %v), want about %v from now", path, deadline, ok, requestTimeout)
		}
		if rec.writeDeadline.IsZero() != (path == "/mcp") {
			t.Errorf("%s: write deadline %v", path, rec.writeDeadline)
		}
	}
}

// An App mounted in another server (New, no Run) ends a request that waits on its context after the timeout.
func TestAnAppEndsARequestAfterItsTimeout(t *testing.T) {
	t.Parallel()
	app := &App{timeout: 50 * time.Millisecond, h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		http.Error(w, r.Context().Err().Error(), http.StatusGatewayTimeout)
	})}
	start := time.Now()
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/orders", nil))
	if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "deadline exceeded") || time.Since(start) > 5*time.Second*raceScale {
		t.Errorf("%d %q after %v", rec.Code, rec.Body, time.Since(start))
	}
}

// The purge forgets the keys older than its age and keeps the others.
func TestPurgeKeysTick(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
	now := time.Now()
	save := func(key string, at time.Time) {
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			return tx.SaveKey(model.KeyRecord{Key: key, Value: []byte("{}"), At: at, Fingerprint: []byte("f")}, at.Add(-time.Hour))
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("old", now.Add(-25*time.Hour))
	save("new", now.Add(-time.Hour))
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go purgeKeys(ctx, s, nil, 10*time.Millisecond, nil, io.Discard, func(context.Context) {})
	has := func(key string) (found bool) {
		_ = s.View(ctx, func(tx model.Tx) (err error) { _, found, err = tx.LoadKey("", key, now.Add(-48*time.Hour)); return })
		return
	}
	for deadline := time.Now().Add(pgtest.Patience); has("old"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the day-old key was not purged")
		}
	}
	if !has("new") {
		t.Error("a key of an hour ago was purged")
	}
}
