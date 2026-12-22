// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
)

// The cursor of an `at` scan is its version's (a schedule keeps none: its runs are its record), but a version never fires an instant that fell due before its
// own latest activation, whichever kind of trigger the version before it had (schedule, at, or neither) and wherever its own cursor was left.

// TestCursorNeverBeforeActivation: a schedule after an `at` (the cursor the `at` left lies before the activation and a schedule does not read it), an `at`
// whose cursor is older than its activation (as a scan of an earlier activation left it), and an `at` after an event version in whose time a date fell due.
func TestCursorNeverBeforeActivation(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		t.Run("at then schedule", func(t *testing.T) {
			w := newAtWorld(t, mk)
			fid, v1, began := w.atFlow("at-schedule", "due_at", "")
			w.rewind(v1, began.Add(-3*time.Hour)) // the last scan was three hours ago: a due hour lies before the next version
			v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+hourly+`}`)
			w.setNow(time.Now())
			w.activateVersion(v2)
			w.quiet() // the row of the app is delivered
			w.fired(v2)
			if got := w.keys(fid); len(got) != 0 {
				t.Fatalf("runs %v of an instant before the activation", got)
			}
		})
		t.Run("schedule then at", func(t *testing.T) {
			w := newAtWorld(t, mk)
			fid, _, began := w.scheduled("schedule-at", hourly)
			activate(t, w.app, "", Receipt{}, invoiceRows(fid))
			w.invoice("due_at", time.Now().Add(-24*time.Hour), "") // due a day before the activation
			v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(atTrigger("due_at", ""), "1h")+`}`)
			w.setNow(time.Now())
			w.activateVersion(v2)
			w.quiet()
			w.rewind(v2, began.Add(-48*time.Hour)) // a cursor an earlier scan of the version left, two days back, after the date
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
			w.quiet()
			w.fired(v3)
			if got := w.keys(fid); len(got) != 1 || !strings.Contains(got[0], after) {
				t.Fatalf("runs %v: want one for %s alone, none for %s", got, after, fell)
			}
		})
	})
}

// deliver is the delivery of the row of the version's schedule or scan, as a runner does it, for the activation made at `at`.
func (w *flowWorld) deliver(vid string, at time.Time) error {
	w.t.Helper()
	r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(w.t.Context()), API: w.app.engineAPI}
	_, v := w.call("GET", "/flow_versions/"+vid, "")
	return r.Fire(Event{RecordID: driver.Str(v, "flow_id"), At: at}, vid)
}

// scanAt is the delivery of the row of the version's scan for the activation made at `at`: the row stays, so it answers RetryAt.
func (w *flowWorld) scanAt(vid string, at time.Time) {
	w.t.Helper()
	if err := w.deliver(vid, at); err == nil {
		w.t.Fatal("a scan answers RetryAt")
	}
}

// activatedAt is the activated_at of the flow of the version, as its api answers it: the instant of the last activation (RT98: the pointer is the
// flow's, so is the stamp; a test asks it of the version in force).
func (w *flowWorld) activatedAt(vid string) time.Time {
	w.t.Helper()
	_, v := w.call("GET", "/flow_versions/"+vid, "")
	_, f := w.call("GET", "/flows/"+driver.Str(v, "flow_id"), "")
	at, err := time.Parse(time.RFC3339Nano, driver.Str(f, fl.FieldActivatedAt))
	if err != nil {
		w.t.Fatalf("the flow of the version %s has no activated_at: %v", vid, f)
	}
	return at
}

// TestActivatedAtIsTheActivation: every activation stamps the flow with the instant of the move, which is the At of the row it leaves; no client writes it.
func TestActivatedAtIsTheActivation(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, v1, began := w.atFlow("stamp", "due_at", "") // began is the cursor the app's own delivery of the row set: its At is not before the stamp
		if got := w.activatedAt(v1); !got.Equal(began) {
			t.Errorf("activated_at %s, the row's At %s", got, began)
		}
		_, f := w.call("GET", "/flows/"+fid, "")
		// the flow is a record of its own now: its updated_at is the instant of its latest write, which is the activation's or later
		// (one clock, z0.At, in two fields: the activation writes both from the one request instant, so >= is right)
		if upd, err := time.Parse(time.RFC3339Nano, driver.Str(f, "updated_at")); err != nil || upd.Before(w.activatedAt(v1)) {
			t.Errorf("updated_at %v is before activated_at %v (%v)", f["updated_at"], f[fl.FieldActivatedAt], err)
		}
		if code, m := w.call("POST", "/flows", `{"name":"stamped","activated_at":"2020-01-01T00:00:00Z"}`); code != 400 || !strings.Contains(toJSON(m["errors"]), "generated") {
			t.Fatalf("a flow written with an activated_at: %d %v, want 400 generated", code, m)
		}
		code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
		if code != 201 || m[fl.FieldActivatedAt] != nil {
			t.Fatalf("a draft: %d %v", code, m)
		}
		v2 := driver.Str(m, "id")
		w.activateVersion(v2)
		at2 := w.activatedAt(v2)
		if !at2.After(began) {
			t.Errorf("v2: %s is not after %s", at2, began)
		}
		w.activateVersion(v1) // activated again over v2: the stamp is the new activation
		if got := w.activatedAt(v1); !got.After(at2) {
			t.Errorf("activated again: %s is not after %s", got, at2)
		}
	})
}

// TestPatchActivatedAtIsGenerated: a PATCH that names activated_at is 400 generated, and the stamp stays.
func TestPatchActivatedAtIsGenerated(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, v1, began := w.atFlow("stamp", "due_at", "")
		code, _, b := hdo(t, "PATCH", w.base+"/flows/"+fid, `{"activated_at":"2020-01-01T00:00:00Z"}`, "If-Match", w.etag("/flows/"+fid), "Content-Type", "application/merge-patch+json")
		if code != 400 || !strings.Contains(b, "generated") {
			t.Errorf("patch of activated_at: %d %s, want 400 generated", code, b)
		}
		if got := w.activatedAt(v1); !got.Equal(began) {
			t.Errorf("a client moved activated_at to %s", got)
		}
	})
}

// TestADueBeforeTheActivationIsRefused: the create of the run of a date before the activation of the version in force is 422 before_activation, and of
// a schedule's instant before the start of the flow's schedule (here the activation) 422 before_start, whichever row brings it; the first due
// instant after it is made.
func TestADueBeforeTheActivationIsRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		create := func(body string) (int, string) {
			code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs", body)
			return code, b
		}
		sid, sv, began := w.scheduled("before-s", hourly)
		act := w.activatedAt(sv)
		body := func(due time.Time) string {
			return `{"flow_id":"` + sid + `","flow_version_id":"` + sv + `","trigger_key":"` + scheduleKey(sid, due) + `"}`
		}
		if code, b := create(body(act.Add(-time.Hour))); code != 422 || !strings.Contains(b, "before_start") {
			t.Errorf("a schedule's instant an hour before the activation: %d %s", code, b)
		}
		if code, b := create(body(hourAfter(began))); code != 201 {
			t.Errorf("the next instant after the activation: %d %s", code, b)
		}
		fid, vid, abegan := w.atFlow("before-at", "due_at", "")
		rec := w.invoice("due_at", abegan.Add(time.Hour), "")
		at := func(due time.Time) string {
			return `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","record_id":"` + rec + `","trigger_key":"` + fl.AtKey(fid, rec, due) + `"}`
		}
		if code, b := create(at(w.activatedAt(vid).Add(-time.Hour))); code != 422 || !strings.Contains(b, "before_activation") {
			t.Errorf("a date an hour before the activation: %d %s", code, b)
		}
		if code, b := create(at(abegan.Add(time.Hour))); code != 201 {
			t.Errorf("a date an hour after it: %d %s", code, b)
		}
	})
}

// TestAVersionActivatedAgainIgnoresItsEarlierRow: v1 is retired by v2 and activated again; the row its first activation left is still alive and delivered
// late. It ends without a run (a date or a schedule instant that fell due while v1 was retired is not v1's), and the row of the second activation goes on.
func TestAVersionActivatedAgainIgnoresItsEarlierRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		t.Run("at", func(t *testing.T) { // a rollback within the poll time
			w := newAtWorld(t, mk)
			fid, v1, began := w.atFlow("react", "due_at", "")
			w.setNow(time.Now())
			w.scanAt(v1, began) // the last scan of v1 before the flip
			v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
			w.activateVersion(v2)
			due := time.Now().Add(300 * time.Millisecond)
			fell := w.invoice("due_at", due, "") // due while v2 is in force
			waitUntil(t, due)
			w.setNow(time.Now())
			w.activateVersion(v1) // rolled back
			w.quiet()
			w.setNow(time.Now().Add(time.Second))
			if err := w.deliver(v1, began); err != nil { // the row of the first activation, delivered after the flip
				t.Errorf("the earlier row answered %v, want it done", err)
			}
			if got := w.keys(fid); len(got) != 0 {
				t.Fatalf("runs %v; %s fell due while v1 was retired, before its second activation", got, fell)
			}
			after := w.invoice("due_at", time.Now().Add(30*time.Second), "") // the control: due after the second activation, by the row of that activation
			w.setNow(time.Now().Add(time.Minute))
			w.scanAt(v1, w.activatedAt(v1))
			if got := w.keys(fid); len(got) != 1 || !strings.Contains(got[0], after) {
				t.Fatalf("runs %v: want one for %s alone, none for %s", got, after, fell)
			}
		})
		t.Run("schedule", func(t *testing.T) { // a delivery that crosses the flip
			const everyMinute = `{"trigger":{"schedule":{"every":"1m"}},"steps":[{"stepId":"hold","delay":"1h"}]}`
			w := newFlowWorld(t, mk)
			fid, v1, began := w.scheduled("react-s", everyMinute)
			v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
			w.activateVersion(v2)
			m := began.UTC().Truncate(time.Minute).Add(time.Minute)
			w.setNow(time.Now())
			w.activateVersion(v1)
			w.quiet()
			w.setNow(m.Add(time.Second))                 // the test clock passes the next due instant: the row of the first activation, delivered late, must not fire it
			if err := w.deliver(v1, began); err != nil { // the row of the first activation, delivered late
				t.Errorf("the earlier row answered %v, want it done", err)
			}
			if got := w.keys(fid); len(got) != 0 {
				t.Fatalf("runs %v; %s fell due while v1 was retired, before its second activation", got, m)
			}
		})
	})
}

// TestAWriteBehindTheCursorRunsFromItsRow: the engine's clock two seconds ahead of the database's puts the cursor and the reach ahead of a record
// written after the scan, due before them; the row of the write finds its date under the reach and makes the run, which no later scan lists.
func TestAWriteBehindTheCursorRunsFromItsRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("skew", "due_at", "")
		w.setNow(time.Now().Add(2 * time.Second))
		w.scanAt(vid, began)                     // the cursor is the engine's clock: 2 s past the database's
		a := w.invoice("due_at", time.Now(), "") // due after the activation and before the cursor, written after the scan
		w.setNow(time.Now().Add(3 * time.Second))
		w.scanAt(vid, began)
		w.waitRuns(fid, 1)
		if got := w.keys(fid); len(got) != 1 || !strings.Contains(got[0], a) {
			t.Fatalf("runs %v, want one for %s", got, a)
		}
	})
}
