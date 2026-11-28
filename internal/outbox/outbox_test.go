// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package outbox_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// terminates: Run delivers what is written while it runs, and returns once its context is done.
func TestRunDeliversAndStops(t *testing.T) {
	s := memstore.New()
	var got atomic.Int32
	r := outbox.New(s, func(context.Context, model.Message) error { got.Add(1); return nil })
	r.Poll = time.Millisecond
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	if err := s.Do(ctx, func(tx model.Tx) error {
		for range 3 {
			if err := tx.Enqueue(model.Message{ID: model.NewID(), Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); got.Load() < 3 && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
	if got.Load() != 3 {
		t.Errorf("%d deliveries, want 3", got.Load())
	}
}
