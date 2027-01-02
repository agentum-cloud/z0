// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/agentum-cloud/z0/internal/testdb"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- flow_at ----

// A version whose trigger has `at` makes one run for each record whose date field plus the offset comes due, once for the flow, the record and
// the instant, whoever scans; the dates are read as the flow's account reads them; a date edited before its run exists moves it, after does not.

// Receipt is the resource the dates of these tests are on: due_at (a time) and due_date (a date) are filterable, plain_at is not, pin is a Secret.
type Receipt struct{ Schema }

func (Receipt) Fields() []Field {
	return []Field{Time("due_at").Filter().Optional(), Date("due_date").Filter().Optional(), Time("plain_at").Optional(), Int("amount").Optional(),
		String("note").MaxLen(20).Optional(), String("pin").Secret().Optional()}
}

func init() { rowsOf[reflect.TypeOf(Receipt{})] = "[" + allowRow + "]" }

// atOffset is the offset of the triggers of these tests: a date is due at 09:00 UTC of its day, a time 9 hours after it.
const atOffset = 9 * time.Hour

var atKinds = []struct{ name, field string }{{"time", "due_at"}, {"date", "due_date"}}

func newAtWorld(t *testing.T, mk appMaker) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, Receipt{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
}

// atDue is the n-th due instant of a test: 09:00 UTC of the (2+n)-th day after the world began, so none is due when the version is activated.
func atDue(began time.Time, n int) time.Time {
	return began.UTC().Truncate(24*time.Hour).AddDate(0, 0, 2+n).Add(atOffset)
}

func atTrigger(field, extra string) string {
	return `{"at":{"resource":"receipt","field":"` + field + `","offset":"9h"}` + extra + `}`
}

// invoiceRows: a person may do everything with invoices, and the flow of id grant reads them whole.
func invoiceRows(grant string) string {
	return `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
		`{"key":"flow","when":{"field":"$actor.id","eq":"` + grant + `"},"then":{"effect":"allow"}}]`
}

// stored is the value of the field whose date plus atOffset is due.
func stored(field string, due time.Time) string {
	v := due.UTC().Add(-atOffset)
	if field == "due_date" {
		return v.Format(time.DateOnly)
	}
	return v.Format(time.RFC3339Nano)
}

func (w *flowWorld) invoice(field string, due time.Time, extra string) string {
	w.t.Helper()
	return w.make("/receipts", `{"`+field+`":"`+stored(field, due)+`"`+extra+`}`)
}

func (w *flowWorld) patchInvoice(id, body string) {
	w.t.Helper()
	_, h, _ := hdo(w.t, "GET", w.base+"/receipts/"+id, "")
	if code, _, b := hdo(w.t, "PATCH", w.base+"/receipts/"+id, body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
		w.t.Fatalf("patch %s: %d %s", id, code, b)
	}
}

// atSetup makes the flow and its version, and opens the invoices to the flow; atActivate puts it in force with the clock before the activation (the row
// that the activation leaves scans nothing) and answers when its scan began.
func (w *flowWorld) atSetup(name, trigger string) (fid, vid string) {
	w.t.Helper()
	fid, vid = w.flow(name, trigDef(trigger, "1h"))
	activate(w.t, w.app, "", Receipt{}, invoiceRows(fid))
	w.rows(fid)
	return fid, vid
}

func (w *flowWorld) atActivate(fid, vid string) time.Time {
	w.t.Helper()
	w.setNow(time.Now().Add(-time.Hour))
	w.activateVersion(vid)
	return w.cursorOf(fid)
}

func (w *flowWorld) atFlow(name, field, extra string) (fid, vid string, began time.Time) {
	fid, vid = w.atSetup(name, atTrigger(field, extra))
	return fid, vid, w.atActivate(fid, vid)
}

func atKeys(fid string, recs map[string]time.Time) []string {
	var out []string
	for id, due := range recs {
		out = append(out, fl.AtKey(fid, id, due))
	}
	slices.Sort(out)
	return out
}

// TestDateTriggerOncePerDue: two scanners that ask at once make one run of a record's due instant, and a later scan the run of the next one.
func TestDateTriggerOncePerDue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, k := range atKinds {
			t.Run(k.name, func(t *testing.T) {
				w := newAtWorld(t, mk)
				fid, vid, began := w.atFlow("once", k.field, "")
				a, b, c := w.invoice(k.field, atDue(began, 0), ""), w.invoice(k.field, atDue(began, 1), ""), w.invoice(k.field, atDue(began, 2), "")
				w.setNow(atDue(began, 0).Add(time.Hour))
				var wg sync.WaitGroup
				for range 2 {
					wg.Go(func() { w.fired(vid) })
				}
				wg.Wait()
				if got, want := w.keys(fid), atKeys(fid, map[string]time.Time{a: atDue(began, 0)}); !slices.Equal(got, want) {
					t.Fatalf("runs %v, want %v", got, want)
				}
				run := w.runsOf(fid, 0)[0]
				if in, _ := run["input"].(map[string]any); run["record_id"] != a || run["flow_version_id"] != vid || in["id"] != a {
					t.Errorf("the run: %v", run)
				}
				w.setNow(atDue(began, 1).Add(time.Hour))
				w.fired(vid)
				w.fired(vid)
				if got, want := w.keys(fid), atKeys(fid, map[string]time.Time{a: atDue(began, 0), b: atDue(began, 1)}); !slices.Equal(got, want) {
					t.Errorf("runs %v, want %v (record %s is not due)", got, want, c)
				}
				if cur := w.cursorOf(fid); !cur.Equal(atDue(began, 1).Add(time.Hour)) {
					t.Errorf("the cursor is %s", cur)
				}
			})
		}
	})
}

// TestEditedDueMovesTheRun: a date edited before its run exists moves it: the run is for the new instant, and the old one makes none.
func TestEditedDueMovesTheRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("moved", "due_at", "")
		a := w.invoice("due_at", atDue(began, 4), "")
		w.setNow(atDue(began, 0).Add(time.Hour))
		w.fired(vid)
		w.patchInvoice(a, `{"due_at":"`+stored("due_at", atDue(began, 1))+`"}`)
		w.setNow(atDue(began, 1).Add(time.Hour))
		w.fired(vid)
		w.setNow(atDue(began, 5))
		w.fired(vid)
		if got, want := w.keys(fid), atKeys(fid, map[string]time.Time{a: atDue(began, 1)}); !slices.Equal(got, want) {
			t.Fatalf("runs %v, want %v", got, want)
		}
	})
}

// TestNoPastOnActivate: a date that is past when the version is activated makes no run, and no edit of the record makes one, nor tries to (no
// create refused before_activation in the log).
func TestNoPastOnActivate(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		refused := logged(t)
		fid, vid := w.atSetup("future", atTrigger("due_at", ""))
		old := w.invoice("due_at", time.Now().Add(-72*time.Hour), "")
		w.atActivate(fid, vid)
		w.patchInvoice(old, `{"note":"touched"}`) // written after the cursor (the instant of the activation), its date is before the activation
		w.setNow(time.Now().Add(time.Hour))
		w.fired(vid)
		w.setNow(time.Now().Add(2 * time.Hour))
		w.fired(vid)
		if got := w.keys(fid); len(got) != 0 {
			t.Fatalf("runs %v", got)
		}
		soon := w.invoice("due_at", time.Now().Add(150*time.Minute), "") // the control: a date after the activation, now due
		w.setNow(time.Now().Add(3 * time.Hour))
		w.fired(vid)
		if got := w.keys(fid); len(got) != 1 || !strings.Contains(got[0], soon) {
			t.Errorf("runs %v, want one for %s", got, soon)
		}
		w.quiet()
		if n := refused("a date's run was refused"); n != 0 {
			t.Errorf("%d refused creates for the date before the activation", n)
		}
	})
}

// TestAtVersionTriggerType: a version with an `at` trigger stores trigger_type at:<resource>, and the activation copies it to the flow.
func TestAtVersionTriggerType(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid := w.atSetup("typed", atTrigger("due_at", ""))
		if _, v := w.call("GET", "/flow_versions/"+vid, ""); v["trigger_type"] != "at:receipt" {
			t.Errorf("the version's trigger_type is %v", v["trigger_type"])
		}
		w.atActivate(fid, vid)
		if _, f := w.call("GET", "/flows/"+fid, ""); f["trigger_type"] != "at:receipt" {
			t.Errorf("the flow's trigger_type is %v", f["trigger_type"])
		}
	})
}

// TestAtMissedWindowRunsOnce: a window of three days with several dates in it makes one run for each record, and a second scan makes none.
func TestAtMissedWindowRunsOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid := w.atSetup("outage", atTrigger("due_date", ""))
		began := time.Now() // the records are written before the version is in force: only the window of the dates finds them, not the one of the writes
		want := map[string]time.Time{}
		for i := range 3 {
			want[w.invoice("due_date", atDue(began, i), "")] = atDue(began, i)
		}
		w.atActivate(fid, vid)
		w.setNow(atDue(began, 0).Add(72 * time.Hour))
		w.fired(vid)
		w.fired(vid)
		w.setNow(atDue(began, 0).Add(73 * time.Hour))
		w.fired(vid)
		if got := w.keys(fid); !slices.Equal(got, atKeys(fid, want)) {
			t.Fatalf("runs %v, want %v", got, atKeys(fid, want))
		}
	})
}

// TestDueIntoThePastRunsAtTheWrite: a date that is edited into the past, after the activation and before the cursor, has its run from the row of the
// write (the scans of the app already reached past it).
func TestDueIntoThePastRunsAtTheWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(100 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newAtWorld(t, mk)
		fid, vid := w.atSetup("past", atTrigger("due_at", ""))
		a := w.invoice("due_at", time.Now().Add(48*time.Hour), "")
		w.activateVersion(vid)
		active := time.Now() // after the activation was written: no date at or after it is before the version
		eventually(t, "the scan passed the activation", func() bool { return w.cursorOf(fid).After(active.Add(400 * time.Millisecond)) })
		w.patchInvoice(a, `{"due_at":"`+stored("due_at", active)+`"}`)
		if runs := w.waitRuns(fid, 1); runs[0]["record_id"] != a {
			t.Fatalf("the run: %v", runs[0])
		}
	})
}

// TestEditAfterRunDoesNotMove: once the run of a date exists, editing the date changes it not: the run keeps the instant of its key and its input.
func TestEditAfterRunDoesNotMove(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("kept", "due_at", "")
		a := w.invoice("due_at", atDue(began, 0), `,"amount":5`)
		w.setNow(atDue(began, 0).Add(time.Hour))
		w.fired(vid)
		w.patchInvoice(a, `{"due_at":"`+stored("due_at", atDue(began, 3))+`","amount":9}`)
		w.setNow(atDue(began, 4))
		w.fired(vid)
		runs := w.runsOf(fid, 0)
		if in, _ := runs[0]["input"].(map[string]any); len(runs) != 1 || runs[0]["trigger_key"] != fl.AtKey(fid, a, atDue(began, 0)) || in["amount"] != float64(5) {
			t.Fatalf("runs %v", runs)
		}
	})
}

// TestDueMovedAtCreate: the create of the run reads the record again in its own transaction: a date that is not the instant of the key, a record that is
// gone and a record of another id are no run.
func TestDueMovedAtCreate(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("moved-at-create", "due_at", "")
		create := func(record string, key string) (int, string) {
			code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs",
				`{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","record_id":"`+record+`","trigger_key":"`+key+`"}`)
			return code, b
		}
		a, gone := w.invoice("due_at", atDue(began, 0), ""), w.invoice("due_at", atDue(began, 0), "")
		w.patchInvoice(a, `{"due_at":"`+stored("due_at", atDue(began, 1))+`"}`) // between the scan that read the old date and the create
		_, h, _ := hdo(t, "GET", w.base+"/receipts/"+gone, "")
		hdo(t, "DELETE", w.base+"/receipts/"+gone, "", "If-Match", h.Get("ETag"))
		for name, c := range map[string]struct{ record, key string }{
			"the old date":     {a, fl.AtKey(fid, a, atDue(began, 0))},
			"a deleted record": {gone, fl.AtKey(fid, gone, atDue(began, 0))},
			"another record":   {a, fl.AtKey(fid, gone, atDue(began, 1))},
		} {
			if code, b := create(c.record, c.key); code != 422 || !strings.Contains(b, "due_moved") {
				t.Errorf("%s: %d %s", name, code, b)
			}
		}
		if code, b := create(a, fl.AtKey(fid, a, atDue(began, 1))); code != 201 {
			t.Errorf("the date it has: %d %s", code, b)
		}
		if got := w.keys(fid); len(got) != 1 {
			t.Errorf("runs %v", got)
		}
	})
}

// TestAtScanIsMasked: the scan reads as the flow's account: a record it may not read makes no run, a field it may not read is not in the input and
// leaves a criteria undetermined, whatever its value.
func TestAtScanIsMasked(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		trig := func(criteria string) string { return atTrigger("due_at", `,"criteria":`+criteria) }
		byAmount, vAmount := w.atSetup("by-amount", trig(`{"field":"$input.amount","gt":100}`))
		byNote, vNote := w.atSetup("by-note", trig(`{"field":"$input.note","eq":"a"}`))
		rows := `[{"key":"hide","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"note","eq":"secret"}]},"then":{"effect":"deny"}},` +
			`{"key":"flows","when":{"all":[{"field":"$actor.id","in":["` + byAmount + `","` + byNote + `"]},{"field":"$request.action","in":["get","list"]}]},` +
			`"then":{"effect":"allow","fields":["note","due_at","due_date"]}},` +
			`{"key":"internal","when":{"field":"$request.handler","eq":"z0_flow"},"then":{"effect":"allow"}},` + // what the scan must not be: the engine's own bookkeeping
			`{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]`
		doc := tableOf(rows)
		doc["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
		activateTable(t, w.app, "", Receipt{}, doc)
		began := w.atActivate(byAmount, vAmount)
		w.activateVersion(vNote)
		due := atDue(began, 0)
		small := w.invoice("due_at", due, `,"amount":7,"note":"a"`)
		big := w.invoice("due_at", due, `,"amount":700,"note":"b"`)
		w.invoice("due_at", due, `,"amount":700,"note":"secret"`)
		w.setNow(due.Add(time.Hour))
		w.fired(vAmount)
		w.fired(vNote)
		if got := w.keys(byAmount); len(got) != 0 {
			t.Errorf("a criteria on a field the flow cannot read made runs %v", got)
		}
		runs := w.runsOf(byNote, 0)
		if len(runs) != 1 || runs[0]["record_id"] != small {
			t.Fatalf("runs %v, want one for the record %s alone (%s fails the criteria, the secret one is unreadable)", runs, small, big)
		}
		if in, _ := runs[0]["input"].(map[string]any); in["note"] != "a" || in["amount"] != nil || in["pin"] != nil {
			t.Errorf("the input holds a field the flow cannot read: %v", in)
		}
	})
}

// TestAtScanPagesAll: more records than a page are all scanned: no silent cap.
func TestAtScanPagesAll(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("many", "due_at", "")
		for range 201 {
			w.invoice("due_at", atDue(began, 0), "")
		}
		w.setNow(atDue(began, 0).Add(time.Hour))
		w.fired(vid)
		n := 0
		for cursor := ""; ; {
			_, page := w.call("GET", "/flow_runs?limit=200&flow_id="+fid+"&cursor="+cursor, "")
			items, _ := page["items"].([]any)
			n += len(items)
			if cursor, _ = page["next"].(string); cursor == "" {
				break
			}
		}
		if n != 201 {
			t.Fatalf("%d runs of 201 due records", n)
		}
	})
}

// TestAtWhileLiveIsSkipped: a record whose run is live has no second run for another date (one run per flow and record), with a line in the log; a flow
// that allows several makes it.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAtWhileLiveIsSkipped(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		skipped := logged(t)
		fid, vid, began := w.atFlow("one", "due_at", "")
		many := w.make("/flows", `{"name":"many","one_run_per_record":false}`)
		mv := w.make("/flow_versions", `{"flow_id":"`+many+`","definition":`+trigDef(atTrigger("due_at", ""), "1h")+`}`)
		activate(t, w.app, "", Receipt{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flow","when":{"field":"$actor.id","in":["`+fid+`","`+many+`"]},"then":{"effect":"allow"}}]`)
		w.rows(many)
		w.activateVersion(mv)
		a := w.invoice("due_at", atDue(began, 0), "")
		w.setNow(atDue(began, 0).Add(time.Hour))
		w.fired(vid)
		w.fired(mv)
		w.patchInvoice(a, `{"due_at":"`+stored("due_at", atDue(began, 1))+`"}`)
		w.quiet() // the rows of the patch are delivered under the old reach, before the scans below: one try of the date per flow
		w.setNow(atDue(began, 1).Add(time.Hour))
		w.fired(vid)
		w.fired(mv)
		if got := w.keys(fid); len(got) != 1 {
			t.Errorf("the flow of one live run: %v", got)
		}
		if got := w.keys(many); len(got) != 2 {
			t.Errorf("the flow of several: %v", got)
		}
		if n := skipped("a date made no run"); n != 1 {
			t.Errorf("%d lines for the skipped date, want 1", n)
		}
	})
}

// TestAtManualStart: a person starts an `at` flow on a record as for an event flow: the record is the input, the criteria are judged on it.
func TestAtManualStart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("hand", "due_at", `,"criteria":{"field":"$input.amount","gt":100}`)
		big, small := w.invoice("due_at", atDue(began, 3), `,"amount":700`), w.invoice("due_at", atDue(began, 3), `,"amount":7`)
		code, m := w.call("POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+big+`"}`)
		if in, _ := m["input"].(map[string]any); code != 201 || m["record_id"] != big || m["started_by"] != "ann" || in["id"] != big {
			t.Fatalf("a manual start: %d %v", code, m)
		}
		if code, m := w.call("POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+small+`"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
			t.Errorf("criteria: %d %v", code, m)
		}
		if code, m := w.call("POST", "/flow_runs", `{"flow_id":"`+fid+`","record_id":"7c9e6679-7425-40de-944b-e07fc1f90ae7"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "unknown_reference") {
			t.Errorf("no record: %d %v", code, m)
		}
	})
}

// TestAtRunChain: a run of a date has no starter and an empty chain: a row that asks for the direct row refuses its call, and a row that names the flow
// allows it; the record it is for is the run's own.
func TestAtRunChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct{ name, rows, want string }{
			{"direct", `[{"key":"direct","when":{"all":[{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}}]`, fl.RunIncident},
			{"flow", "", fl.RunCompleted},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newAtWorld(t, mk)
				fid, vid := w.flow("chain", `{"trigger":`+atTrigger("due_at", "")+`,"steps":[`+mkStep+`]}`)
				activate(t, w.app, "", Receipt{}, invoiceRows(fid))
				if c.rows == "" {
					w.rows(fid)
				} else {
					activate(t, w.app, "", Refund{}, c.rows)
				}
				began := w.atActivate(fid, vid)
				a := w.invoice("due_at", atDue(began, 0), "")
				w.setNow(atDue(began, 0).Add(time.Hour))
				w.fired(vid)
				run := w.waitRuns(fid, 1)[0]
				if got := w.ends(run["id"].(string)); got != c.want {
					t.Fatalf("the run is %s, want %s: %v", got, c.want, w.steps(run["id"].(string)))
				}
				if run["started_by"] != nil && run["started_by"] != "" || run["started_via"] != nil || run["record_id"] != a {
					t.Errorf("the run: %v", run)
				}
				if n := len(w.refunds()); (c.want == fl.RunCompleted) != (n == 1) {
					t.Errorf("%d refunds", n)
				}
			})
		}
	})
}

// TestAtSaveRefusals: what a date trigger may not be, each at its pointer.
func TestAtSaveRefusals(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid := w.make("/flows", `{"name":"refusals"}`)
		const (
			tr  = "/definition/trigger"
			end = `,"steps":[{"stepId":"hold","delay":"1h"}]}`
		)
		for _, c := range []struct{ trigger, want string }{
			{`{"at":{"resource":"nope","field":"due_at"}}`, tr + "/at/resource unknown_resource"},
			{`{"at":{"resource":"flow_run","field":"due_at"}}`, tr + "/at/resource module_resource"},
			{`{"at":{"resource":"receipt","field":"plain_at"}}`, tr + "/at/field unindexed_read"},
			{`{"at":{"resource":"receipt","field":"pin"}}`, tr + "/at/field unknown_path"},
			{`{"at":{"resource":"receipt","field":"nope"}}`, tr + "/at/field unknown_path"},
			{`{"at":{"resource":"receipt","field":"amount"}}`, tr + "/at/field not_a_time"},
			{`{"at":{"resource":"receipt","field":"due_at","offset":"soon"}}`, tr + "/at/offset bad_duration"},
			{`{"at":{"resource":"receipt","field":"due_at","offset":5}}`, tr + "/at/offset bad_duration"},
			{`{"at":{"resource":"receipt","field":"due_at","extra":1}}`, tr + "/at/extra unknown_key"},
			{`{"at":{"resource":"receipt","field":"due_at"},"fields":["amount"]}`, tr + "/fields schema"},
			{`{"at":{"resource":"receipt","field":"due_at"},"type":"receipt.create"}`, tr + " one_of"},
			{`{"at":{"resource":"receipt","field":"due_at"},"schedule":{"every":"1h"}}`, tr + " one_of"},
			{`{"at":{"resource":"receipt","field":"due_at"},"criteria":{"field":"$input.nope","gt":1}}`, tr + "/criteria/field unknown_path"},
			{`{"at":{"resource":"receipt","field":"due_at"},"criteria":{"field":"$old.amount","gt":1}}`, tr + "/criteria/field unknown_path"}, // a date follows no write
			{`{"at":"due_at"}`, tr + "/at wrong_type"},
		} {
			code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":`+c.trigger+end+`}`)
			if got := faultsOf(m); code != 422 && code != 400 || !slices.ContainsFunc(got, func(g string) bool { return strings.HasPrefix(g, c.want) }) {
				t.Errorf("%s: %d %v, want %q", c.trigger, code, got, c.want)
			}
		}
		for _, ok := range []string{`{"resource":"receipt","field":"due_at","offset":"-720h"}`, `{"resource":"receipt","field":"due_date"}`, `{"resource":"receipt","field":"due_date","offset":"0s"}`} {
			def := `{"trigger":{"at":` + ok + `,"criteria":{"field":"$input.amount","gt":1}},"steps":[{"stepId":"hold","when":{"field":"$input.amount","gt":1},"delay":"1h"}]}`
			if code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+def+`}`); code != 201 {
				t.Errorf("%s: %d %v", ok, code, m)
			}
		}
	})
}

// ---- flow_at_late ----

// A date has its run however late the write that set it commits (Z0laws/FlowAt.lean, whose tests T1 to T10 are named below): a write of a watched record leaves a row in its own
// transaction, delivered after its commit, which makes the run when a scan already reached past the date; a scan moves its reach before it lists, and
// lists at SERIALIZABLE READ ONLY. A date at or before the activation makes no run on either path.

// tapMark marks the requests of a scan a test makes through its tap (scanMarked): the tap acts on them alone.
type tapMark struct{}

func tappedScan(r *http.Request) bool { return r.Context().Value(tapMark{}) != nil }

// scanMarked is the delivery of the row of the version's scan through the test's tap, its requests marked.
func (w *flowWorld) scanMarked(vid string, page func(context.Context) error) error {
	w.t.Helper()
	engine := &driver.Engine{Host: w.app.flow.Host, Tune: w.app.flow.Tune, Ops: w.app.flow.Ops}
	engine.Clock.Store(w.app.flow.Clock.Load())
	engine.Host.DatePage = func(ctx context.Context, d driver.Delivery, at fl.At, after string) ([]string, error) {
		ids, err := datePage(ctx, d, at, after)
		if err == nil {
			err = page(ctx)
		}
		return ids, err
	}
	r := &driver.Runner{Engine: engine, Ctx: context.WithValue(w.app.carry(w.t.Context()), tapMark{}, true), API: w.app.flow.Tapped(w.app.engineAPI)}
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
			mu.Unlock()
			next.ServeHTTP(rw, r)
		})
		pass := func(now time.Time, code int) {
			t.Helper()
			mu.Lock()
			seen, fail = nil, code
			mu.Unlock()
			w.setNow(now)
			var wait *outbox.WaitError
			if err := w.scanMarked(vid, func(context.Context) error {
				mu.Lock()
				defer mu.Unlock()
				seen = append(seen, "date page")
				if fail != 0 {
					return &model.Answer{Status: fail}
				}
				return nil
			}); !errors.As(err, &wait) {
				t.Fatalf("the pass answered %v, want RetryAt", err)
			}
		}
		for _, code := range []int{http.StatusServiceUnavailable, http.StatusConflict, http.StatusBadRequest} {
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
		reach, first, last, cursor := slices.Index(got, "PATCH "+fl.FieldScanReach), slices.Index(got, "date page"), -1, slices.Index(got, "PATCH "+fl.FieldScannedUntil)
		for i, s := range got {
			if s == "date page" {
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

// ---- flow_at_next ----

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

// TestAtNextDuePhantomCoveredByClamp (Lean FlowAt.cursor_covered, due_attempted): a pass answers RetryAt(min(next due, now + P)). Its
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

// TestAtNextDueOnePage: the read of the next due is one page of the records due within P, whoever writes how many. On a Sort()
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

// TestAtDateOnTimeWithPFiveMinutes: with P at five minutes, a date 30 s ahead runs within seconds of it: one written before the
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

// ---- flow_at_scan ----

// The scan state of an `at` version is its own row: a pass writes no row that the Match of a write reads, so it aborts no write that is open
// across it, and a pass of a version that was retired moves nothing of the version that replaced it.

// TestAPassAbortsNoOpenWrite: a write of the watched resource that began after the activation and is open across a pass is run once, whatever its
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

// TestAtCriteriaJudgedAtTheDue: the criteria of a date are judged at the due on both paths: a criterion on the instant of the judgement that holds at the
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

// TestARetiredPassMovesNoNewCursor: a pass of v1 that is held after its page while v2 is activated moves nothing of v2's scan when it ends: a record due in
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
			case held.Load() && !tappedScan(r) && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/flow_versions/"):
				<-rows // the delivery of a row of a write waits
			}
			next.ServeHTTP(rw, r)
		})
		now1 := atDue(began, 5)
		w.setNow(now1)
		done := make(chan error, 1)
		go func() {
			done <- w.scanMarked(v1, func(context.Context) error {
				if first.CompareAndSwap(false, true) {
					close(paged)
					<-gate
				}
				return nil
			})
		}()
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

// TestAScannedVersionIsDeletedWithItsRow: a version that was scanned and is retired is deleted (204) and its scan row goes with it (the edge is a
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

// TestAContentionIsRetriedNeverDone: a create of a run that answers 409 contention (it could not be serialized in its budget) is made again, for an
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

// ---- flow_at_serial ----

// TestAtScanPagesAreSerialReadOnly (FlowAt P5): every page of a scan is read at SERIALIZABLE READ ONLY, the second of two as the first (the store's
// side, View under the flag, is TestViewSerialRead); the read of the next due that ends the pass is not, at READ COMMITTED.
func TestAtScanPagesAreSerialReadOnly(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		_, vid, began := w.atFlow("pages", "due_at", "")
		for range 201 {
			w.invoice("due_at", atDue(began, 0), "")
		}
		var mu sync.Mutex
		var pages []bool
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if tappedScan(r) && r.Method == http.MethodGet && r.URL.Path == "/receipts" {
				if postgres.SerialRead(r.Context()) {
					t.Error("listed the due window again over HTTP")
				}
				mu.Lock()
				pages = append(pages, postgres.SerialRead(r.Context()))
				mu.Unlock()
			}
			next.ServeHTTP(rw, r)
		})
		w.setNow(atDue(began, 0).Add(time.Hour))
		var wait *outbox.WaitError
		if err := w.scanMarked(vid, func(ctx context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			pages = append(pages, postgres.SerialRead(ctx))
			return nil
		}); !errors.As(err, &wait) {
			t.Fatalf("the pass answered %v, want RetryAt", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(pages, []bool{true, true, false}) {
			t.Fatalf("the reads SERIALIZABLE READ ONLY: %v, want the two pages, then the next due's read at READ COMMITTED", pages)
		}
	})
}

// ---- flow_cursor ----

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

// activatedAt is the activated_at of the flow of the version, as its api answers it: the instant of the last activation (the pointer is the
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

// ---- flow_deadline ----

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

// ---- flow_schedule ----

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
	if _, err := testdb.Fixture(w.t, w.pool).Exec(w.t.Context(), `UPDATE flows SET schedule_started_at = $2 WHERE id = $1`, fid, at); err != nil {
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

// TestTheCursorIsTheEnginesAlone: no client writes the scan state of a version, on a create or a change of either field, though the table of the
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

// ---- flow_trigger ----

// A committed write starts the runs of the versions in force whose trigger it matches, once for each event and version; a person starts a
// run by hand; a flow has at most one live run for a record.

func trigDef(trigger string, delay string) string {
	return `{"trigger":` + trigger + `,"steps":[{"stepId":"hold","delay":"` + delay + `"}]}`
}

// logged keeps the messages the engine writes to the log, for the test.
func logged(t *testing.T) func(substr string) int {
	t.Helper()
	var mu sync.Mutex
	var msgs []string
	was := slog.Default()
	slog.SetDefault(slog.New(recorder{func(r slog.Record) { mu.Lock(); msgs = append(msgs, r.Message); mu.Unlock() }}))
	t.Cleanup(func() { slog.SetDefault(was) })
	return func(substr string) (n int) {
		mu.Lock()
		defer mu.Unlock()
		for _, m := range msgs {
			if strings.Contains(m, substr) {
				n++
			}
		}
		return n
	}
}

func (w *flowWorld) activateVersion(v string) {
	w.t.Helper()
	activateFlowVersion(w.t, w.base, v)
}

// activateFlowVersion puts a version in force: the flow's activate, with the flow's ETag and the version named in the body.
func activateFlowVersion(t *testing.T, base, v string) {
	t.Helper()
	_, _, vb := hdo(t, "GET", base+"/flow_versions/"+v, "")
	var ver struct {
		FlowID string `json:"flow_id"`
	}
	if err := json.Unmarshal([]byte(vb), &ver); err != nil || ver.FlowID == "" {
		t.Fatalf("the version %s: %s", v, vb)
	}
	_, h, _ := hdo(t, "GET", base+"/flows/"+ver.FlowID, "")
	if code, _, b := hdo(t, "POST", base+"/flows/"+ver.FlowID+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		t.Fatalf("activate: %d %s", code, b)
	}
}

// edit writes the refund by PATCH or PUT as ann and answers the status; it ends the test on any other than 200, so a write that did not land is
// never read as one that made no event.
func (w *flowWorld) edit(method, id, body string) int {
	w.t.Helper()
	_, h, _ := hdo(w.t, "GET", w.base+"/refunds/"+id, "")
	hs := []string{"If-Match", h.Get("ETag"), "Content-Type", "application/json"}
	if method == "PATCH" {
		hs[3] = "application/merge-patch+json"
	}
	code, _, b := hdo(w.t, method, w.base+"/refunds/"+id, body, hs...)
	if code != 200 {
		w.t.Fatalf("%s %s: %d %s", method, id, code, b)
	}
	return code
}

// runsOf are the runs of a flow, after the outbox had a moment to deliver.
func (w *flowWorld) runsOf(flowID string, wait time.Duration) []map[string]any {
	time.Sleep(wait)
	_, page := w.call("GET", "/flow_runs?flow_id="+flowID, "")
	var out []map[string]any
	items, _ := page["items"].([]any)
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

func (w *flowWorld) waitRuns(flowID string, n int) []map[string]any {
	w.t.Helper()
	var got []map[string]any
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); {
		if got = w.runsOf(flowID, 50*time.Millisecond); len(got) >= n {
			return got
		}
	}
	w.t.Fatalf("flow %s has %d runs, want %d", flowID, len(got), n)
	return nil
}

// TestOneEventOneRun: an event delivered twice makes one run (trigger_key event:version); the run knows the record and holds it as its input.
func TestOneEventOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"created","one_run_per_record":false}`) // the record may have several runs: the key alone makes one of an event
		vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
		w.rows(fid)
		w.activateVersion(vid)
		rec := w.make("/refunds", `{"amount":7}`)
		runs := w.waitRuns(fid, 1)
		if runs[0]["record_id"] != rec || runs[0]["started_by"] != "ann" || runs[0]["flow_version_id"] != vid {
			t.Fatalf("the run: %v", runs[0])
		}
		if in, _ := runs[0]["input"].(map[string]any); in["id"] != rec || in["amount"] != json.Number("7") && in["amount"] != float64(7) {
			t.Errorf("input %v", runs[0]["input"])
		}
		ev := Event{ID: "evt-1", Resource: "refund", RecordID: rec, Op: OpCreate, Actor: "ann"}
		r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI}
		for range 2 {
			if err := r.Trigger(ev, vid, ""); err != nil {
				t.Fatal(err)
			}
		}
		if got := w.runsOf(fid, 100*time.Millisecond); len(got) != 2 { // the real event's run and the one of evt-1
			t.Errorf("%d runs after two deliveries of one event, want 2 in all", len(got))
		}
	})
}

// TestRetiredVersionDoesNotFire: only the version in force fires: a draft never, and one an activation retired no more.
func TestRetiredVersionDoesNotFire(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1 := w.flow("created", trigDef(`{"type":"refund.create"}`, "1h"))
		w.rows(fid)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "2h")+`}`)
		_ = w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "3h")+`}`) // a draft
		w.activateVersion(v1)
		w.activateVersion(v2) // v1 is retired
		w.make("/refunds", `{"amount":7}`)
		w.waitRuns(fid, 1)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 || runs[0]["flow_version_id"] != v2 {
			t.Errorf("runs %v", runs)
		}
	})
}

// TestFieldsFilter: with fields, a run starts when one of them changed between the old and the new record.
func TestFieldsFilter(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("changed", trigDef(`{"type":"refund.patch","fields":["amount"]}`, "1s"))
		w.rows(fid)
		w.activateVersion(vid)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PATCH", rec, `{"amount":8}`)
		first := w.waitRuns(fid, 1)
		w.ends(first[0]["id"].(string))            // the first run is done
		w.edit("PATCH", rec, `{"amount":8}`)       // the same value
		w.edit("PATCH", rec, `{"note":"another"}`) // another field
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 {
			t.Errorf("%d runs, want 1", len(runs))
		}
	})
}

// TestUpdateAndPatchAreTwoEvents: a PUT is refund.update, a PATCH is refund.patch.
func TestUpdateAndPatchAreTwoEvents(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		upd, uv := w.flow("upd", trigDef(`{"type":"refund.update"}`, "1h"))
		pat, pv := w.flow("pat", trigDef(`{"type":"refund.patch"}`, "1h"))
		w.rows(upd)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+upd+`","`+pat+`"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(uv)
		w.activateVersion(pv)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PATCH", rec, `{"amount":8}`)
		w.waitRuns(pat, 1)
		w.quiet()
		if runs := w.runsOf(upd, 0); len(runs) != 0 {
			t.Fatalf("a patch started the update flow: %v", runs)
		}
		w.edit("PUT", rec, `{"amount":9}`)
		w.waitRuns(upd, 1)
		w.quiet()
		if runs := w.runsOf(pat, 0); len(runs) != 1 {
			t.Errorf("a put started the patch flow: %v", runs)
		}
	})
}

// TestOneLiveRunPerRecord: while a run of the flow lives for a record a second event makes no run and logs one line; after it is done a run is
// made; two flows of one record have a run each.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestOneLiveRunPerRecord(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		lines := logged(t)
		w := newFlowWorld(t, mk)
		a, av := w.flow("a", trigDef(`{"type":"refund.patch"}`, "2s"))
		b, bv := w.flow("b", trigDef(`{"type":"refund.patch"}`, "2s"))
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+a+`","`+b+`"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(av)
		w.activateVersion(bv)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PATCH", rec, `{"amount":8}`)
		w.waitRuns(a, 1)
		w.waitRuns(b, 1)
		w.edit("PATCH", rec, `{"amount":9}`) // while both live; edit ends the test on any answer but 200
		// a row not yet due by the database's clock, or a delivery waiting for its retry, is within two polls
		w.quiet()
		if runs := w.runsOf(a, 0); len(runs) != 1 || len(w.runsOf(b, 0)) != 1 {
			t.Fatalf("a second event made a run: %v", runs)
		}
		if n := lines("a run of the flow is live"); n != 2 { // one for each flow
			t.Errorf("%d log lines, want 2 (one for each flow)", n)
		}
		eventually(t, "the run of a is done", func() bool { runs := w.runsOf(a, 0); return len(runs) == 1 && runs[0]["status"] == fl.RunCompleted })
		w.edit("PATCH", rec, `{"amount":10}`)
		w.waitRuns(a, 2)
	})
}

// TestManualStartRefusals: a person's POST /flow_runs is refused 422 not_found for a record they cannot read, the same answer as for a record
// that is not there; 422 for a version not in force and for a record that fails the criteria, 403 with no create row; a good one makes a run.
func TestManualStartRefusals(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hand", trigDef(`{"type":"refund.update","criteria":{"field":"$input.amount","gt":100}}`, "1s"))
		w.rows(fid)
		rec := w.make("/refunds", `{"amount":7}`)
		big := w.make("/refunds", `{"amount":700}`)
		start := func(version, record string) (int, map[string]any) {
			return w.call("POST", "/flow_runs", `{"flow_version_id":"`+version+`","record_id":"`+record+`"}`)
		}
		if code, m := start(vid, big); code != 422 || !strings.Contains(m["detail"].(string)+toJSON(m["errors"]), "not_active") { // still a draft
			t.Errorf("a draft version: %d %v", code, m)
		}
		w.activateVersion(vid)
		if code, m := start(vid, rec); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
			t.Errorf("criteria: %d %v", code, m)
		}
		hidden := w.make("/refunds", `{"amount":9000}`)
		activate(t, w.app, "", Refund{}, `[{"key":"hide","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"amount","gt":8000}]},"then":{"effect":"deny"}},`+refundRows(fid)[1:])
		gone, nowhere := start(vid, hidden)
		code, absent := start(vid, "7c9e6679-7425-40de-944b-e07fc1f90ae7")
		if gone != 422 || code != 422 || !strings.Contains(toJSON(absent["errors"]), "unknown_reference") || absent["code"] != "hook_refused" {
			t.Errorf("a record that is not there: %d %v; unreadable: %d %v", code, absent, gone, nowhere)
		}
		for _, m := range []map[string]any{absent, nowhere} { // what differs by request only
			delete(m, "instance")
			delete(m, "request_id")
		}
		if toJSON(absent) != toJSON(nowhere) {
			t.Errorf("a record that may not be read is told from one that is not there:\n%v\n%v", nowhere, absent)
		}
		activate(t, w.app, "", Refund{}, refundRows(fid))
		code, m := start(vid, big)
		if code != 201 || m["record_id"] != big || m["started_by"] != "ann" {
			t.Fatalf("a good start: %d %v", code, m)
		}
		if got := w.ends(m["id"].(string)); got != fl.RunCompleted {
			t.Errorf("the run is %s", got)
		}
		activate(t, w.app, "", flowRun{}, `[{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]`)
		if code, m := start(vid, big); code != 403 {
			t.Errorf("no create row: %d %v", code, m)
		}
	})
}

// TestManualStartInputIsASnapshot: the input of a manual start is the starter's read of the record when the run is made; the record edited before
// the driver gets to the run changes nothing: the steps read the old value.
func TestManualStartInputIsASnapshot(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		mk1 := `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$input.amount"}}`
		fid, vid := w.flow("hand", `{"trigger":{"type":"refund.update"},"steps":[`+mk1+`]}`)
		w.rows(fid)
		w.activateVersion(vid)
		rec := w.make("/refunds", `{"amount":7}`)
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		code, m := w.call("POST", "/flow_runs", `{"flow_id":"`+fid+`","record_id":"`+rec+`"}`)
		if code != 201 {
			t.Fatalf("start: %d %v", code, m)
		}
		if w.edit("PATCH", rec, `{"amount":8}`) != 200 { // between the POST and the delivery
			t.Fatal("edit")
		}
		w.quiet() // both rows delivered as nothing, so the runner cannot meet the manual drive below on the key
		tuneOf(t).FlowStopped.Store(false)
		run := m["id"].(string)
		if err := (&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}).Drive(); err != nil {
			t.Fatal(err)
		}
		if in, _ := w.run(run)["input"].(map[string]any); in["amount"] != float64(7) {
			t.Errorf("the input of the run is %v, want the amount the starter read, 7", in)
		}
		var made []any
		for _, r := range w.refunds() {
			if r["id"] != rec {
				made = append(made, r["amount"])
			}
		}
		if len(made) != 1 || made[0] != float64(7) {
			t.Errorf("the step made refunds of %v, want one of 7", made)
		}
	})
}

// maskedRefundRows: a person reads a refund as the `fields` of starter show it and may do everything else; the flows of fids read it as those of
// flowSees show it.
func maskedRefundRows(fids []string, starter, flowSees string) string {
	get := func(key, who, fields string) string {
		return `{"key":"get-` + key + `","when":{"all":[` + who + `,{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow","fields":` + fields + `}}`
	}
	person := `{"field":"$request.kind","eq":"person"}`
	flow := `{"field":"$actor.id","in":["` + strings.Join(fids, `","`) + `"]}`
	return "[" + get("person", person, starter) + "," + get("flow", flow, flowSees) + `,{"key":"people","when":{"all":[` + person +
		`,{"field":"$request.action","in":["create","list","update","patch","pay"]}]},"then":{"effect":"allow"}}]`
}

// TestManualStartInputIsMasked: the input of a manual start holds the fields that BOTH the starter's get and the flow account's get show: a field
// hidden from either is absent from the stored input, from the answer of the start and from every later read, and the criteria are judged on that
// input, so a hidden field is undetermined and its value is no oracle.
func TestManualStartInputIsMasked(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hand", trigDef(`{"type":"refund.update"}`, "1h"))
		cid, cv := w.flow("gated", trigDef(`{"type":"refund.update","criteria":{"field":"$input.amount","gt":100}}`, "1h"))
		w.activateVersion(vid)
		w.activateVersion(cv)
		grant := func(starter, flowSees string) {
			doc := tableOf(maskedRefundRows([]string{fid, cid}, starter, flowSees))
			doc["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
			activateTable(t, w.app, "", Refund{}, doc)
		}
		start := func(version, record string) (int, map[string]any) {
			return w.call("POST", "/flow_runs", `{"flow_version_id":"`+version+`","record_id":"`+record+`"}`)
		}
		has := func(m map[string]any, k string) bool { _, ok := m[k]; return ok }

		grant(`["note","status"]`, `["amount","status"]`) // the starter's get hides the amount, the flow's hides the note
		rec := w.make("/refunds", `{"amount":700,"note":"n1"}`)
		if _, m := w.call("GET", "/refunds/"+rec, ""); has(m, "amount") || !has(m, "note") {
			t.Fatalf("the starter's get: %v", m)
		}
		code, m := start(vid, rec)
		in, _ := m["input"].(map[string]any)
		if code != 201 || has(in, "amount") || has(in, "note") || !has(in, "status") {
			t.Fatalf("a start with a field hidden from each side: %d %v", code, m)
		}
		if in, _ := w.run(m["id"].(string))["input"].(map[string]any); has(in, "amount") || has(in, "note") {
			t.Errorf("a later read of the run shows %v", in)
		}

		for _, seen := range [][2]string{{`["note","status"]`, `["amount","status"]`}, {`["amount","status"]`, `["note","status"]`}} { // the oracle, from either side
			grant(seen[0], seen[1])
			for _, amount := range []int{7, 700} {
				id := w.make("/refunds", `{"amount":`+itoa(amount)+`}`)
				if code, m := start(cv, id); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
					t.Errorf("amount %d hidden (%v): %d %v, want 422 criteria_not_met whatever the value", amount, seen, code, m)
				}
			}
		}
		grant(`["amount","status"]`, `["amount","status"]`) // the control: neither side hides it, so the criteria read it
		if code, m := start(cv, w.make("/refunds", `{"amount":700}`)); code != 201 {
			t.Errorf("the amount shown to both: %d %v", code, m)
		}
		if code, m := start(cv, w.make("/refunds", `{"amount":7}`)); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
			t.Errorf("a small amount shown to both: %d %v", code, m)
		}
	})
}

// TestManualStartBody: the body names exactly one of flow_id (the version in force of that flow) and flow_version_id, and the record: neither and
// both are 422 one_of, and the run made has both ids whichever was given.
func TestManualStartBody(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hand", trigDef(`{"type":"refund.update"}`, "1h"))
		other, ov := w.flow("other", trigDef(`{"type":"refund.update"}`, "1h"))
		draft, _ := w.flow("draft", trigDef(`{"type":"refund.update"}`, "1h")) // no version in force
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+fid+`","`+other+`"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(vid)
		w.activateVersion(ov)
		a := make([]string, 3)
		for i := range a {
			a[i] = w.make("/refunds", `{"amount":7}`)
		}
		start := func(body string) (int, map[string]any) { return w.call("POST", "/flow_runs", body) }
		for name, body := range map[string]string{
			"neither": `{"record_id":"` + a[0] + `"}`,
			"both":    `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","record_id":"` + a[0] + `"}`,
		} {
			if code, m := start(body); code != 422 || !strings.Contains(toJSON(m["errors"]), "one_of") {
				t.Errorf("%s: %d %v", name, code, m)
			}
		}
		if code, m := start(`{"flow_id":"` + draft + `","record_id":"` + a[0] + `"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "not_active") {
			t.Errorf("a flow with no version in force: %d %v", code, m)
		}
		if code, m := start(`{"flow_id":"7c9e6679-7425-40de-944b-e07fc1f90ae7","record_id":"` + a[0] + `"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "unknown_reference") {
			t.Errorf("a flow that is not there: %d %v", code, m)
		}
		if runs := append(w.runsOf(fid, 0), append(w.runsOf(other, 0), w.runsOf(draft, 0)...)...); len(runs) != 0 {
			t.Errorf("a refused start made a run: %v", runs)
		}
		if code, m := start(`{"flow_id":"` + fid + `","record_id":"` + a[0] + `"}`); code != 201 || m["flow_id"] != fid || m["flow_version_id"] != vid {
			t.Errorf("the flow's version in force: %d %v", code, m)
		}
		if code, m := start(`{"flow_version_id":"` + ov + `","record_id":"` + a[1] + `"}`); code != 201 || m["flow_id"] != other || m["flow_version_id"] != ov {
			t.Errorf("a version: %d %v", code, m)
		}
	})
}

func toJSON(x any) string { b, _ := json.Marshal(x); return string(b) }

// TestSelfTriggerNeverFires: a flow whose steps would make its own event is refused at the save; a flow that writes the record its trigger is
// about, as another event, makes no run of itself.
func TestSelfTriggerNeverFires(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"self"}`)
		code, _ := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+
			`{"trigger":{"type":"refund.create"},"steps":[`+stepMk+`]}}`)
		if code != 422 {
			t.Fatalf("a flow that creates what starts it: %d", code)
		}
		pid, pv := w.flow("payer", `{"trigger":{"type":"refund.update"},"steps":[{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$input.id"}}]}`)
		w.rows(pid)
		w.activateVersion(pv)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PUT", rec, `{"amount":8}`)
		w.waitRuns(pid, 1)
		w.quiet()
		if runs := w.runsOf(pid, 0); len(runs) != 1 {
			t.Errorf("%d runs", len(runs))
		}
		if paid, _ := paidRefunds(w); paid != 1 {
			t.Errorf("paid %d", paid)
		}
	})
}

var _ = context.Background

// TestOnePerRecordOfAnEngineRunIsTheFlows: the option of a run the engine makes is read from the flow in the transaction of the insert, whatever
// the body of the engine says: the owner may turn it on between the engine's read of the flow and the insert, and a run that did not ask for it
// must not go live then.
func TestOnePerRecordOfAnEngineRunIsTheFlows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		for _, c := range []struct {
			name           string
			flowOn, bodyOn bool
		}{{"on", true, false}, {"off", false, true}} {
			fid := w.make("/flows", `{"name":"`+c.name+`","one_run_per_record":`+strconv.FormatBool(c.flowOn)+`}`)
			vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.update"}`, "1h")+`}`)
			body := `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","started_by":"bob","trigger_key":"k-` + c.name + `","one_run_per_record":` + strconv.FormatBool(c.bodyOn) + `}`
			code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs", body)
			var run struct {
				One bool `json:"one_run_per_record"`
			}
			if err := json.Unmarshal([]byte(b), &run); code != 201 || err != nil || run.One != c.flowOn {
				t.Errorf("a flow with the option %v and a body that says %v: %d %s", c.flowOn, c.bodyOn, code, b)
			}
		}
	})
}

// A flow whose trigger is core's approval.create starts its run when a vote is made, as for an app's resource: the run holds
// the vote as its record and its input, started by the voter, and ends. An AI employee's module wakes a task on a vote this way.
// Law: FlowTrigger.activated_then_fires
func TestAVoteStartsTheFlowOfApprovalCreate(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}}, append([]Option{withOpenFlowRules(), asAnnUnlessOwner}, seedTables(openTables()...)...)...)
		fid, vid := w.flow("on-vote", trigDef(`{"type":"approval.create"}`, "1s"))
		w.activateVersion(vid)
		req := w.make("/approval_requests", `{"operation":"create_refund","input":{"amount":5},"expires_at":"`+inAnHour()+`"}`)
		vote := w.make("/approvals", `{"approval_request_id":"`+req+`","verdict":"approve"}`)
		run := w.waitRuns(fid, 1)[0]
		if in, _ := run["input"].(map[string]any); run["record_id"] != vote || run["started_by"] != "ann" || in["id"] != vote || in["approval_request_id"] != req {
			t.Fatalf("the run of the vote: %v", run)
		}
		if got := w.ends(run["id"].(string)); got != fl.RunCompleted {
			t.Errorf("the run is %s", got)
		}
	})
}

// TestMoreThan200VersionsOfAnEventTypeAreAllRead: the versions in force of one event type are read page by page, never cut at one page: with 201 of
// them, the newest still makes its run.
func TestMoreThan200VersionsOfAnEventTypeAreAllRead(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$request.kind","eq":"service"},"then":{"effect":"allow"}}]`)
		never := trigDef(`{"type":"refund.create","criteria":{"field":"$input.amount","gt":1000000}}`, "1h")
		for i := range 200 {
			_, v := w.flow("never"+strconv.Itoa(i), never)
			w.activateVersion(v)
		}
		last, v := w.flow("last", trigDef(`{"type":"refund.create"}`, "1h")) // the 201st, the newest
		w.activateVersion(v)
		w.make("/refunds", `{"amount":7}`)
		if runs := w.waitRuns(last, 1); len(runs) != 1 {
			t.Errorf("the newest of 201 versions made %d runs", len(runs))
		}
	})
}
