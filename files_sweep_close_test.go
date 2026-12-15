// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

type doomOne struct{ model.FileStore }

func (doomOne) DoomFiles(context.Context, time.Time, time.Time, int) ([]string, error) {
	return []string{"x"}, nil
}

func (doomOne) DeleteDoomed(_ context.Context, ids []string) ([]string, error) { return ids, nil }

// stuckStorage's Delete ignores its context and blocks until release is closed.
type stuckStorage struct {
	model.Storage
	in, release chan struct{}
}

func (s stuckStorage) Delete(context.Context, string) error {
	s.in <- struct{}{}
	<-s.release
	return nil
}

// TestCloseDoesNotWaitForeverForASweepStuckInDelete (18.30, D68): a Storage whose Delete ignores its context holds the sweep; Close waits
// handlerGrace for it, warns and returns.
func TestCloseDoesNotWaitForeverForASweepStuckInDelete(t *testing.T) {
	t.Parallel()
	tuneOf(t).handlerGrace.Set(100 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).handlerGrace.Set(0) })
	ctx, cancel := context.WithCancel(t.Context())
	purged := make(chan struct{})
	close(purged)
	st := stuckStorage{in: make(chan struct{}, 1), release: make(chan struct{})}
	t.Cleanup(func() { close(st.release) })
	a := &App{stopPurge: cancel, purged: purged, swept: make(chan struct{}), stopSettings: func() {}, stopOutbox: func() {}, closeStore: func() {}, tune: tuneOf(t)}
	go func() {
		defer close(a.swept)
		sweepFiles(ctx, doomOne{}, st, 0, time.Millisecond, io.Discard)
	}()
	<-st.in // the sweep is inside Delete
	done := make(chan struct{})
	go func() { a.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("Close did not return while the sweep was stuck in Delete")
	}
}
