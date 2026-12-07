// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
	"time"
)

// The cursor of a flow is the flow's, kept across versions, but a version never fires an instant that fell due before its own activation, whichever
// kind of trigger the version before it had (schedule, at, or neither).

// TestCursorNeverBeforeActivation: a schedule after an `at`, an `at` after a schedule, and an `at` after an event version in whose time a date fell due.
func TestCursorNeverBeforeActivation(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		t.Run("at then schedule", func(t *testing.T) {
			w := newAtWorld(t, mk)
			fid, _, began := w.atFlow("at-schedule", "due_at", "")
			w.rewind(fid, began.Add(-3*time.Hour)) // the last scan was three hours ago: a due hour lies before the next version
			v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+hourly+`}`)
			w.setNow(time.Now())
			w.activateVersion(v2)
			time.Sleep(idle) // the row of the app
			w.fired(v2)
			if got := w.keys(fid); len(got) != 0 {
				t.Fatalf("runs %v of an instant before the activation", got)
			}
		})
		t.Run("schedule then at", func(t *testing.T) {
			w := newAtWorld(t, mk)
			fid, _, began := w.scheduled("schedule-at", hourly)
			activate(t, w.app, "", Receipt{}, invoiceRows(fid))
			w.rewind(fid, began.Add(-48*time.Hour))
			w.invoice("due_at", time.Now().Add(-24*time.Hour), "") // due a day before the activation, after the cursor
			v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(atTrigger("due_at", ""), "1h")+`}`)
			w.setNow(time.Now())
			w.activateVersion(v2)
			time.Sleep(idle)
			w.fired(v2)
			if got := w.keys(fid); len(got) != 0 {
				t.Fatalf("runs %v of a date before the activation", got)
			}
		})
		t.Run("at event at", func(t *testing.T) {
			w := newAtWorld(t, mk)
			fid, _, _ := w.atFlow("at-event-at", "due_at", "")
			v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
			w.activateVersion(v2)                                            // no scan, and the cursor stays where the first version left it
			fell := w.invoice("due_at", time.Now(), "")                      // falls due while the event version is in force
			after := w.invoice("due_at", time.Now().Add(30*time.Second), "") // the control: due after the next activation
			v3 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(atTrigger("due_at", ""), "1h")+`}`)
			w.setNow(time.Now().Add(time.Minute))
			w.activateVersion(v3)
			time.Sleep(idle)
			w.fired(v3)
			if got := w.keys(fid); len(got) != 1 || !strings.Contains(got[0], after) {
				t.Fatalf("runs %v: want one for %s alone, none for %s", got, after, fell)
			}
		})
	})
}
