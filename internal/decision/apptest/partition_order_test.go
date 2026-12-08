// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/decision/fixture"
	"github.com/agentum-cloud/z0/internal/model"
)

// The order of the answers: the record of another partition is judged first, so a precondition (412, 304), a hook (422) or a file never
// tells of a record the asker cannot get: every answer is the 404 of an id that names nothing.

// etagOf is the ETag of an invoice as its holder reads it.
func (w *ptWorld) etagOf(tok, path string) string {
	w.T.Helper()
	code, _, hdr := w.Do(tok, "GET", path, "")
	if code != 200 {
		w.T.Fatalf("get %s as %s: %d", path, tok, code)
	}
	return hdr.Get("ETag")
}

// absent is the answer (status and body, ids cut) a request gets for an id that names no record.
func (w *ptWorld) absent(tok, method, path string, hdr ...string) (int, string) {
	w.T.Helper()
	code, out := w.Call(tok, method, path, `{"total":5,"firm_id":"`+w.A+`"}`, hdr...)
	return code, string(out)
}

func TestAStaleIfMatchOnAnotherPartitionIs404Not412(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		stale := w.etagOf(w.bea, "/invoices/"+w.invB)
		if got := w.status(w.bea, "PATCH", "/invoices/"+w.invB, `{"total":50}`, "If-Match", stale); got != 200 {
			t.Fatalf("bea patches B's invoice: %d", got)
		}
		fresh := w.etagOf(w.bea, "/invoices/"+w.invB)
		for _, c := range []struct{ method, body string }{
			{"PATCH", `{"total":60}`}, {"PUT", fmt.Sprintf(`{"total":60,"firm_id":%q}`, w.B)}, {"DELETE", ""},
		} {
			path := "/invoices/" + w.invB
			for _, tag := range []string{stale, fresh, `"999"`, `W/"1"`, `"x"`} {
				code, out := w.Call(w.lan, c.method, path, c.body, "If-Match", tag)
				want, wantOut := w.absent(w.lan, c.method, "/invoices/"+model.NewID(), "If-Match", tag)
				if code != 404 || code != want || !strings.Contains(string(out), "not_found") || !strings.Contains(wantOut, "not_found") {
					t.Errorf("lan %s B's invoice with If-Match %s: %d %s, want the answer of an absent id (%d)", c.method, tag, code, out, want)
				}
			}
		}
		// the holder is told: a stale tag is 412 where the record is its own
		for _, c := range []struct{ method, body string }{
			{"PATCH", `{"total":70}`}, {"PUT", fmt.Sprintf(`{"total":70,"firm_id":%q}`, w.B)}, {"DELETE", ""},
		} {
			if got := w.status(w.bea, c.method, "/invoices/"+w.invB, c.body, "If-Match", stale); got != 412 {
				t.Errorf("bea %s with a stale tag: %d, want 412", c.method, got)
			}
		}
		// a person of both partitions is told 412 of either
		if got := w.status(w.mai, "PATCH", "/invoices/"+w.invB, `{"total":70}`, "If-Match", stale); got != 412 {
			t.Errorf("mai patches B's invoice with a stale tag: %d, want 412", got)
		}
	})
}

func TestAnIfNoneMatchOfAnotherPartitionIs404Not304(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		tag := w.etagOf(w.bea, "/invoices/"+w.invB)
		// the get of a record has no 304 today: the holder gets 200 or, if one is added, 304; never another partition's asker
		if got := w.status(w.bea, "GET", "/invoices/"+w.invB, "", "If-None-Match", tag); got != 200 && got != 304 {
			t.Fatalf("bea gets B's invoice again with its tag: %d, want 200 or 304", got)
		}
		for _, id := range []string{w.invB, model.NewID()} {
			if got := w.status(w.lan, "GET", "/invoices/"+id, "", "If-None-Match", tag); got != 404 {
				t.Errorf("lan gets %s with the tag of B's invoice: %d, want 404", id, got)
			}
		}
		if got := w.status(w.lan, "GET", "/invoices/"+w.invB, "", "If-None-Match", "*"); got != 404 {
			t.Errorf("lan gets B's invoice with If-None-Match *: %d, want 404", got)
		}
	})
}

func TestAHookRefusalOnAnotherPartitionIs404Not422(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		tag := w.etagOf(w.bea, "/invoices/"+w.invB)
		// the hook refuses a write of 13 and a delete of a record that holds 99
		for _, c := range []struct{ method, body string }{
			{"PATCH", `{"total":13}`}, {"PUT", fmt.Sprintf(`{"total":13,"firm_id":%q}`, w.B)},
		} {
			if got := w.status(w.bea, c.method, "/invoices/"+w.invB, c.body, "If-Match", tag); got != 422 {
				t.Errorf("bea %s of 13 in B: %d, want 422", c.method, got)
			}
			if got := w.status(w.lan, c.method, "/invoices/"+w.invB, c.body, "If-Match", tag); got != 404 {
				t.Errorf("lan %s of 13 in B: %d, want 404", c.method, got)
			}
		}
		if got := w.status(w.bea, "PATCH", "/invoices/"+w.invB, `{"total":99}`, "If-Match", tag); got != 200 {
			t.Fatalf("bea sets 99: %d", got)
		}
		tag = w.etagOf(w.bea, "/invoices/"+w.invB)
		if got := w.status(w.lan, "DELETE", "/invoices/"+w.invB, "", "If-Match", tag); got != 404 {
			t.Errorf("lan deletes B's invoice of 99: %d, want 404", got)
		}
		if got := w.status(w.bea, "DELETE", "/invoices/"+w.invB, "", "If-Match", tag); got != 422 {
			t.Errorf("bea deletes B's invoice of 99: %d, want 422", got)
		}
		// a create is judged on the body alone: the hook of its own record is the 422, the other partition is the 403 after it
		if got := w.status(w.lan, "POST", "/invoices", fmt.Sprintf(`{"total":13,"firm_id":%q}`, w.A)); got != 422 {
			t.Errorf("lan creates 13 in A: %d, want 422", got)
		}
	})
}

// The hook of an invoice is app code that reads and writes raw: it is never called on a record of another partition. A write of such a
// record is the 404 of an absent id before the hook, so the hook neither sees the record nor queues a write through its Writer. The hook
// of the fixture counts its calls on the total 77 and writes a currency "HK".
func TestAHookNeverRunsOnARecordOfAnotherPartition(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		runs := func() int64 { return fixture.MarkedHookRuns.Load() }
		hk := func() int { return len(w.listed(w.bea, "/currencies")) }
		base := runs()
		if hk() != 0 {
			t.Fatalf("the world has %d currencies before the test", hk())
		}
		tag := w.etagOf(w.bea, "/invoices/"+w.invB)
		// a patch and a put that would make the total 77: the hook is not called, nothing is written, the answer is an absent id's
		for _, c := range []struct{ method, body string }{
			{"PATCH", `{"total":77}`}, {"PUT", fmt.Sprintf(`{"total":77,"firm_id":%q}`, w.B)},
		} {
			code, out := w.Call(w.lan, c.method, "/invoices/"+w.invB, c.body, "If-Match", tag)
			wantCode, _ := w.absent(w.lan, c.method, "/invoices/"+model.NewID(), "If-Match", tag)
			if code != 404 || code != wantCode || !strings.Contains(string(out), "not_found") {
				t.Errorf("lan %s of 77 in B: %d %s, want the answer of an absent id (%d)", c.method, code, out, wantCode)
			}
			if runs() != base || hk() != 0 {
				t.Errorf("lan %s of 77 in B: the hook ran %d times and wrote %d currencies, want none", c.method, runs()-base, hk())
			}
		}
		// the holder: the hook runs as before and its write is made
		if got := w.status(w.bea, "PATCH", "/invoices/"+w.invB, `{"total":77}`, "If-Match", tag); got != 200 {
			t.Fatalf("bea patches B's invoice to 77: %d", got)
		}
		tag = w.etagOf(w.bea, "/invoices/"+w.invB)
		if runs() != base+1 || hk() != 1 {
			t.Fatalf("bea patches B's invoice to 77: the hook ran %d times and wrote %d currencies, want 1 and 1", runs()-base, hk())
		}
		// a delete of the record that holds 77: not called either
		code, out := w.Call(w.lan, "DELETE", "/invoices/"+w.invB, "", "If-Match", tag)
		if wantCode, _ := w.absent(w.lan, "DELETE", "/invoices/"+model.NewID(), "If-Match", tag); code != 404 || code != wantCode || !strings.Contains(string(out), "not_found") {
			t.Errorf("lan deletes B's invoice: %d %s, want the answer of an absent id (%d)", code, out, wantCode)
		}
		if runs() != base+1 || hk() != 1 {
			t.Errorf("lan deletes B's invoice: the hook ran %d times in all and wrote %d currencies, want 1 and 1", runs()-base, hk())
		}
		if got := w.status(w.bea, "GET", "/invoices/"+w.invB, ""); got != 200 {
			t.Errorf("bea gets B's invoice after the refused delete: %d, want 200", got)
		}
		if got := w.status(w.bea, "DELETE", "/invoices/"+w.invB, "", "If-Match", tag); got != 204 && got != 200 {
			t.Fatalf("bea deletes B's invoice: %d", got)
		}
		if runs() != base+2 || hk() != 2 {
			t.Errorf("bea deletes B's invoice: the hook ran %d times in all and wrote %d currencies, want 2 and 2", runs()-base, hk())
		}
		// a create that names another partition is judged on the record the hook leaves, so the hook runs: the answer is the 403, an error, and
		// the write the hook queued is not made
		if got := w.status(w.lan, "POST", "/invoices", fmt.Sprintf(`{"total":77,"firm_id":%q}`, w.B)); got != 403 {
			t.Errorf("lan creates 77 in B: %d, want 403", got)
		}
		if hk() != 2 {
			t.Errorf("a refused create of another partition left %d currencies, want 2", hk())
		}
	})
}

// upload stores a PNG as tok and returns the id of the file.
func (w *ptWorld) upload(tok string) string {
	w.T.Helper()
	code, out := w.Call(tok, "POST", "/invoices/scan/upload", "\x89PNG\r\n\x1a\n", "Content-Type", "image/png")
	var f struct{ ID string }
	if err := json.Unmarshal(out, &f); code != 201 || err != nil {
		w.T.Fatalf("upload as %s: %d %s", tok, code, out)
	}
	return f.ID
}

func TestDownloadOfAnotherPartitionsFileIs404(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		inv := w.create(w.bea, "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q,"scan":%q}`, w.B, w.upload(w.bea)))
		for _, field := range []string{"download", "open"} {
			path := "/invoices/" + inv + "/scan/" + field
			if got := w.status(w.bea, "GET", path, ""); got != 200 {
				t.Fatalf("bea %ss the scan of B's invoice: %d", field, got)
			}
			code, out := w.Call(w.lan, "GET", path, "")
			wantCode, wantOut := w.absent(w.lan, "GET", "/invoices/"+model.NewID()+"/scan/"+field)
			if code != 404 || code != wantCode || !strings.Contains(string(out), "not_found") || !strings.Contains(wantOut, "not_found") {
				t.Errorf("lan %ss the scan of B's invoice: %d %s, want the answer of an absent id (%d)", field, code, out, wantCode)
			}
			if got := w.status(w.zed, "GET", path, ""); got != 404 {
				t.Errorf("zed %ss the scan of B's invoice: %d, want 404", field, got)
			}
		}
	})
}

func TestAnIfNoneMatchDownloadOfAnotherPartitionIs404Not304(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		inv := w.create(w.bea, "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q,"scan":%q}`, w.B, w.upload(w.bea)))
		path := "/invoices/" + inv + "/scan/download"
		_, _, hdr := w.Do(w.bea, "GET", path, "")
		tag := hdr.Get("ETag")
		if tag == "" {
			t.Fatal("the download has no ETag")
		}
		if got := w.status(w.bea, "GET", path, "", "If-None-Match", tag); got != 304 {
			t.Fatalf("bea downloads again with the tag: %d, want 304", got)
		}
		for _, tok := range []string{w.lan, w.zed} {
			if got := w.status(tok, "GET", path, "", "If-None-Match", tag); got != 404 {
				t.Errorf("a person of another firm downloads with the tag: %d, want 404", got)
			}
		}
	})
}
