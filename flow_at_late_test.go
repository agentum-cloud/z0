// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// A date has its run however late the write that set it commits (Z0laws/FlowAt.lean, whose tests T1 to T10 are named below): a write of a watched record leaves a row in its own
// transaction, delivered after its commit, which makes the run when a scan already reached past the date; a scan moves its reach before it lists, and
// lists at SERIALIZABLE READ ONLY. A date at or before the activation makes no run on either path.

// tapMark marks the requests of a scan a test makes through its tap (scanMarked): the tap acts on them alone.
type tapMark struct{}

func tappedScan(r *http.Request) bool { return r.Context().Value(tapMark{}) != nil }

// scanMarked is the delivery of the row of the version's scan through the test's tap, its requests marked.
func (w *flowWorld) scanMarked(vid string) error {
	w.t.Helper()
	r := &driver.Runner{Engine: w.app.flow, Ctx: context.WithValue(w.app.carry(w.t.Context()), tapMark{}, true), API: w.app.flow.Tapped(w.app.engineAPI)}
	_, v := w.call("GET", "/flow_versions/"+vid, "")
	return r.Fire(Event{RecordID: driver.Str(v, "flow_id"), At: w.activatedAt(vid)}, vid)
}

// flowTime is the instant the field key of the scan row of the flow's version in force holds, zero for none.
func (w *flowWorld) flowTime(fid, key string) time.Time {
	w.t.Helper()
	t, _ := time.Parse(time.RFC3339Nano, driver.Str(w.scanOf(fid), key))
	return t
}

// dueRows counts the rows of the engine's outbox for the record that carry the tag due:<vid>.
func (w *flowWorld) dueRows(rec, vid string) (n int) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = $1 AND record_id = $2::uuid AND $3 = ANY(tags)`,
		fl.HandlerName, rec, "due:"+vid).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// heldAt creates a receipt due at due in a z0.Do whose transaction stays open until release is called; release waits for the end of the Do and answers the
// id and its error. A run of the Do after an abort (40001) does not wait again: it is the same write, made again, and tries counts it. With retry the Do is
// run again for a minute, without it for the write budget alone (RetryBudget, counted from its first try).
func (w *flowWorld) heldAt(due time.Time, retry bool) (tries *atomic.Int32, release func() (string, error)) {
	w.t.Helper()
	held, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	tries = new(atomic.Int32)
	type result struct {
		id  string
		err error
	}
	out := make(chan result, 1)
	var opts []TxOption
	if retry {
		opts = append(opts, RetryFor(time.Minute))
	}
	go func() {
		var id string
		err := Do(w.app.Context(w.t.Context()), As(ann), func(tx Tx) error {
			tries.Add(1)
			rec, err := tx.Create("receipt", map[string]any{"due_at": stored("due_at", due)})
			if err != nil {
				return err
			}
			id, _ = rec["id"].(string)
			once.Do(func() { close(held) })
			<-gate
			return nil
		}, opts...)
		out <- result{id, err}
	}()
	select {
	case <-held:
	case r := <-out:
		w.t.Fatalf("the held write ended before it held: %v", r.err)
	}
	return tries, func() (string, error) {
		close(gate)
		r := <-out
		return r.id, r.err
	}
}

// heldWrite is heldAt that is run again for a minute and whose release fails the test on an error.
func (w *flowWorld) heldWrite(due time.Time) (release func() string) {
	w.t.Helper()
	_, rel := w.heldAt(due, true)
	return func() string {
		id, err := rel()
		if err != nil {
			w.t.Fatalf("the held write: %v", err)
		}
		return id
	}
}

// TestAtLateCommitNotMissed (T1): a write that commits after a pass read past its date, with the stamp of its first try, has its run.
func TestAtLateCommitNotMissed(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("late", "due_at", "")
		d := atDue(began, 0)
		release := w.heldWrite(d)
		w.setNow(d.Add(time.Hour))
		w.fired(vid) // lists past d and moves the cursor while the write is open
		rec := release()
		w.setNow(d.Add(2 * time.Hour))
		w.fired(vid)
		if runs := w.waitRuns(fid, 1); len(runs) != 1 || runs[0]["trigger_key"] != fl.AtKey(fid, rec, d) {
			t.Fatalf("runs %v, want one of %s", w.keys(fid), fl.AtKey(fid, rec, d))
		}
	})
}

// TestAtWriteBeforeActivationNotMissed (T2): a write that began before the activation (its Match saw no flow in force) and commits after a page that
// missed it has its run: the page is SERIALIZABLE READ ONLY, so PostgreSQL aborts the write (made again, it has its row) or the page (the pass runs again).
func TestAtWriteBeforeActivationNotMissed(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid := w.atSetup("early", atTrigger("due_at", ""))
		d := time.Now().Add(30 * time.Minute).Truncate(time.Second)
		release := w.heldWrite(d)
		w.atActivate(fid, vid)
		w.setNow(time.Now().Add(time.Hour))
		w.fired(vid)
		rec := release()
		w.fired(vid)
		if runs := w.waitRuns(fid, 1); len(runs) != 1 || runs[0]["trigger_key"] != fl.AtKey(fid, rec, d) {
			t.Fatalf("runs %v, want one of %s", w.keys(fid), fl.AtKey(fid, rec, d))
		}
	})
}

// TestAtReachBeforeList (T3): a pass writes its reach before its first page and its cursor after its last; a page refused (503, or 409 for a page
// PostgreSQL aborted) leaves the cursor where it was, the reach written; an earlier clock never moves the reach back.
func TestAtReachBeforeList(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("reach", "due_at", "")
		t1, t2, t3 := atDue(began, 0), atDue(began, 1), atDue(began, 2)
		var mu sync.Mutex
		var seen []string
		fail := 0
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if !tappedScan(r) {
				next.ServeHTTP(rw, r)
				return
			}
			what := r.Method + " " + r.URL.Path
			if r.Method == http.MethodGet && !postgres.SerialRead(r.Context()) {
				what += " next" // the read of the next due, after the pass (nextPass): no page of it
			}
			if r.Method == http.MethodPatch {
				b, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(b))
				for _, k := range []string{fl.FieldScanReach, fl.FieldScannedUntil} {
					if strings.Contains(string(b), k) {
						what = "PATCH " + k
					}
				}
			}
			mu.Lock()
			seen = append(seen, what)
			code := fail
			mu.Unlock()
			if r.Method == http.MethodGet && r.URL.Path == "/receipts" && code != 0 {
				rw.Header().Set("Content-Type", "application/problem+json")
				rw.WriteHeader(code)
				_, _ = rw.Write([]byte(`{"code":"contention"}`))
				return
			}
			next.ServeHTTP(rw, r)
		})
		pass := func(now time.Time, code int) {
			t.Helper()
			mu.Lock()
			seen, fail = nil, code
			mu.Unlock()
			w.setNow(now)
			var wait *outbox.WaitError
			if err := w.scanMarked(vid); !errors.As(err, &wait) {
				t.Fatalf("the pass answered %v, want RetryAt", err)
			}
		}
		for _, code := range []int{http.StatusServiceUnavailable, http.StatusConflict} {
			pass(t2, code)
			if reach, cur := w.flowTime(fid, fl.FieldScanReach), w.flowTime(fid, fl.FieldScannedUntil); !reach.Equal(t2) || !cur.Equal(began) {
				t.Errorf("a page answered %d: the reach %s (want %s), the cursor %s (want %s)", code, reach, t2, cur, began)
			}
		}
		pass(t1, 0) // a clock before the reach: the window (cursor, t1] is listed, the reach stays
		if reach, cur := w.flowTime(fid, fl.FieldScanReach), w.flowTime(fid, fl.FieldScannedUntil); !reach.Equal(t2) || !cur.Equal(t1) {
			t.Errorf("an earlier clock: the reach %s (want %s), the cursor %s (want %s)", reach, t2, cur, t1)
		}
		pass(t3, 0)
		mu.Lock()
		got := slices.Clone(seen)
		mu.Unlock()
		reach, first, last, cursor := slices.Index(got, "PATCH "+fl.FieldScanReach), slices.Index(got, "GET /receipts"), -1, slices.Index(got, "PATCH "+fl.FieldScannedUntil)
		for i, s := range got {
			if s == "GET /receipts" {
				last = i
			}
		}
		if reach < 0 || first < 0 || reach > first || cursor < last {
			t.Errorf("the requests of a pass: %v, want the reach before the first page and the cursor after the last", got)
		}
		if r := w.flowTime(fid, fl.FieldScanReach); !r.Equal(t3) {
			t.Errorf("the reach %s, want %s", r, t3)
		}
	})
}

// TestAtDueRowNotReachedEnds (T4): a record due after the reach leaves its row, which is delivered with no run; the pass that reaches it makes the run.
func TestAtDueRowNotReachedEnds(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("ahead", "due_at", "")
		w.setNow(atDue(began, 0))
		w.fired(vid)
		rec := w.invoice("due_at", atDue(began, 1), "")
		if n := w.dueRows(rec, vid); n != 1 {
			t.Fatalf("%d rows tagged due:%s for the write", n, vid)
		}
		w.quiet()
		if got := w.keys(fid); len(got) != 0 {
			t.Fatalf("runs %v before the reach passed the date", got)
		}
		w.setNow(atDue(began, 1).Add(time.Hour))
		w.fired(vid)
		if got, want := w.keys(fid), []string{fl.AtKey(fid, rec, atDue(began, 1))}; !slices.Equal(got, want) {
			t.Fatalf("runs %v, want %v", got, want)
		}
	})
}

// TestAtTagOnlyWhenWatched (T5): a write of a record with a date after the activation is tagged; a write of another resource, a record with no date,
// a delete and a write that rolled back are not.
func TestAtTagOnlyWhenWatched(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		_, vid, began := w.atFlow("watched", "due_at", "")
		due := atDue(began, 0)
		tagged := w.invoice("due_at", due, "")
		refund := w.make("/refunds", `{"amount":1}`)
		none := w.make("/receipts", `{"note":"no date"}`)
		gone := w.invoice("due_at", due, "")
		_, h, _ := hdo(t, "GET", w.base+"/receipts/"+gone, "")
		if code, _, b := hdo(t, "DELETE", w.base+"/receipts/"+gone, "", "If-Match", h.Get("ETag")); code >= 300 {
			t.Fatalf("delete: %d %s", code, b)
		}
		var rolled string
		err := Do(w.app.Context(t.Context()), As(ann), func(tx Tx) error {
			rec, err := tx.Create("receipt", map[string]any{"due_at": stored("due_at", due)})
			if err != nil {
				return err
			}
			rolled, _ = rec["id"].(string)
			return errors.New("rolled back")
		})
		if err == nil || rolled == "" {
			t.Fatalf("the rolled back write: %v %q", err, rolled)
		}
		for _, c := range []struct {
			name, rec string
			want      int
		}{{"a date after the activation", tagged, 1}, {"a refund", refund, 0}, {"no date", none, 0}, {"deleted (its create's row alone)", gone, 1}, {"rolled back", rolled, 0}} {
			if n := w.dueRows(c.rec, vid); n != c.want {
				t.Errorf("%s: %d rows tagged, want %d", c.name, n, c.want)
			}
		}
	})
}

// TestAtRowAndScanOneRun (T8): a date edited to before the reach has its run from its row with no pass; a pass that lists it again makes no second.
func TestAtRowAndScanOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("both", "due_at", "")
		rec := w.invoice("due_at", atDue(began, 3), "")
		w.setNow(atDue(began, 1))
		w.fired(vid)
		w.patchInvoice(rec, `{"due_at":"`+stored("due_at", atDue(began, 0))+`"}`)
		want := fl.AtKey(fid, rec, atDue(began, 0))
		if runs := w.waitRuns(fid, 1); runs[0]["trigger_key"] != want {
			t.Fatalf("the run of the row: %v, want %s", runs[0]["trigger_key"], want)
		}
		w.rewind(vid, began) // a pass that lists the date again: its create meets the key (409 trigger_key)
		w.fired(vid)
		w.quiet()
		if got := w.keys(fid); !slices.Equal(got, []string{want}) {
			t.Fatalf("runs %v, want %s alone", got, want)
		}
	})
}

// TestAtUntaggedEditPastNoRun (T9, FlowAt C6b): the row of a write whose date was after the activation, delivered after an edit (with no row) moved the
// date to the activation instant or before it, makes no run and tries none: the delivery's own check, the Match's being on.
func TestAtUntaggedEditPastNoRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct {
			name string
			back time.Duration
		}{{"before", time.Hour}, {"at", 0}} {
			t.Run(c.name, func(t *testing.T) {
				w := newAtWorld(t, mk)
				refused := logged(t)
				fid, vid, began := w.atFlow("edited-"+c.name, "due_at", "")
				act := w.activatedAt(vid)
				gate := make(chan struct{})
				var open sync.Once
				t.Cleanup(func() { open.Do(func() { close(gate) }) })
				tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet && r.URL.Path == "/flow_versions/"+vid && !tappedScan(r) {
						<-gate // the app's delivery of the row waits for the edit and the pass
					}
					next.ServeHTTP(rw, r)
				})
				rec := w.invoice("due_at", atDue(began, 0), "")
				w.patchInvoice(rec, `{"due_at":"`+stored("due_at", act.Add(-c.back))+`"}`)
				w.setNow(atDue(began, 1))
				w.fired(vid)
				open.Do(func() { close(gate) })
				w.quiet()
				if got := w.keys(fid); len(got) != 0 {
					t.Fatalf("runs %v of a date at or before the activation", got)
				}
				if n := refused("a date's run was refused"); n != 0 {
					t.Errorf("%d creates of a date at or before the activation tried", n)
				}
			})
		}
	})
}

// TestAtActivationInstantNotDue (T10): a due equal to the activation instant has no row, no run from the scan, and its create is refused
// before_activation: the dues of a version are those after its activation.
func TestAtActivationInstantNotDue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, _ := w.atFlow("instant", "due_at", "")
		act := w.activatedAt(vid)
		rec := w.invoice("due_at", act, "")
		w.setNow(act.Add(time.Hour))
		w.fired(vid)
		w.quiet()
		if n, got := w.dueRows(rec, vid), w.keys(fid); n != 0 || len(got) != 0 {
			t.Fatalf("%d rows tagged, runs %v, for the activation instant", n, got)
		}
		code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs",
			`{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","record_id":"`+rec+`","trigger_key":"`+fl.AtKey(fid, rec, act)+`"}`)
		if code != 422 || !strings.Contains(b, "before_activation") {
			t.Errorf("the create of the activation instant: %d %s, want 422 before_activation", code, b)
		}
	})
}
