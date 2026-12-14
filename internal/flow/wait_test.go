// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestDeadlineThatIsNoInstant: a deadline that reads a value that is no instant (a word, a number, an empty text, a null) is the refused create
// wait_deadline_invalid, whether the definition names a literal or a field of the run's input; one that is an instant is kept.
func TestDeadlineThatIsNoInstant(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	timeout := func(context.Context) time.Duration { return time.Hour }
	for _, c := range []struct {
		ref   string
		input any
		ok    bool
	}{
		{"$input.when", "tomorrow", false}, {"$input.when", 5.0, false}, {"$input.when", "", false}, {"$input.when", nil, false},
		{"soon", nil, false}, {"2026-12-06", nil, false},
		{"$input.when", "2026-12-06T13:00:00Z", true}, {"2026-12-06T14:00:00Z", nil, true},
	} {
		run := map[string]any{"input": map[string]any{"when": c.input}}
		end, kind, err := endOf(t.Context(), at, run, &WaitFor{Deadline: c.ref}, timeout)
		var fault model.FieldError
		switch {
		case c.ok && (err != nil || kind != DeadlineInstant || !end.After(at)):
			t.Errorf("%v from %s: %v %v %v", c.input, c.ref, end, kind, err)
		case !c.ok && (!errors.As(err, &fault) || fault.Code != IncidentWaitDeadlineInvalid):
			t.Errorf("%v from %s was taken as an instant: %v %v", c.input, c.ref, end, err)
		}
	}
}

// TestDeadlineCappedAt90Days: a wait lasts the timeout it was given from the instant it is registered, and never more than 90 days: a timeout past
// the cap (a definition saved before the cap, or a setting changed) is cut to it, not refused. The save refuses a longer one (TestWaitSaveChecks).
func TestDeadlineCappedAt90Days(t *testing.T) {
	t.Parallel()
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
