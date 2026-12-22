// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/pgtest"
)

// The tests of a send that other drives record while one drive is between its read of the row and its write (W6-SENDRACE, VERDICT-w6-flowrace M1):
// the Hook of the step refuses the stale write bad_send before the version check would answer 412, and the driver reads the rows again and goes on
// from the fresh row; the run is never made an incident for it.

// sendRace drives the run as one delivery (driveSafe) whose first write that records a send of node is held after the drive read the row and before
// the write reaches the api, while two other drives each record a send of that row. One recorded send would leave the held write the same sends as
// the row (the Hook takes it as no send and the version answers 412): two make it stale. It answers the held write's answer and the drive's error.
func sendRace(t *testing.T, w *flowWorld, run, node string) (string, error) {
	t.Helper()
	in, out := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	t.Cleanup(func() { open.Do(func() { close(out) }) })
	var answer string
	api := http.HandlerFunc(func(wr http.ResponseWriter, req *http.Request) {
		held := false
		if req.Method == "PATCH" && strings.HasPrefix(req.URL.Path, "/flow_steps/") {
			b, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(b))
			if strings.Contains(string(b), fl.FieldSends) {
				once.Do(func() { held = true })
			}
		}
		if held {
			close(in)
			<-out
		}
		w.app.engineAPI.ServeHTTP(wr, req)
		if rec, ok := wr.(*httptest.ResponseRecorder); ok && held {
			answer = fmt.Sprintf("%d %s", rec.Code, rec.Body.String())
		}
	})
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		err = (&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: api, ID: run}).DriveSafe()
	}()
	select {
	case <-in:
	case <-done:
		t.Fatalf("the drive ended before it recorded a send: %v, the steps %v", err, w.steps(run))
	case <-time.After(pgtest.Patience):
		t.Fatal("the drive never recorded a send")
	}
	rows := w.stepRows(run, node)
	for i := range 2 {
		other := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		if got, again, err := other.Sent(rows[len(rows)-1]); got == nil || again || err != nil {
			t.Fatalf("drive %d's send: %v %v %v", i, got, again, err)
		}
	}
	open.Do(func() { close(out) })
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("the held drive did not end")
	}
	return answer, err
}

// stale fails the test unless the held write was refused bad_send, the drive read the rows again with no error, and node's row has the three sends.
func stale(t *testing.T, w *flowWorld, run, node, answer string, err error) {
	t.Helper()
	if !strings.HasPrefix(answer, "422 ") || !strings.Contains(answer, `"code":"`+fl.FaultBadSend+`"`) || err != nil {
		t.Fatalf("the held send: answered %s, the drive %v; want 422 bad_send, read again", answer, err)
	}
	if rows := w.stepRows(run, node); len(rows) != 1 || rows[0]["status"] != fl.StepCompleted || rows[0][fl.FieldSends] != float64(3) {
		t.Errorf("the rows of %s: %v; want one, completed, sent three times", node, rows)
	}
}

// T1 (M1): two drives record the send of a step while a third is held between its read and its write: the third is refused bad_send, reads the rows
// again, sends under the same key, and the run is done, never an incident `driver`. One refund is made.
func TestSendRaceReadsAgain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("send", defOf(reserve("a", 1)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		answer, err := sendRace(t, w, run, "a")
		if r := w.run(run); r["status"] != fl.RunCompleted {
			t.Fatalf("the run is %v (%v): %v", r["status"], r["incident_code"], w.steps(run))
		}
		stale(t, w, run, "a", answer, err)
		if n := w.liveRefunds(1); n != 1 {
			t.Errorf("%d refunds of 1, want one", n)
		}
	})
}

// T2 (M1, the undo rows share sent): the same overlap on the send of an undo: the held drive reads again and the run is compensated, the refund the
// step made deleted.
func TestSendRaceUndoReadsAgain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		paid := w.paidRefund()
		fid, vid := w.flow("undo", defOf(reserve("a", 1), refused(paid)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if err := w.driveNow(run); err != nil || w.run(run)["status"] != fl.RunIncident {
			t.Fatalf("the run is %v: %v", w.run(run)["status"], err)
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		answer, err := sendRace(t, w, run, "undo:a")
		if r := w.run(run); r["status"] != fl.RunCompensated {
			t.Fatalf("the run is %v (%v): %v", r["status"], r["incident_code"], w.steps(run))
		}
		stale(t, w, run, "undo:a", answer, err)
		if n := w.liveRefunds(1); n != 0 {
			t.Errorf("%d refunds of 1 live, want none", n)
		}
	})
}
