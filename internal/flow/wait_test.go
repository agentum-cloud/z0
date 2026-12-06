// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"testing"
	"time"
)

// TestDeadlineCappedAt90Days: a wait lasts the timeout it was given from the instant it is registered, and never more than 90 days: a timeout past
// the cap (a definition saved before the cap, or a setting changed) is cut to it, not refused. The save refuses a longer one (TestWaitSaveChecks).
func TestDeadlineCappedAt90Days(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ timeout, want time.Duration }{
		{72 * time.Hour, 72 * time.Hour},
		{90 * 24 * time.Hour, 90 * 24 * time.Hour},
		{91 * 24 * time.Hour, 90 * 24 * time.Hour},
		{10000 * time.Hour, 90 * 24 * time.Hour},
	} {
		if got := deadlineOf(at, c.timeout); !got.Equal(at.Add(c.want)) {
			t.Errorf("timeout %v: deadline %v, want %v after", c.timeout, got, c.want)
		}
	}
}
