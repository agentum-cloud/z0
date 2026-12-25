// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

// G7 P2a: the Prune of a plugin is called by the hourly loop of the app (the one that purges the Idempotency-Keys), on every tick, with the context of
// the app, and an error of one plugin neither stops the loop nor the Prune of the next.
func TestAPluginsPruneRunsOnEveryTickAndItsErrorStopsNothing(t *testing.T) {
	t.Parallel()
	tuneOf(t).purgeEvery.Set(5 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0) })
	var failing, healthy, ofApp atomic.Int32
	_, one := WithPlugin(Plugin{Name: "pruner_a", Prune: func(ctx context.Context) error {
		failing.Add(1)
		if a, _ := ctx.Value(appKey{}).(*App); a != nil {
			ofApp.Add(1)
		}
		return errors.New("the job failed")
	}})
	_, two := WithPlugin(Plugin{Name: "pruner_b", Prune: func(context.Context) error { healthy.Add(1); return nil }})
	if _, err := pgNew(t, []Interface{Lobby{}, Mailing{}}, one, two); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(pgtest.Patience)
	for failing.Load() < 3 || healthy.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("after %v the jobs ran %d and %d times: a failing job must neither stop the loop nor the next job", pgtest.Patience, failing.Load(), healthy.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if failing.Load() != ofApp.Load() {
		t.Errorf("%d of %d calls had the context of the app", ofApp.Load(), failing.Load())
	}
}

// A plugin with no Prune adds no job, and an app without a plugin runs the loop as before.
func TestAPluginWithNoPruneAddsNoJob(t *testing.T) {
	t.Parallel()
	_, plain := WithPlugin(Plugin{Name: "pruneless"})
	c := newConfig([]Option{plain})
	if len(c.prunes) != 0 {
		t.Errorf("%d jobs for a plugin that gave none", len(c.prunes))
	}
	_, withJob := WithPlugin(Plugin{Name: "pruner", Prune: func(context.Context) error { return nil }})
	if c = newConfig([]Option{plain, withJob}); len(c.prunes) != 1 || c.prunes[0].name != "pruner" {
		t.Errorf("jobs %+v, want one named pruner", c.prunes)
	}
}
