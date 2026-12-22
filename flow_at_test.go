// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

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
			{`{"at":{"resource":"receipt","field":"due_at"},"criteria":{"field":"$old.amount","gt":1}}`, tr + "/criteria/field unknown_path"}, // 18.56: a date follows no write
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
