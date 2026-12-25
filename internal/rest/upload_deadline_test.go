// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// rowCount is a FileStore that counts the rows that are live: from NewFile until DropFile.
type rowCount struct {
	model.FileStore
	mu   sync.Mutex
	live map[string]bool
}

func (c *rowCount) NewFile(ctx context.Context, f model.FileRow) error {
	c.mu.Lock()
	c.live[f.ID] = true
	c.mu.Unlock()
	return c.FileStore.NewFile(ctx, f)
}

func (c *rowCount) DropFile(ctx context.Context, id string) error {
	c.mu.Lock()
	delete(c.live, id)
	c.mu.Unlock()
	return c.FileStore.DropFile(ctx, id)
}

func (c *rowCount) rows() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.live)
}

// postTrickle sends 600 bytes, then n pieces of step bytes each after wait, over a real connection (a chunked body), and returns the
// status the server answered, 0 when the connection broke.
func postTrickle(t *testing.T, url string, n, step int, wait time.Duration) int {
	t.Helper()
	pr, pw := io.Pipe()
	go func() {
		pw.Write(make([]byte, 600)) //nolint:errcheck // a closed server ends the write
		for range n {
			time.Sleep(wait)
			if _, err := pw.Write(make([]byte, step)); err != nil {
				return
			}
		}
		_ = pw.Close()
	}()
	req, _ := http.NewRequest("POST", url+"/avatars/photo/upload", pr)
	req.Header.Set("Content-Type", "image/png")
	resp, err := http.DefaultClient.Do(req)
	pr.CloseWithError(io.EOF) // a stalled writer goroutine ends
	if err != nil {
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

// uploadServer is a real server over an avatar resource with a File field of 1000 bytes (image/png), and the file rows it makes.
func uploadServer(t *testing.T) (*httptest.Server, *rowCount) {
	t.Helper()
	avatar := model.Resource{Name: "avatar", Plural: "avatars", Fields: []model.Field{
		{Name: "photo", Type: model.File, MaxSize: 1000, Accept: []string{"image/png"}, Optional: true},
	}, Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	rs := model.Link([]model.Resource{avatar})
	st := testdb.NewStore(t, rs...)
	rows := &rowCount{FileStore: st.(model.FileStore), live: map[string]bool{}}
	h, err := Handler(rs, st, WithFiles(st.(model.FileStore).DefaultStorage(), rows))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(uploadAnswer.Get())) // the deadline limits (cli.go) sets at the start of a request
		h.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann"})))
	}))
	t.Cleanup(srv.Close)
	return srv, rows
}

// An upload that stalls longer than the idle time, or that trickles past the time the whole upload has, is cut with a 400 and leaves
// no row; one that stays under both finishes.
//
//testhygiene:serial writes uploadAnswer, package state other tests share; writes uploadIdle, package state other tests share; writes uploadRate, package state other tests share
func TestUploadDeadlines(t *testing.T) {
	t.Cleanup(func() { uploadIdle.Reset(); uploadRate.Reset() })
	uploadIdle.Set(300 * time.Millisecond)
	uploadRate.Set(1000) // the whole upload has 0.3 s and MaxSize/1000 s: 1.3 s here

	srv, rows := uploadServer(t)
	if got := postTrickle(t, srv.URL, 1, 10, 900*time.Millisecond); got != 400 {
		t.Errorf("a client that stalls past the idle time: %d, want 400", got)
	}
	if got := postTrickle(t, srv.URL, 100, 1, 50*time.Millisecond); got != 400 { // 1 byte per 50 ms for 5 s, cut at 1.3 s
		t.Errorf("a client that trickles past the whole time: %d, want 400", got)
	}
	if n := rows.rows(); n != 0 {
		t.Errorf("%d rows left by the cut uploads", n)
	}
	if got := postTrickle(t, srv.URL, 10, 20, 50*time.Millisecond); got != 201 { // slow, but a read every 50 ms and done in 0.5 s
		t.Errorf("a slow client under both limits: %d, want 201", got)
	}
	if n := rows.rows(); n != 1 {
		t.Errorf("%d rows after the finished upload, want 1", n)
	}
}

// The answer of a refused upload is written even when the body took longer than the time the answer is given: a 413 or a 400 found late
// reaches the client, not a broken connection.
//
//testhygiene:serial writes uploadAnswer, package state other tests share; writes uploadIdle, package state other tests share
func TestALateRefusalIsAnswered(t *testing.T) {
	t.Cleanup(func() { uploadIdle.Reset(); uploadAnswer.Reset() })
	uploadIdle.Set(600 * time.Millisecond)
	uploadAnswer.Set(200 * time.Millisecond)
	srv, rows := uploadServer(t)

	if got := postTrickle(t, srv.URL, 1, 500, 400*time.Millisecond); got != 413 { // 1100 bytes, the last 500 after the answer time
		t.Errorf("too much, found late: %d, want 413", got)
	}
	if got := postTrickle(t, srv.URL, 1, 10, 900*time.Millisecond); got != 400 { // cut at the idle time, after the answer time
		t.Errorf("a stall, found late: %d, want 400", got)
	}
	if n := rows.rows(); n != 0 {
		t.Errorf("%d rows left", n)
	}
}
