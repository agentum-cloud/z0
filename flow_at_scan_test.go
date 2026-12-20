// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The scan state of an `at` version is its own row (story W5-D, M1): a pass writes no row that the Match of a write reads, so it aborts no write that is open
// across it, and a pass of a version that was retired moves nothing of the version that replaced it.

// TestAPassAbortsNoOpenWrite (T11): a write of the watched resource that began after the activation and is open across a pass is run once, whatever its
// date: one 30 days ahead is in no window (tagged, no run), one inside the window of the pass has its run from its row, and a write held past the write
// budget still commits (it was told 503 when the pass aborted it).
func TestAPassAbortsNoOpenWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct {
			name  string
			n     int           // the date: the n-th due instant of the world
			retry bool          // the write is run again for a minute
			held  time.Duration // how long the write stays open after the pass
			run   bool          // it has a run, from its row
		}{
			{"a date 30 days ahead", 28, true, 0, false},
			{"a date inside the window, held past the write budget", 0, false, 3 * time.Second, true},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newAtWorld(t, mk)
				fid, vid, began := w.atFlow("open", "due_at", "")
				d := atDue(began, c.n)
				tries, release := w.heldAt(d, c.retry)
				w.setNow(atDue(began, 0).Add(time.Hour))
				w.fired(vid) // one pass while the write is open
				time.Sleep(c.held)
				rec, err := release()
				if err != nil || tries.Load() != 1 {
					t.Fatalf("the write: %d tries, error %v, want 1 try and none", tries.Load(), err)
				}
				var want []string
				if c.run {
					w.waitRuns(fid, 1)
					want = []string{fl.AtKey(fid, rec, d)}
				}
				w.quiet()
				if got := w.keys(fid); len(got) != len(want) || len(want) == 1 && got[0] != want[0] {
					t.Fatalf("runs %v, want %v", got, want)
				}
			})
		}
	})
}

// TestAtCriteriaJudgedAtTheDue (L1): the criteria of a date are judged at the due on both paths: a criterion on the instant of the judgement that holds at the
// due and not an hour later makes its run from a scan that lists the record an hour after it.
func TestAtCriteriaJudgedAtTheDue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		// the date field is 9 hours before the due: it is later than "now - 9h30m" at the due, and not an hour after it
		fid, vid, began := w.atFlow("at-the-due", "due_at", `,"criteria":{"field":"$input.due_at","gt":{"now":"-9h30m"}}`)
		d := atDue(began, 0)
		rec := w.invoice("due_at", d, "")
		w.setNow(d.Add(time.Hour))
		w.fired(vid)
		if got, want := w.keys(fid), []string{fl.AtKey(fid, rec, d)}; len(got) != 1 || got[0] != want[0] {
			t.Fatalf("runs %v, want %v", got, want)
		}
	})
}

// TestARetiredPassMovesNoNewCursor (L2): a pass of v1 that is held after its page while v2 is activated moves nothing of v2's scan when it ends: a record due in
// (the activation of v2, the pass's instant], written after v2 is in force, has its run from v2's scan (the delivery of its own row is held, so the scan alone
// can make it).
func TestARetiredPassMovesNoNewCursor(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, v1, began := w.atFlow("retired-pass", "due_at", "")
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(atTrigger("due_at", ""), "1h")+`}`)
		paged, gate, rows := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var first, held atomic.Bool
		openGate, openRows := sync.OnceFunc(func() { close(gate) }), sync.OnceFunc(func() { close(rows) })
		t.Cleanup(func() { openGate(); openRows() })
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			switch {
			case tappedScan(r) && r.Method == http.MethodGet && r.URL.Path == "/receipts" && first.CompareAndSwap(false, true):
				next.ServeHTTP(rw, r)
				close(paged) // the pass of v1 is held after its page
				<-gate
				return
			case held.Load() && !tappedScan(r) && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/flow_versions/"):
				<-rows // the delivery of a row of a write waits
			}
			next.ServeHTTP(rw, r)
		})
		now1 := atDue(began, 5)
		w.setNow(now1)
		done := make(chan error, 1)
		go func() { done <- w.scanMarked(v1) }()
		<-paged
		w.setNow(time.Now().Add(-time.Hour)) // the activation of v2 leaves a row that scans nothing
		w.activateVersion(v2)
		w.quiet()
		held.Store(true)
		d := atDue(began, 0)
		rec := w.invoice("due_at", d, "") // after v2 is in force, due after its activation and before the instant of the pass of v1
		openGate()                        // the pass of v1, retired, ends
		var wait *outbox.WaitError
		if err := <-done; !errors.As(err, &wait) {
			t.Fatalf("the pass of v1 answered %v, want RetryAt", err)
		}
		w.setNow(now1.Add(time.Hour))
		w.fired(v2)
		if got, want := w.keys(fid), []string{fl.AtKey(fid, rec, d)}; len(got) != 1 || got[0] != want[0] {
			t.Fatalf("runs %v, want %v: the retired pass moved the cursor of v2", got, want)
		}
	})
}

// TestAScannedVersionIsDeletedWithItsRow (D1): a version that was scanned and is retired is deleted (204) and its scan row goes with it (the edge is a
// cascade); a client's delete of the scan row of a version that is not gone stays refused, though the table of the resource lets every request through.
func TestAScannedVersionIsDeletedWithItsRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, v1, began := w.atFlow("scanned-then-deleted", "due_at", "")
		w.setNow(atDue(began, 0).Add(time.Hour))
		w.fired(v1) // one pass: the row of v1 exists
		row := w.scanOf(fid)
		path := "/flow_scans/" + driver.Str(row, "id")
		if row == nil {
			t.Fatal("the pass left no scan row")
		}
		if code, _, b := hdo(t, http.MethodDelete, w.base+path, "", "If-Match", w.etag(path)); code < 400 || code >= 500 {
			t.Fatalf("a client deleted the scan row of a version in force: %d %s", code, b)
		}
		if w.scanOf(fid) == nil {
			t.Fatal("the scan row of a version in force is gone")
		}
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(atTrigger("due_at", ""), "1h")+`}`)
		w.activateVersion(v2) // v1 is retired
		w.quiet()
		if code, _, b := hdo(t, http.MethodDelete, w.base+path, "", "If-Match", w.etag(path)); code < 400 || code >= 500 {
			t.Fatalf("a client deleted the scan row of a retired version that is still there: %d %s", code, b)
		}
		vpath := "/flow_versions/" + v1
		if code, _, b := hdo(t, http.MethodDelete, w.base+vpath, "", "If-Match", w.etag(vpath)); code != http.StatusNoContent {
			t.Fatalf("the delete of the retired, scanned version: %d %s, want 204", code, b)
		}
		if code, m := w.call("GET", "/flow_scans?flow_version_id="+v1, ""); code != 200 || len(m["items"].([]any)) != 0 {
			t.Fatalf("the scan row of the deleted version: %d %v, want none", code, m)
		}
	})
}

// TestAContentionIsRetriedNeverDone (L4): a create of a run that answers 409 contention (it could not be serialized in its budget) is made again, for an
// event trigger and for a schedule instant, as it is for a date; it is never taken for a run that exists.
func TestAContentionIsRetriedNeverDone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		contend := func(t *testing.T) { // the first create of a run is a contention
			var n atomic.Int32
			tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/flow_runs" && n.Add(1) == 1 {
					rw.Header().Set("Content-Type", "application/problem+json")
					rw.WriteHeader(http.StatusConflict)
					_, _ = rw.Write([]byte(`{"code":"contention"}`))
					return
				}
				next.ServeHTTP(rw, r)
			})
		}
		t.Run("an event trigger", func(t *testing.T) {
			w := newFlowWorld(t, mk)
			contend(t)
			fid, vid := w.flow("contended-event", trigDef(`{"type":"refund.create"}`, "1h"))
			w.rows(fid)
			w.activateVersion(vid)
			rec := w.make("/refunds", `{"amount":7}`)
			if runs := w.waitRuns(fid, 1); runs[0]["record_id"] != rec {
				t.Fatalf("the run: %v", runs[0])
			}
		})
		t.Run("a schedule instant", func(t *testing.T) {
			w := newFlowWorld(t, mk)
			fid, vid, began := w.scheduled("contended-schedule", hourly)
			contend(t)
			due := hourAfter(began)
			w.setNow(due.Add(time.Second))
			var wait *outbox.WaitError
			r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.flow.Tapped(w.app.engineAPI)} // the delivery through the tap
			if err := r.Fire(Event{RecordID: fid, At: w.activatedAt(vid)}, vid); !errors.As(err, &wait) || wait.At.After(time.Now().Add(time.Minute)) {
				t.Fatalf("the delivery answered %v, want RetryAt in a poll, not at the next instant", err)
			}
			w.fired(vid)
			if got := w.keys(fid); len(got) != 1 || got[0] != scheduleKey(fid, due) {
				t.Fatalf("runs %v, want one for %s", got, due)
			}
		})
	})
}
