// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// A version whose trigger has `schedule` makes one run for each due instant of its flow, whichever version is in force, whichever runner
// asks and however late it asks; a window that was missed runs once; a version that is no longer in force ends its schedule.

const hourly = `{"trigger":{"schedule":{"every":"1h"}},"steps":[{"stepId":"hold","delay":"1h"}]}`

// setNow is the clock the schedules of the world's app are due by.
func (w *flowWorld) setNow(t time.Time) {
	f := func() time.Time { return t }
	w.app.flow.Clock.Store(&f)
}

// scheduled makes a flow of the definition, opens its rows to it and activates the version, with the clock before the activation: the row the
// activation leaves delivers at once and makes no run. It answers when the schedule began (the instant of the activation).
func (w *flowWorld) scheduled(name, def string) (fid, vid string, began time.Time) {
	w.t.Helper()
	w.setNow(time.Now().Add(-time.Hour))
	fid, vid = w.flow(name, def)
	w.rows(fid)
	w.activateVersion(vid)
	return fid, vid, time.Now()
}

// scanOf is the scan row of the version in force of the flow (flow_scans, one for each `at` version: a schedule keeps none), nil when it has none.
func (w *flowWorld) scanOf(fid string) map[string]any {
	w.t.Helper()
	_, f := w.call("GET", "/flows/"+fid, "")
	_, page := w.call("GET", "/flow_scans?flow_version_id="+driver.Str(f, "active_version_id"), "")
	items, _ := page["items"].([]any)
	if len(items) == 0 {
		return nil
	}
	row, _ := items[0].(map[string]any)
	return row
}

// cursorOf waits for the cursor of the scan of the flow's version in force to be set and answers it.
func (w *flowWorld) cursorOf(fid string) (c time.Time) {
	w.t.Helper()
	eventually(w.t, "the cursor of the scan is set", func() bool {
		var err error
		c, err = time.Parse(time.RFC3339Nano, driver.Str(w.scanOf(fid), fl.FieldScannedUntil))
		return err == nil
	})
	return c
}

// rewind puts the cursor of the scan of the version back, as the engine alone may: what a runner sees that read the row before another moved the cursor.
func (w *flowWorld) rewind(vid string, to time.Time) {
	w.t.Helper()
	r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(w.t.Context()), API: w.app.engineAPI}
	row, tag, found, ok := r.ScanRow(vid)
	if !ok || !found {
		w.t.Fatalf("the scan of the version %s cannot be read (found %v)", vid, found)
	}
	if code, _, b := r.Do(r.Ctx, "PATCH", "/flow_scans/"+driver.Str(row, "id"), map[string]any{fl.FieldScannedUntil: to.UTC().Format(time.RFC3339Nano)}, "If-Match", tag); code != 200 {
		w.t.Fatalf("rewind: %d %v", code, b)
	}
}

// fire is the delivery of the row of the version's schedule, as a runner does it: the row of the version's own activation (its At is the stamp).
func (w *flowWorld) fire(vid string) error {
	w.t.Helper()
	return w.deliver(vid, w.activatedAt(vid))
}

// fired is a fire that is answered as a row that waits for its next due instant: RetryAt, never an error.
func (w *flowWorld) fired(vid string) {
	w.t.Helper()
	var wait *outbox.WaitError
	if err := w.fire(vid); !errors.As(err, &wait) {
		w.t.Fatalf("fire answered %v, want RetryAt", err)
	}
}

func hourAfter(t time.Time) time.Time { return t.UTC().Truncate(time.Hour).Add(time.Hour) }

func scheduleKey(fid string, due time.Time) string {
	return fl.TriggerPrefixSchedule + fid + ":" + due.UTC().Format(time.RFC3339Nano)
}

// keys are the trigger keys of the runs of the flow, sorted.
func (w *flowWorld) keys(fid string) []string {
	var out []string
	_, page := w.call("GET", "/flow_runs?limit=200&flow_id="+fid, "")
	items, _ := page["items"].([]any)
	for _, x := range items {
		out = append(out, x.(map[string]any)["trigger_key"].(string))
	}
	slices.Sort(out)
	return out
}

// TestScheduleTwoRunnersOneRun: two runners that ask at once, with three due instants missed, make one run, of the last, and it keeps its instant.
func TestScheduleTwoRunnersOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid, began := w.scheduled("nightly", hourly)
		w.setNow(began.Add(3*time.Hour + time.Minute)) // three due instants are past: both runners read the same latest run (none) and make the same key
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { w.fired(vid) })
		}
		wg.Wait()
		w.quiet()
		last := hourAfter(began.Add(3*time.Hour + time.Minute)).Add(-time.Hour) // the last due instant at or before the clock
		got := w.runsOf(fid, 0)
		if len(got) != 1 || got[0]["trigger_key"] != scheduleKey(fid, last) || got[0]["flow_version_id"] != vid {
			t.Fatalf("runs %v, want one for %s", w.keys(fid), last)
		}
		if due, _ := time.Parse(time.RFC3339Nano, driver.Str(got[0], "due_at")); !due.Equal(last) {
			t.Errorf("the run keeps the instant %v, want %s", got[0]["due_at"], last)
		}
	})
}

// TestScheduleStraddlingDeliveries: a delivery that computed an instant before another committed a later one makes no run: the later run is the
// record, so the window that was missed has one run, not one for each of two deliveries whose clocks straddle an instant.
func TestScheduleStraddlingDeliveries(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid, began := w.scheduled("straddle", hourly)
		d1 := hourAfter(began)
		d2 := d1.Add(time.Hour)
		w.setNow(d2.Add(time.Second)) // delivery B, whose clock is past d2, makes d2 ...
		w.fired(vid)
		// ... and delivery A, which read its clock before d2 and so computed d1, creates after B committed
		code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","trigger_key":"`+scheduleKey(fid, d1)+`"}`)
		if code != 422 || !strings.Contains(b, "due_passed") {
			t.Errorf("the create of the earlier instant: %d %s", code, b)
		}
		if got := w.keys(fid); len(got) != 1 || got[0] != scheduleKey(fid, d2) {
			t.Fatalf("runs %v, want one for %s", got, d2)
		}
		w.fired(vid) // and the next delivery of either makes none
		if got := w.keys(fid); len(got) != 1 {
			t.Errorf("runs %v", got)
		}
	})
}

// TestScheduleCommitOrders: of two deliveries for d1 < d2, each order of commit is right. If d2 commits first, the create of d1 is refused (the test above).
// If d1 commits first (its delivery's clock was before d2), the create of d2 is made: two runs, as two deliveries in a row make. Never two runs of one
// instant, and never a run of an instant at or before one that has its run.
func TestScheduleCommitOrders(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid, began := w.scheduled("orders", hourly)
		d1 := hourAfter(began)
		d2 := d1.Add(time.Hour)
		create := func(due time.Time) (int, string) {
			code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","trigger_key":"`+scheduleKey(fid, due)+`"}`)
			return code, b
		}
		if code, b := create(d1); code != 201 { // delivery A commits d1 ...
			t.Fatalf("the create of d1: %d %s", code, b)
		}
		w.setNow(d2.Add(time.Second))
		w.fired(vid) // ... then delivery B, whose clock is past d2, makes d2
		if got := w.keys(fid); len(got) != 2 || got[0] != scheduleKey(fid, d1) || got[1] != scheduleKey(fid, d2) {
			t.Fatalf("runs %v, want d1 and d2", got)
		}
		for _, due := range []time.Time{d2, d1} { // the instant of a run, and one before it, have their run: refused, whoever asks
			if code, b := create(due); code != 422 || !strings.Contains(b, "due_passed") {
				t.Errorf("the create of %s again: %d %s", due, code, b)
			}
		}
		if got := w.keys(fid); len(got) != 2 {
			t.Errorf("runs %v", got)
		}
	})
}

// TestMissedWindowRunsOnce: an outage of three days is one run, of the last due instant, and the next delivery makes none.
func TestMissedWindowRunsOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid, began := w.scheduled("outage", hourly)
		w.setNow(began.Add(72*time.Hour + 20*time.Minute))
		w.fired(vid)
		w.fired(vid)
		last := hourAfter(began.Add(72*time.Hour + 20*time.Minute)).Add(-time.Hour)
		if got := w.keys(fid); len(got) != 1 || got[0] != scheduleKey(fid, last) {
			t.Fatalf("runs %v, want one for %s", got, last)
		}
		if got := w.runsOf(fid, 0); len(got) != 1 || got[0]["due_at"] == nil {
			t.Errorf("the run does not keep its due instant: %v", got)
		}
	})
}

// TestScheduleFirstDueAfterActivation: a schedule begun at 10:30 makes no run at 10:31 (nor at the instant itself, nor just before 11:00), and one at 11:00.
func TestScheduleFirstDueAfterActivation(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid, began := w.scheduled("hourly", hourly)
		next := hourAfter(began)
		for _, at := range []time.Time{began, began.Add(time.Second), next.Add(-time.Millisecond)} {
			w.setNow(at)
			w.fired(vid)
			if got := w.keys(fid); len(got) != 0 {
				t.Fatalf("at %s: runs %v", at, got)
			}
		}
		w.setNow(next.Add(time.Second))
		w.fired(vid)
		if got := w.keys(fid); len(got) != 1 || got[0] != scheduleKey(fid, next) {
			t.Fatalf("runs %v, want one for %s", got, next)
		}
	})
}

// TestActivateBetweenDuesOneRunEach: a new version between two due instants takes over the schedule: each instant has one run, the first of the
// version that was in force then, the second of the new one.
func TestActivateBetweenDuesOneRunEach(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1, began := w.scheduled("handover", hourly)
		d1 := hourAfter(began)
		w.setNow(d1.Add(time.Second))
		w.fired(v1)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+strings.Replace(hourly, `"1h"}]`, `"2h"}]`, 1)+`}`)
		w.activateVersion(v2) // v1 is retired
		w.fired(v2)           // the instant d1 is not run again
		if got := w.keys(fid); len(got) != 1 {
			t.Fatalf("after the activation: %v", got)
		}
		d2 := d1.Add(time.Hour)
		w.setNow(d2.Add(time.Second))
		w.fired(v2)
		if err := w.fire(v1); err != nil { // the row of the retired version ends
			t.Errorf("the row of a retired version answered %v, want it done", err)
		}
		got := w.runsOf(fid, 0)
		slices.SortFunc(got, func(a, b map[string]any) int {
			return strings.Compare(a["trigger_key"].(string), b["trigger_key"].(string))
		})
		if len(got) != 2 || got[0]["trigger_key"] != scheduleKey(fid, d1) || got[0]["flow_version_id"] != v1 || got[1]["trigger_key"] != scheduleKey(fid, d2) || got[1]["flow_version_id"] != v2 {
			t.Fatalf("runs %v", got)
		}
	})
}

// startOf is the start of the flow's schedule (flows.schedule_started_at), nil when it has none.
func (w *flowWorld) startOf(fid string) any {
	_, f := w.call("GET", "/flows/"+fid, "")
	return f[fl.FieldScheduleStartedAt]
}

// startedAt sets the start of the flow's schedule to at, as if it had begun then and no runner had fired since (the engine alone writes it).
func (w *flowWorld) startedAt(fid string, at time.Time) {
	w.t.Helper()
	if _, err := w.pool.Exec(w.t.Context(), `UPDATE flows SET schedule_started_at = $2 WHERE id = $1`, fid, at); err != nil {
		w.t.Fatal(err)
	}
}

// TestAScheduleIsTheFlows (Schedule handover_runs_missed_once): the schedule is the flow's. A to B to A, all with a schedule and the engine
// down since three hours before: the handovers keep the start, and the next fire runs the missed window once, under the version in force. A to B
// with none to A: B ends the schedule (no start), and A starts a new one at its activation, which fires nothing that fell due before it. No client
// writes the start.
func TestAScheduleIsTheFlows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct {
			name, b string
			runs    int
		}{{"all with a schedule", strings.Replace(hourly, `"1h"}]`, `"2h"}]`, 1), 1}, {"B with none", defOf(`{"stepId":"hold","delay":"1h"}`), 0}} {
			t.Run(c.name, func(t *testing.T) {
				w := newFlowWorld(t, mk)
				fid, a, _ := w.scheduled("handover", hourly)
				w.setNow(time.Now().Add(-4 * time.Hour)) // no delivery of the runner fires while the test moves the versions
				if got := w.startOf(fid); got != driver.Str(w.callFlow(fid), fl.FieldActivatedAt) {
					t.Fatalf("the start %v is not the first activation", got)
				}
				began := time.Now().Add(-3 * time.Hour)
				w.startedAt(fid, began)
				b := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+c.b+`}`)
				w.activateVersion(b)
				if kept := w.startOf(fid) != nil; kept != (c.runs == 1) {
					t.Fatalf("after B the start is %v", w.startOf(fid))
				}
				w.activateVersion(a)
				if got := w.startOf(fid); c.runs == 0 && got != driver.Str(w.callFlow(fid), fl.FieldActivatedAt) {
					t.Fatalf("A over none: the start %v is not its activation", got)
				}
				now := time.Now()
				w.setNow(now)
				w.fired(a)
				runs := w.runsOf(fid, 0)
				if len(runs) != c.runs || c.runs == 1 && (runs[0]["trigger_key"] != scheduleKey(fid, hourAfter(now).Add(-time.Hour)) || runs[0]["flow_version_id"] != a) {
					t.Fatalf("runs %v, want %d of the last instant before %s under A", w.keys(fid), c.runs, now)
				}
				if code, m := w.call("PATCH", "/flows/"+fid, `{"schedule_started_at":"2020-01-01T00:00:00Z"}`, "If-Match", w.etag("/flows/"+fid), "Content-Type", "application/merge-patch+json"); code != 400 {
					t.Errorf("a client wrote the start: %d %v", code, m)
				}
			})
		}
	})
}

// tasksOf are the tasks of the flow as its api lists them (flow_tasks, opened by the world's rows).
func (w *flowWorld) tasksOf(fid string) []map[string]any {
	w.t.Helper()
	_, page := w.call("GET", "/flow_tasks?flow_id="+fid, "")
	var out []map[string]any
	items, _ := page["items"].([]any)
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// TestAnEndedScheduleLeavesItsTask (Schedule retire_reinstate_names_task, end_writes_one_task, ended_task_names_first_not_fired): the engine
// down since before a due instant, B (no schedule) activated, then A put back, then the engine back: one task naming the first instant not fired,
// written by B's activation, and one run, of the first instant after A came back; the late rows and a second runner make nothing more. With a run
// before the end, the task names the instant after it. A client makes no task and writes none; a person closes one by deleting it.
func TestAnEndedScheduleLeavesItsTask(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, fired := range []bool{false, true} {
			t.Run(fmt.Sprint("a run before the end ", fired), func(t *testing.T) {
				w := newFlowWorld(t, mk)
				fid, a, _ := w.scheduled("ended", hourly)
				first := w.activatedAt(a)
				asleep := time.Now().Add(-6 * time.Hour)
				w.setNow(asleep) // no delivery of the runner fires while the test moves the versions
				began := time.Now().Add(-5 * time.Hour)
				w.startedAt(fid, began) // the schedule began five hours ago, and the engine was down since
				want := hourAfter(began)
				if fired { // a runner fired once, two instants late: one run, of the last due instant
					w.setNow(want.Add(time.Hour + time.Second))
					w.fired(a)
					w.setNow(asleep)
					want = want.Add(2 * time.Hour)
				}
				b := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(`{"stepId":"hold","delay":"1h"}`)+`}`)
				w.activateVersion(b) // the schedule ends: its task
				if err := w.deliver(a, first); err != nil {
					t.Fatalf("the row of A, no longer in force: %v", err)
				}
				w.activateVersion(a) // put back: a new schedule from its activation
				back := w.activatedAt(a)
				w.setNow(hourAfter(back).Add(time.Second))
				w.fired(a)
				w.fired(a) // a second runner
				if err := w.deliver(a, first); err != nil {
					t.Fatalf("the late row of A: %v", err)
				}
				tasks := w.tasksOf(fid)
				if len(tasks) != 1 {
					t.Fatalf("tasks %v, want one", tasks)
				}
				due, _ := time.Parse(time.RFC3339Nano, driver.Str(tasks[0], fl.FieldDueAt))
				start, _ := time.Parse(time.RFC3339Nano, driver.Str(tasks[0], fl.FieldScheduleStartedAt))
				if !due.Equal(want) || !start.Equal(began.Truncate(time.Microsecond)) {
					t.Fatalf("the task %v, want one naming %s of the schedule begun %s", tasks[0], want, began)
				}
				wantRuns := []string{scheduleKey(fid, hourAfter(back))}
				if fired {
					wantRuns = append(wantRuns, scheduleKey(fid, want.Add(-time.Hour)))
					slices.Sort(wantRuns)
				}
				if runs := w.keys(fid); !slices.Equal(runs, wantRuns) {
					t.Fatalf("runs %v, want %v", runs, wantRuns)
				}
				id := driver.Str(tasks[0], "id")
				if code, m := w.call("POST", "/flow_tasks", `{"flow_id":"`+fid+`","schedule_started_at":"2020-01-01T00:00:00Z","due_at":"2020-01-01T01:00:00Z"}`); code != 422 {
					t.Errorf("a client made a task: %d %v", code, m)
				}
				if code, m := w.call("PATCH", "/flow_tasks/"+id, `{"due_at":"2020-01-01T01:00:00Z"}`, "If-Match", w.etag("/flow_tasks/"+id), "Content-Type", "application/merge-patch+json"); code < 400 || code >= 500 {
					t.Errorf("a client wrote a task: %d %v", code, m)
				}
				if code, m := w.call("DELETE", "/flow_tasks/"+id, "", "If-Match", w.etag("/flow_tasks/"+id)); code != 204 || len(w.tasksOf(fid)) != 0 {
					t.Errorf("the task closed: %d %v, left %v", code, m, w.tasksOf(fid))
				}
			})
		}
	})
}

// callFlow is the flow as its api answers it.
func (w *flowWorld) callFlow(fid string) map[string]any {
	_, f := w.call("GET", "/flows/"+fid, "")
	return f
}

// TestRetiredVersionEndsSchedule: the row of a version that is no longer in force makes no run and is done; the run's create refuses it too.
func TestRetiredVersionEndsSchedule(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1, began := w.scheduled("retired", hourly)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":{"steps":[{"stepId":"hold","delay":"1h"}]}}`)
		w.activateVersion(v2) // no schedule: the flow has none now
		w.setNow(began.Add(5 * time.Hour))
		if err := w.fire(v1); err != nil {
			t.Fatalf("the row answered %v, want it done", err)
		}
		if got := w.keys(fid); len(got) != 0 {
			t.Fatalf("runs %v", got)
		}
		// the create of a run of a due instant re-reads the version in its own transaction
		ctx := w.app.carry(t.Context())
		code, _, b := apiReq(ctx, w.app.engineAPI, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+v1+`","trigger_key":"`+scheduleKey(fid, began.Add(time.Hour))+`"}`)
		if code != 422 || !strings.Contains(b, "not_active") {
			t.Errorf("a run of a retired version: %d %s", code, b)
		}
	})
}

// TestScheduleKeepsAttempts: 72 deliveries that make a run each are all answered RetryAt (which the outbox gives back, so the row's attempts stay 1).
func TestScheduleKeepsAttempts(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid, began := w.scheduled("seventy-two", hourly)
		for i := 1; i <= 72; i++ {
			w.setNow(began.Add(time.Duration(i) * time.Hour))
			w.fired(vid)
		}
		if got := w.keys(fid); len(got) != 72 {
			t.Errorf("%d runs, want 72", len(got))
		}
	})
}

// TestScheduleRunHasNoStarter: a run of a schedule has no starter and an empty chain: it is never direct, so a row that asks for the direct row
// refuses its call, and a row that names the flow's id allows it.
func TestScheduleRunHasNoStarter(t *testing.T) {
	t.Parallel()
	const create = `{"trigger":{"schedule":{"every":"1h"}},"steps":[` + mkStep + `]}`
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct{ name, rows, want string }{
			{"direct", `[{"key":"direct","when":{"all":[{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}}]`, fl.RunIncident},
			{"flow", "", fl.RunCompleted},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newFlowWorld(t, mk)
				w.setNow(time.Now().Add(-time.Hour))
				fid, vid := w.flow("no-starter", create)
				if c.rows == "" {
					w.rows(fid)
				} else {
					activate(t, w.app, "", Refund{}, c.rows)
				}
				w.activateVersion(vid)
				began := time.Now()
				w.setNow(hourAfter(began).Add(time.Second))
				w.fired(vid)
				run := w.waitRuns(fid, 1)[0]
				if got := w.ends(run["id"].(string)); got != c.want {
					t.Fatalf("the run is %s, want %s: %v", got, c.want, w.steps(run["id"].(string)))
				}
				if run["started_by"] != nil && run["started_by"] != "" || run["started_via"] != nil || run["record_id"] != nil {
					t.Errorf("the run has a starter: %v", run)
				}
				if n := len(w.refunds()); (c.want == fl.RunCompleted) != (n == 1) {
					t.Errorf("%d refunds", n)
				}
			})
		}
	})
}

// TestScheduleRunsOverlap: a run that is still live does not stop the next due instant from making its run.
func TestScheduleRunsOverlap(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid, began := w.scheduled("overlap", hourly)
		for i := 1; i <= 2; i++ {
			w.setNow(began.Add(time.Duration(i)*time.Hour + time.Second))
			w.fired(vid)
		}
		runs := w.runsOf(fid, 0)
		if len(runs) != 2 || runs[0]["status"] != fl.RunRunning || runs[1]["status"] != fl.RunRunning {
			t.Fatalf("runs %v", runs)
		}
	})
}

// faultsOf are the "pointer code" of each fault of the answer to a save.
func faultsOf(m map[string]any) []string {
	var out []string
	list, _ := m["errors"].([]any)
	for _, x := range list {
		e, _ := x.(map[string]any)
		out = append(out, driver.Str(e, "field")+" "+driver.Str(e, "code"))
	}
	return out
}

// TestScheduleSaveRefusals: what a schedule may not be, each at its pointer.
func TestScheduleSaveRefusals(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"refusals"}`)
		const (
			tr  = "/definition/trigger"
			end = `,"steps":[{"stepId":"hold","delay":"1h"}]}`
		)
		for _, c := range []struct{ trigger, want string }{
			{`{"type":"refund.create","schedule":{"every":"1h"}}`, tr + " one_of"},
			{`{}`, tr + " one_of"},
			{`{"schedule":{"every":"1h"},"criteria":{"field":"amount","gt":1}}`, tr + "/criteria schedule_has_no_record"},
			{`{"schedule":{"every":"1h"},"fields":["amount"]}`, tr + "/fields schedule_has_no_record"},
			{`{"schedule":{"every":"30s"}}`, tr + "/schedule/every bad_duration"},
			{`{"schedule":{"every":"soon"}}`, tr + "/schedule/every bad_duration"},
			{`{"schedule":{"every":"1h","tz":"UTC"}}`, tr + "/schedule/tz schema"},
			{`{"schedule":{"every":"1h","cron":"* * * * *","tz":"UTC"}}`, tr + "/schedule one_of"},
			{`{"schedule":{}}`, tr + "/schedule one_of"},
			{`{"schedule":{"cron":"0 9 * * 4"}}`, tr + "/schedule bad_tz"},
			{`{"schedule":{"cron":"0 9 * * 4","tz":"Mars/Olympus"}}`, tr + "/schedule/tz bad_tz"},
			{`{"schedule":{"cron":"0 9 * * 4","tz":"Local"}}`, tr + "/schedule/tz bad_tz"},
			{`{"schedule":{"cron":"60 9 * * 4","tz":"UTC"}}`, tr + "/schedule/cron bad_cron"},
			{`{"schedule":{"cron":"0 9 * *","tz":"UTC"}}`, tr + "/schedule/cron bad_cron"},
			{`{"schedule":{"cron":"0 0 30 2 *","tz":"UTC"}}`, tr + "/schedule/cron bad_cron"},
			{`{"schedule":{"cron":"*/0 * * * *","tz":"UTC"}}`, tr + "/schedule/cron bad_cron"},
			{`{"schedule":{"every":5}}`, tr + "/schedule/every bad_duration"},
			{`{"schedule":"1h"}`, tr + "/schedule wrong_type"},
		} {
			code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":`+c.trigger+end+`}`)
			if got := faultsOf(m); code != 422 && code != 400 || !slices.Contains(got, c.want) {
				t.Errorf("%s: %d %v, want %q", c.trigger, code, got, c.want)
			}
		}
		for _, ok := range []string{`{"every":"1m"}`, `{"every":"36h"}`, `{"cron":"0 9 * * 4","tz":"Europe/Paris"}`, `{"cron":"*/15 9-17 1,15 * 1-5","tz":"Asia/Ho_Chi_Minh"}`} {
			if code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"schedule":`+ok+`}`+end+`}`); code != 201 {
				t.Errorf("%s: %d %v", ok, code, m)
			}
		}
	})
}

// TestScheduleHasNoInput: a step of a schedule reads no $input field (there is no record).
func TestScheduleHasNoInput(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"noinput"}`)
		code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"schedule":{"every":"1h"}},"steps":[{"stepId":"mk","when":{"field":"$input.amount","gt":1},"operationId":"create_refund","requestBody":{"amount":1}}]}}`)
		if code != 422 && code != 400 {
			t.Errorf("%d %v", code, m)
		}
	})
}

// TestTheCursorIsTheEnginesAlone (L3): no client writes the scan state of a version, on a create or a change of either field, though the table of the
// resource lets every request through (the Hook refuses, not the rule); a flow has neither field any longer.
func TestTheCursorIsTheEnginesAlone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		const early = "2026-01-01T00:00:00Z"
		for _, k := range []string{fl.FieldScannedUntil, fl.FieldScanReach} {
			if code, _ := w.call("POST", "/flows", `{"name":"mine-`+k+`","`+k+`":"`+early+`"}`); code != 422 && code != 400 {
				t.Errorf("a flow made with %s: %d", k, code)
			}
		}
		fid, vid, _ := w.atFlow("scan-state", "due_at", "")
		w.cursorOf(fid) // the engine made the row
		if code, m := w.call("POST", "/flow_scans", `{"flow_version_id":"`+vid+`"}`); code < 400 || code >= 500 {
			t.Errorf("a client made a scan row: %d %v", code, m)
		}
		row := w.scanOf(fid)
		path := "/flow_scans/" + driver.Str(row, "id")
		for _, k := range []string{fl.FieldScannedUntil, fl.FieldScanReach} {
			code, _, b := hdo(t, "PATCH", w.base+path, `{"`+k+`":"`+early+`"}`, "If-Match", w.etag(path), "Content-Type", "application/merge-patch+json")
			if code < 400 || code >= 500 {
				t.Errorf("a client wrote %s: %d %s", k, code, b)
			}
		}
		if got := w.scanOf(fid); driver.Str(got, fl.FieldScannedUntil) != driver.Str(row, fl.FieldScannedUntil) || driver.Str(got, fl.FieldScanReach) != driver.Str(row, fl.FieldScanReach) {
			t.Errorf("the scan row changed: %v, was %v", got, row)
		}
	})
}
