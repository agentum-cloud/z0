// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"testing"
	"time"
)

// TestTheNextLookIsAPollAway: a waiting run looks at its wait again at the earlier of its deadline and now + P, where P is the test's seam when
// it is set, else the setting the host reads. The flow tests of the root run with the seam set, so this is where the setting's P is seen.
func TestTheNextLookIsAPollAway(t *testing.T) {
	t.Parallel()
	r := &Runner{Engine: &Engine{Tune: new(Tuning), Host: Host{WaitPoll: func(context.Context) time.Duration { return time.Hour }}}, Ctx: t.Context()}
	deadline := func(d time.Duration) map[string]any {
		return map[string]any{"deadline": time.Now().Add(d).UTC().Format(time.RFC3339Nano)}
	}
	within := func(name string, w map[string]any, lo, hi time.Duration) {
		t.Helper()
		if d := time.Until(r.nextLook(w)); d < lo || d > hi {
			t.Errorf("%s: the next look is in %v, want between %v and %v", name, d, lo, hi)
		}
	}
	within("the setting's P", deadline(48*time.Hour), 59*time.Minute, time.Hour)
	within("the deadline first", deadline(time.Minute), 50*time.Second, time.Minute)
	r.Engine.Tune.FlowWaitPoll.Set(5 * time.Minute)
	within("the seam's P", deadline(48*time.Hour), 4*time.Minute, 5*time.Minute)
}
