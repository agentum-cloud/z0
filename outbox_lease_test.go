// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *syncLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheLeaseWarningNamesTheHandler(t *testing.T) {
	var lg syncLog
	oldLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lg, nil)))
	defer slog.SetDefault(oldLog)
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "slow_charge") // one heartbeat for the two apps of one store
	var calls atomic.Int32
	old := tuneOf(t).tuneOutbox.Load()
	tune(t, func(r *outbox.Runner) { r.Lease, r.Poll = 200*time.Millisecond, 20*time.Millisecond })
	defer tuneOf(t).tuneOutbox.Store(old)
	c := config{tune: tuneOf(t)}
	c.handlers = []Handler{{Name: "slow_charge", Func: func(ctx context.Context, _ http.Handler, _ Event) error {
		if calls.Add(1) == 1 {
			for end := time.Now().Add(pgtest.Patience); calls.Load() < 2 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			} // outlives the lease: until the other runner takes the message (the bound only ends a broken run)
			return ctx.Err()
		}
		return nil
	}}}
	stopA := startOutbox(s, nil, c, nil)
	defer stopA()
	if err := s.Do(context.Background(), func(tx model.Tx) error {
		return tx.EnqueueAll([]model.Message{model.Message{ID: model.NewID(), Handler: "slow_charge", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}})
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	stopB := startOutbox(s, nil, c, nil)
	defer stopB()
	// The wait outlasts the handler's own bound, so a slow second runner under load still gives the warning before the wait ends.
	for end := time.Now().Add(pgtest.Patience); !strings.Contains(lg.String(), "lease ended") && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	var warn string // the line of the warning itself: the "delivery failed" line of the other runner names the handler too
	for _, l := range strings.Split(lg.String(), "\n") {
		if strings.Contains(l, "lease ended") {
			warn = l
		}
	}
	if !strings.Contains(warn, `err="handler slow_charge: context deadline exceeded"`) {
		t.Errorf("the lease warning does not name the handler and its error: %q", warn)
	}
}
