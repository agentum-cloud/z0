// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// The deadline of a wait (docs/flow.md, "Waiting"): a wait ends after a timeout or at an instant; either way the instant is stored with its kind.

// Promise is the record a wait is for in these tests: its own instant, a day and a text say what a deadline may read.
type Promise struct{ Schema }

// Fields lists the promise.
func (Promise) Fields() []Field {
	return []Field{Time("promised_at").Optional(), Date("due_on").Optional(), String("note").MaxLen(20).Optional()}
}

func init() { rowsOf[reflect.TypeOf(Promise{})] = "[" + allowRow + "]" }

// deadlineWorld is an app with the refunds and the promises, the flow resources open, and every request ann's.
func deadlineWorld(t *testing.T, mk appMaker) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, Promise{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
}

// promiseWait is a flow that waits for the note of the promise that started it to say ok, with the given members of the wait (a timeout or a
// deadline), and then makes a refund (the effect that happens once or not at all). pre are steps before the wait.
func promiseWait(members string, pre ...string) string {
	steps := append(pre, `{"stepId":"approval","wait":{"record":{"resource":"promise","id":"$input.id"},"until":`+noteOK+members+`}}`, mkStep)
	return `{"trigger":{"type":"promise.create"},"steps":[` + strings.Join(steps, ",") + `]}`
}

// fromNow is the instant d from now as RFC 3339 text.
func fromNow(d time.Duration) string { return time.Now().UTC().Add(d).Format(time.RFC3339) }

// promiseRun makes a flow of the definition, puts its version in force, and makes a promise with the body: the run its creation starts.
func (w *flowWorld) promiseRun(def, body string) (fid, run, promise string) {
	w.t.Helper()
	fid, vid := w.flow("approve", def)
	w.rows(fid)
	activate(w.t, w.app, "", Promise{}, refundRows(fid))
	w.activateVersion(vid)
	promise = w.make("/promises", body)
	return fid, w.waitRuns(fid, 1)[0]["id"].(string), promise
}

// save saves the definition as a new version of the flow and answers the status and the body.
func (w *flowWorld) save(fid, def string) (int, string) {
	w.t.Helper()
	code, _, b := hdo(w.t, "POST", w.base+"/flow_versions", `{"flow_id":"`+fid+`","definition":`+def+`}`)
	return code, b
}

// deadlineOfWait is the stored deadline of the run's only wait.
func (w *flowWorld) deadlineOfWait(run string) time.Time {
	w.t.Helper()
	ws := w.waits(run)
	if len(ws) != 1 {
		w.t.Fatalf("the waits: %v", ws)
	}
	d, err := time.Parse(time.RFC3339Nano, ws[0]["deadline"].(string))
	if err != nil {
		w.t.Fatal(err)
	}
	return d
}

// TestWaitTimeoutOrDeadlineOne: a wait names a timeout or a deadline, not both, and the deadline is a reference or an RFC 3339 instant.
func TestWaitTimeoutOrDeadlineOne(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := deadlineWorld(t, mk)
		fid := w.make("/flows", `{"name":"approve"}`)
		for name, c := range map[string]struct {
			members string
			want    int
		}{
			"a timeout":                  {`,"timeout":"72h"`, 201},
			"a reference":                {`,"deadline":"$input.promised_at"`, 201},
			"a literal":                  {`,"deadline":"2999-01-01T00:00:00Z"`, 201},
			"neither (the setting)":      {``, 201},
			"both":                       {`,"timeout":"72h","deadline":"$input.promised_at"`, 422},
			"a number":                   {`,"deadline":5`, 422},
			"an expression that is none": {`,"deadline":"$input"`, 422},
		} {
			code, body := w.save(fid, promiseWait(c.members))
			if code != c.want {
				t.Errorf("%s: %d %s", name, code, body)
			}
			if name == "both" {
				refusedAt(t, code, body, "one_of", "/definition/steps/0/wait/deadline")
			}
		}
	})
}

// TestWaitDeadlineNotAnInstant: a reference that names a day (no time of day) or a text, a field that is not there, or text that is no instant is
// refused at the save, at the pointer of the deadline.
func TestWaitDeadlineNotAnInstant(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := deadlineWorld(t, mk)
		fid := w.make("/flows", `{"name":"approve"}`)
		for _, c := range []struct{ name, deadline, code string }{
			{"a Date field", `$input.due_on`, "not_an_instant"},
			{"a String field", `$input.note`, "not_an_instant"},
			{"no such field", `$input.nope`, ""},
			{"not an instant", `tomorrow`, "not_an_instant"},
			{"a day", `2999-01-01`, "not_an_instant"},
		} {
			code, body := w.save(fid, promiseWait(`,"deadline":"`+c.deadline+`"`))
			refusedAt(t, code, body, c.code, "/definition/steps/0/wait/deadline")
		}
	})
}

// TestWaitDeadlineLiteralPast: an instant in the definition lies after the instant of the save, and after the instant of the activation: a version
// saved in time and activated too late is refused.
func TestWaitDeadlineLiteralPast(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := deadlineWorld(t, mk)
		fid := w.make("/flows", `{"name":"approve"}`)
		code, body := w.save(fid, promiseWait(`,"deadline":"`+fromNow(-time.Hour)+`"`))
		refusedAt(t, code, body, "past_deadline", "/definition/steps/0/wait/deadline")
		due := time.Now().Add(3 * time.Second)
		code, body = w.save(fid, promiseWait(`,"deadline":"`+fromNow(3*time.Second)+`"`))
		if code != 201 {
			t.Fatalf("a deadline in three seconds: %d %s", code, body)
		}
		waitUntil(t, due.Add(time.Second)) // the deadline is text to the second: it has passed
		var v struct{ ID string }
		_ = json.Unmarshal([]byte(body), &v)
		_, h, _ := hdo(t, "GET", w.base+"/flows/"+fid, "")
		code, _, body = hdo(t, "POST", w.base+"/flows/"+fid+"/activate", `{"active_version_id":"`+v.ID+`"}`, "If-Match", h.Get("ETag"))
		refusedAt(t, code, body, "past_deadline", "/active_version_id") // the fault of the version's content, re-rooted at the pointer of the parent's activate
	})
}

// TestWaitDeadlineFromInput: the deadline is the field of the record that started the run, as the run read it, stored as it is, kind instant.
func TestWaitDeadlineFromInput(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := deadlineWorld(t, mk)
		at := fromNow(2 * time.Hour)
		_, run, _ := w.promiseRun(promiseWait(`,"deadline":"$input.promised_at"`), `{"note":"x","promised_at":"`+at+`"}`)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		want, _ := time.Parse(time.RFC3339, at)
		if ws := w.waits(run); !w.deadlineOfWait(run).Equal(want) || ws[0]["deadline_kind"] != fl.DeadlineInstant {
			t.Errorf("the wait %v, want %v", ws, want)
		}
	})
}

// TestWaitDeadlineFromStep: the deadline is an output of a step before the wait (its latest completed row), read when the wait is made.
func TestWaitDeadlineFromStep(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := deadlineWorld(t, mk)
		at := fromNow(5 * time.Hour)
		look := `{"stepId":"look","operationId":"get_promise","parameters":{"id":"$input.id"},"outputs":{"at":"$response.body#/promised_at"}}`
		_, run, _ := w.promiseRun(promiseWait(`,"deadline":"$steps.look.at"`, look), `{"note":"x","promised_at":"`+at+`"}`)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		want, _ := time.Parse(time.RFC3339, at)
		if ws := w.waits(run); !w.deadlineOfWait(run).Equal(want) || ws[0]["deadline_kind"] != fl.DeadlineInstant {
			t.Errorf("the wait %v, want %v", ws, want)
		}
	})
}

// TestWaitDeadlineNull: a deadline that reads a NULL, or a value that is no instant, makes no wait: the step ends failed with wait_deadline_invalid,
// the run is an incident, and nothing after the wait is sent.
func TestWaitDeadlineNull(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := deadlineWorld(t, mk)
		_, run, _ := w.promiseRun(promiseWait(`,"deadline":"$input.promised_at"`), `{"note":"x"}`)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		if st := w.steps(run); len(w.waits(run)) != 0 || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitDeadlineInvalid || st["mk"] != nil || w.effects() != 0 {
			t.Errorf("the waits %v, the steps %v, %d effects", w.waits(run), st, w.effects())
		}
	})
}

// TestWaitDeadlineCapped: a deadline more than 90 days away is capped at entered + 90 days, not refused; its kind stays instant.
func TestWaitDeadlineCapped(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := deadlineWorld(t, mk)
		_, run, _ := w.promiseRun(promiseWait(`,"deadline":"$input.promised_at"`), `{"note":"x","promised_at":"`+fromNow(200*24*time.Hour)+`"}`)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if d := time.Until(w.deadlineOfWait(run)); d < fl.MaxWait-time.Minute || d > fl.MaxWait+time.Minute || w.waits(run)[0]["deadline_kind"] != fl.DeadlineInstant {
			t.Errorf("the deadline is %v from now: %v", d, w.waits(run))
		}
	})
}

// TestWaitDeadlinePast (witness instant_deadline_rules): an instant already past when the wait is made: the first check says timeout (an incident
// wait_timeout, nothing sent), unless the record already meets `until`, which is matched.
func TestWaitDeadlinePast(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct{ note, ends, wait string }{{"x", fl.RunIncident, fl.WaitTimedOut}, {"ok", fl.RunCompleted, fl.WaitMatched}} {
			w := deadlineWorld(t, mk)
			_, run, _ := w.promiseRun(promiseWait(`,"deadline":"$input.promised_at"`), `{"note":"`+c.note+`","promised_at":"`+fromNow(-time.Hour)+`"}`)
			if got := w.ends(run); got != c.ends || w.waitStatus(run) != c.wait {
				t.Fatalf("note %s: the run is %s, the waits %v, the steps %v", c.note, got, w.waits(run), w.steps(run))
			}
			if ws := w.waits(run); ws[0]["version"] != float64(1) { // made ended, never settled: the first check is the registration's
				t.Errorf("the wait was written again: %v", ws)
			}
			if c.ends == fl.RunIncident && (codeOf(w.steps(run)["approval"]) != fl.IncidentWaitTimeout || w.effects() != 0) {
				t.Errorf("the steps %v, %d effects", w.steps(run), w.effects())
			}
			if c.ends == fl.RunCompleted && w.effects() != 1 {
				t.Errorf("%d effects", w.effects())
			}
		}
	})
}

// TestWaitDeadlineFieldEditedLater: the instant is read once, when the wait is made: the record edited later moves nothing.
func TestWaitDeadlineFieldEditedLater(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := deadlineWorld(t, mk)
		_, run, pid := w.promiseRun(promiseWait(`,"deadline":"$input.promised_at"`), `{"note":"x","promised_at":"`+fromNow(2*time.Hour)+`"}`)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		before := w.deadlineOfWait(run)
		_, h, _ := hdo(t, "GET", w.base+"/promises/"+pid, "")
		if code, _, b := hdo(t, "PATCH", w.base+"/promises/"+pid, `{"promised_at":"`+fromNow(50*time.Hour)+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("edit: %d %s", code, b)
		}
		time.Sleep(400 * time.Millisecond)
		if after := w.deadlineOfWait(run); !after.Equal(before) || w.waitStatus(run) != fl.WaitWaiting {
			t.Errorf("the deadline moved from %v to %v: %v", before, after, w.waits(run))
		}
	})
}

// TestWaitDurationKind: a wait with a timeout (or the setting) is stored as an instant, entered + the duration, kind duration.
func TestWaitDurationKind(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := deadlineWorld(t, mk)
		_, run, _ := w.promiseRun(promiseWait(`,"timeout":"72h"`), `{"note":"x"}`)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if d := time.Until(w.deadlineOfWait(run)); d < 72*time.Hour-time.Minute || d > 72*time.Hour+time.Minute || w.waits(run)[0]["deadline_kind"] != fl.DeadlineDuration {
			t.Errorf("the deadline is %v from now: %v", d, w.waits(run))
		}
	})
}
