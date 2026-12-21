// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/outbox"
)

// A pass of an `at` scan ends at the next due the flow reads, never later than now + P; a write whose due comes within P and before any pass
// reached it has its own row come back at the due, which makes a pass then.

// retryIn is how long after now the RetryAt of err is; it fails the test unless err is one.
func retryIn(t *testing.T, err error) time.Duration {
	t.Helper()
	var wait *outbox.WaitError
	if !errors.As(err, &wait) {
		t.Fatalf("answered %v, want RetryAt", err)
	}
	return time.Until(wait.At)
}

// near says d is within two seconds below want: a RetryAt is now plus a duration, read a moment after it was made.
func near(d, want time.Duration) bool { return d <= want && d > want-2*time.Second }

// dueRow is one delivery of the row a write of the record rec left for the `at` version vid (tag due:<vid>).
func (w *flowWorld) dueRow(vid, rec string) error {
	return w.app.flow.Deliver(w.app.carry(w.t.Context()), w.app.engineAPI, Event{ID: "due-" + rec, Resource: "receipt", RecordID: rec, Tags: []string{"due:" + vid}})
}

// TestAtNextDuePhantomCoveredByClamp (19.5 (a); Lean FlowAt.cursor_covered, due_attempted): a pass answers RetryAt(min(next due, now + P)). Its
// read of the next due is at READ COMMITTED and allows one anomaly, a phantom earlier due: a record written after the read, due before the pass's
// RetryAt. Its run comes from the pass at the clamp, once by the key of its instant; its own row asks for its due, and a later delivery makes
// nothing again. A due that has come with no pass past it makes a pass from the record's own row.
func TestAtNextDuePhantomCoveredByClamp(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = 5 * time.Minute
		tuneOf(t).FlowWaitPoll.Set(p)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("next", "due_at", "")
		at := atDue(began, 0)
		next := w.invoice("due_at", at.Add(-2*time.Minute), "")
		w.setNow(at.Add(-10 * time.Minute))
		if d := retryIn(t, w.fire(vid)); !near(d, p) { // nothing due in (T-10m, T-5m]
			t.Errorf("a pass with no due within P asks again in %v, want P", d)
		}
		if err := w.dueRow(vid, next); err != nil { // due after now + P: a pass before it reads it as its next due
			t.Errorf("the row of a due past P: %v, want it ended", err)
		}
		phantom := w.invoice("due_at", at.Add(-8*time.Minute), "") // after the pass's read, due before its RetryAt
		if d := retryIn(t, w.dueRow(vid, phantom)); !near(d, 2*time.Minute) {
			t.Errorf("the phantom's own row asks again in %v, want at its due, 2m", d)
		}
		w.setNow(at.Add(-5 * time.Minute)) // the clamp
		if d := retryIn(t, w.fire(vid)); !near(d, 3*time.Minute) {
			t.Errorf("a pass with a due 3m ahead asks again in %v, want 3m", d)
		}
		want := atKeys(fid, map[string]time.Time{phantom: at.Add(-8 * time.Minute)})
		if got := w.keys(fid); !slices.Equal(got, want) {
			t.Fatalf("runs %v, want the phantom's alone %v", got, want)
		}
		if err := w.dueRow(vid, phantom); err != nil {
			t.Errorf("the phantom's row after its run: %v", err)
		}
		w.setNow(at.Add(-time.Minute)) // next is due, and no pass reached it: its own row makes one
		if err := w.dueRow(vid, next); !errors.As(err, new(*outbox.WaitError)) {
			t.Errorf("the row of a due that has come: %v, want RetryAt", err)
		}
		want = atKeys(fid, map[string]time.Time{phantom: at.Add(-8 * time.Minute), next: at.Add(-2 * time.Minute)})
		if got := w.keys(fid); !slices.Equal(got, want) {
			t.Errorf("runs %v, want %v", got, want)
		}
	})
}

// Alarm is a resource whose date is Sort(): the read of its next due is its one earliest row.
type Alarm struct{ Schema }

func (Alarm) Fields() []Field { return []Field{Time("due_at").Filter().Sort()} }

func init() { rowsOf[reflect.TypeOf(Alarm{})] = "[" + allowRow + "]" }

// TestAtNextDueOnePage (19.5 (a), M2): the read of the next due is one page of the records due within P, whoever writes how many. On a Sort()
// field it is the earliest row (sort, limit 1), so the earliest due, made last behind a full page, is the RetryAt. On a field that is not Sort()
// (a list is in the order the records were made) it is the earliest of the first page alone: the earliest due, on the second page, is not read,
// and the pass comes at the first page's due, late but never later than now + P.
func TestAtNextDueOnePage(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(5 * time.Minute)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := worldOf(t, mk, []Interface{Refund{}, Receipt{}, Alarm{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		_, plain, began := w.atFlow("page", "due_at", "")
		fid, sorted := w.flow("sorted", trigDef(`{"at":{"resource":"alarm","field":"due_at","offset":"9h"}}`, "1h"))
		activate(w.t, w.app, "", Alarm{}, invoiceRows(fid))
		w.rows(fid)
		w.atActivate(fid, sorted)
		at := atDue(began, 0)
		for range 200 {
			w.invoice("due_at", at.Add(-time.Minute), "")
			w.make("/alarms", `{"due_at":"`+stored("due_at", at.Add(-time.Minute))+`"}`)
		}
		w.invoice("due_at", at.Add(-4*time.Minute), "")
		w.make("/alarms", `{"due_at":"`+stored("due_at", at.Add(-4*time.Minute))+`"}`)
		w.setNow(at.Add(-5 * time.Minute))
		if d := retryIn(t, w.fire(sorted)); !near(d, time.Minute) {
			t.Errorf("the pass of a Sort() field asks again in %v, want the earliest due's 1m", d)
		}
		if d := retryIn(t, w.fire(plain)); !near(d, 4*time.Minute) {
			t.Errorf("the pass of a field that is not Sort() asks again in %v, want the first page's 4m", d)
		}
	})
}

// TestAtDateOnTimeWithPFiveMinutes (19.5 acceptance): with P at five minutes, a date 30 s ahead runs within seconds of it: one written before the
// pass, which reads it as its next due, and one written after it, whose own row comes back at its due and makes a pass.
func TestAtDateOnTimeWithPFiveMinutes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(5 * time.Minute)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newAtWorld(t, mk)
		fid, vid := w.atSetup("ontime", atTrigger("due_at", ""))
		due := time.Now().Add(30 * time.Second).UTC().Truncate(time.Millisecond)
		dues := map[string]time.Time{w.invoice("due_at", due, ""): due}
		w.activateVersion(vid)
		w.cursorOf(fid) // the activation's pass is done
		dues[w.invoice("due_at", due.Add(2*time.Second), "")] = due.Add(2 * time.Second)
		for _, run := range w.waitRuns(fid, 2) {
			made := instantOf(t, run, "created_at")
			if late := made.Sub(dues[run["record_id"].(string)]); late < 0 || late > 5*time.Second*raceScale {
				t.Errorf("the run of %v was made %v after its due: P is five minutes", run["record_id"], late)
			}
		}
	})
}
