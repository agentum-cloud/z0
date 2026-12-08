// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// An edge stays inside the partition: a record names only records of its own partition (or Global ones, or a root), whatever the actor may
// enter. The answer for a record of another partition is the answer for an id that names nothing.

var edgeIDs = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// cutIDs is body with every id cut out, so two answers that differ in ids alone are equal.
func cutIDs(body []byte) string { return edgeIDs.ReplaceAllString(string(body), "<id>") }

// credit posts a credit of the firm as tok with the edges in more, and returns the status and the body.
func (w *ptWorld) credit(tok, firm string, more map[string]string) (int, []byte) {
	w.T.Helper()
	body := map[string]string{"ref": model.NewID()[:8], "firm_id": firm, "invoice_id": w.invA}
	if firm == w.B {
		body["invoice_id"] = w.invB
	}
	for k, v := range more {
		body[k] = v
	}
	b, err := json.Marshal(body)
	if err != nil {
		w.T.Fatal(err)
	}
	return w.Call(tok, "POST", "/credits", string(b))
}

// edgeRecords are a line and an entry of each firm: the targets one and two hops from a firm.
type edgeRecords struct{ lineA, lineB, entryA, entryB string }

func (w *ptWorld) edgeRecords() edgeRecords {
	w.T.Helper()
	var e edgeRecords
	e.lineA = w.create(w.lan, "/lines", fmt.Sprintf(`{"text":"a","firm_id":%q,"invoice_id":%q}`, w.A, w.invA))
	e.lineB = w.create(w.bea, "/lines", fmt.Sprintf(`{"text":"b","firm_id":%q,"invoice_id":%q}`, w.B, w.invB))
	e.entryA = w.create(w.lan, "/entries", fmt.Sprintf(`{"text":"a","firm_id":%q,"line_id":%q}`, w.A, e.lineA))
	e.entryB = w.create(w.bea, "/entries", fmt.Sprintf(`{"text":"b","firm_id":%q,"line_id":%q}`, w.B, e.lineB))
	return e
}

// An actor of two partitions gets a record of either through its scope, and still cannot name one of the other partition from a record:
// a required edge, an optional one, a hop of one and a hop of two. The refusal is the 400 unknown_reference of an id that names nothing,
// with the same body, on a create and on a patch. A Global target is reachable from every partition.
func TestARefToAnotherPartitionIsUnknownReferenceForATwoPartitionActor(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		e := w.edgeRecords()
		for _, c := range []struct{ kind, field, inside, outside string }{
			{"a required edge", "invoice_id", w.invA, w.invB},
			{"an optional edge, one hop from the firm", "line_id", e.lineA, e.lineB},
			{"an optional edge, two hops from the firm", "entry_id", e.entryA, e.entryB},
		} {
			// a create: the target of the same partition is taken, the other is the answer for an id that does not exist
			code, out := w.credit(w.mai, w.A, map[string]string{c.field: c.inside})
			if code != 201 {
				t.Errorf("%s: mai names a record of A in a credit of A: %d %s", c.kind, code, out)
				continue
			}
			var made struct{ ID string }
			_ = json.Unmarshal(out, &made)
			wantCode, wantBody := w.credit(w.mai, w.A, map[string]string{c.field: model.NewID()})
			if wantCode != 400 || !strings.Contains(string(wantBody), model.CodeUnknownReference) || !strings.Contains(string(wantBody), `"/`+c.field+`"`) {
				t.Fatalf("%s: an id that names nothing: %d %s, want 400 unknown_reference at /%s", c.kind, wantCode, wantBody, c.field)
			}
			if code, out := w.credit(w.mai, w.A, map[string]string{c.field: c.outside}); code != wantCode || cutIDs(out) != cutIDs(wantBody) {
				t.Errorf("%s: mai names a record of B in a credit of A: %d %s, want the answer for an absent id: %d %s", c.kind, code, out, wantCode, wantBody)
			}
			// the same in the other direction, and for a person who may enter one of them only
			if code, out := w.credit(w.mai, w.B, map[string]string{c.field: c.inside}); code != wantCode || cutIDs(out) == "" {
				t.Errorf("%s: mai names a record of A in a credit of B: %d %s, want %d", c.kind, code, out, wantCode)
			}
			if code, out := w.credit(w.lan, w.A, map[string]string{c.field: c.outside}); code != wantCode || cutIDs(out) != cutIDs(wantBody) {
				t.Errorf("%s: lan names a record of B: %d %s, want %d %s", c.kind, code, out, wantCode, wantBody)
			}
			// a patch moves the edge to the other partition: the same refusal, the record is as it was
			path := "/credits/" + made.ID
			tag := w.etagOf(w.mai, path)
			code, out = w.Call(w.mai, "PATCH", path, fmt.Sprintf(`{%q:%q}`, c.field, c.outside), "If-Match", tag)
			absentCode, absentBody := w.Call(w.mai, "PATCH", path, fmt.Sprintf(`{%q:%q}`, c.field, model.NewID()), "If-Match", tag)
			if code != 400 || code != absentCode || cutIDs(out) != cutIDs(absentBody) {
				t.Errorf("%s: mai patches the edge to B: %d %s, want the answer for an absent id: %d %s", c.kind, code, out, absentCode, absentBody)
			}
			if got := w.etagOf(w.mai, path); got != tag {
				t.Errorf("%s: a refused patch changed the credit", c.kind)
			}
			// a put names every edge again
			if code, _ := w.Call(w.mai, "PUT", path, fmt.Sprintf(`{"ref":"x1","firm_id":%q,"invoice_id":%q,%q:%q}`, w.A, w.invA, c.field, c.outside), "If-Match", tag); code != 400 {
				t.Errorf("%s: mai puts the edge to B: %d, want 400", c.kind, code)
			}
		}
		// a Global target belongs to no partition: every partition reaches it
		eur := w.create(w.zed, "/currencies", `{"code":"EUR"}`)
		for _, c := range []struct{ tok, firm string }{{w.lan, w.A}, {w.bea, w.B}, {w.mai, w.A}, {w.mai, w.B}} {
			if code, out := w.credit(c.tok, c.firm, map[string]string{"currency_id": eur}); code != 201 {
				t.Errorf("a credit of %s names a Global currency: %d %s", c.firm, code, out)
			}
		}
	})
}

// The root is no partitioned resource: an edge to it off the path (a partner firm) is an ordinary reference, read through the root's
// scope, so a credit of A that names B as partner needs the entitlement to both, and a person of A alone is told no firm B exists.
func TestAnIntercompanyRootRefNeedsBothEntitlements(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		if code, out := w.credit(w.mai, w.A, map[string]string{"partner_id": w.B}); code != 201 {
			t.Errorf("mai (A and B) records a credit of A with B as partner: %d %s", code, out)
		}
		if code, out := w.credit(w.lan, w.A, map[string]string{"partner_id": w.A}); code != 201 {
			t.Errorf("lan records a credit of A with A as partner: %d %s", code, out)
		}
		wantCode, wantBody := w.credit(w.lan, w.A, map[string]string{"partner_id": model.NewID()})
		if wantCode != 400 || !strings.Contains(string(wantBody), `"/partner_id"`) {
			t.Fatalf("lan names a firm that does not exist: %d %s", wantCode, wantBody)
		}
		if code, out := w.credit(w.lan, w.A, map[string]string{"partner_id": w.B}); code != wantCode || cutIDs(out) != cutIDs(wantBody) {
			t.Errorf("lan (A alone) names B as partner: %d %s, want the answer for an absent firm: %d %s", code, out, wantCode, wantBody)
		}
		if code, _ := w.credit(w.bea, w.A, map[string]string{"partner_id": w.B}); code != 403 {
			t.Errorf("bea (B alone) records a credit of A: %d, want 403", code)
		}
	})
}

// An item of a batch that names a record of another partition refuses the batch with the answer of an absent id, and the items before it
// are not kept.
func TestBatchItemOfAnotherPartitionRollsBackTheBatch(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		batch := func(tok, other string) (int, string) {
			ok := fmt.Sprintf(`{"resource":"credits","op":"create","body":{"ref":"b1","firm_id":%q,"invoice_id":%q}}`, w.A, w.invA)
			bad := fmt.Sprintf(`{"resource":"credits","op":"create","body":{"ref":"b2","firm_id":%q,"invoice_id":%q}}`, w.A, other)
			code, out := w.Call(tok, "POST", "/batch", `{"operations":[`+ok+","+bad+`]}`)
			return code, cutIDs(out)
		}
		wantCode, wantBody := batch(w.mai, model.NewID())
		if wantCode == 200 {
			t.Fatalf("a batch with an absent id: %d %s", wantCode, wantBody)
		}
		if code, body := batch(w.mai, w.invB); code != wantCode || body != wantBody {
			t.Errorf("a batch of mai with an invoice of B: %d %s, want the answer for an absent id: %d %s", code, body, wantCode, wantBody)
		}
		if got := w.listed(w.mai, "/credits"); len(got) != 0 {
			t.Errorf("the first item of the refused batches was kept: %v", got)
		}
		// the same batch with both items inside is kept
		ok := fmt.Sprintf(`{"resource":"credits","op":"create","body":{"ref":"b1","firm_id":%q,"invoice_id":%q}}`, w.A, w.invA)
		if code, out := w.Call(w.mai, "POST", "/batch", `{"operations":[`+ok+`]}`); code != 200 {
			t.Errorf("a batch inside A: %d %s", code, out)
		}
	})
}

// A write whose answer was kept is replayed only if a get of the record would be answered now: once the person has lost the partition of
// the record the replay is the 404 of an id that names nothing, not the kept answer.
func TestAReplayAcrossPartitionsIs404(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		body := fmt.Sprintf(`{"total":5,"firm_id":%q}`, w.B)
		first, out := w.Call(w.mai, "POST", "/invoices", body, "Idempotency-Key", "k-p3")
		if first != 201 {
			t.Fatalf("mai creates in B: %d %s", first, out)
		}
		if again, _ := w.Call(w.mai, "POST", "/invoices", body, "Idempotency-Key", "k-p3"); again != 201 {
			t.Fatalf("a replay while mai holds B: %d, want the kept 201", again)
		}
		seats := w.listed(worldOwner, "/seats?firm_id="+w.B+"&user_id="+w.mai)
		if len(seats) != 1 {
			t.Fatalf("the seats of mai in B: %v", seats)
		}
		tag := w.etagOf(worldOwner, "/seats/"+seats[0])
		if code, out := w.Call(worldOwner, "DELETE", "/seats/"+seats[0], "", "If-Match", tag); code != 204 && code != 200 {
			t.Fatalf("the seat of mai in B is deleted: %d %s", code, out)
		}
		code, got := w.Call(w.mai, "POST", "/invoices", body, "Idempotency-Key", "k-p3")
		wantCode, want := w.Call(w.mai, "GET", "/invoices/"+model.NewID(), "")
		if code != 404 || code != wantCode || cutIDs(got) != cutIDs(want) {
			t.Errorf("a replay after the seat in B is gone: %d %s, want the answer of an absent id: %d %s", code, got, wantCode, want)
		}
		if ids := w.listed(w.mai, "/invoices"); !slices.Equal(ids, []string{w.invA}) {
			t.Errorf("mai lists %v, want only %s", ids, w.invA)
		}
	})
}

// The edge that gives a record its partition is Immutable: a patch or a put of it is refused for a person who may enter both partitions,
// and the record stays where it was.
func TestThePartitionColumnCannotBeChanged(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		code, out := w.credit(w.mai, w.A, nil)
		var made struct{ ID string }
		if _ = json.Unmarshal(out, &made); code != 201 {
			t.Fatalf("mai creates a credit: %d %s", code, out)
		}
		path := "/credits/" + made.ID
		tag := w.etagOf(w.mai, path)
		for _, c := range []struct{ method, body string }{
			{"PATCH", fmt.Sprintf(`{"firm_id":%q}`, w.B)},
			{"PUT", fmt.Sprintf(`{"ref":"x2","firm_id":%q,"invoice_id":%q}`, w.B, w.invB)},
		} {
			if code, out := w.Call(w.mai, c.method, path, c.body, "If-Match", tag); code != 400 || !strings.Contains(string(out), model.CodeImmutable) {
				t.Errorf("mai %ss the firm of a credit to B: %d %s, want 400 immutable", c.method, code, out)
			}
		}
		if w.etagOf(w.mai, path) != tag || w.status(w.lan, "GET", path, "") != 200 || w.status(w.bea, "GET", path, "") != 404 {
			t.Errorf("a credit that was refused its change of firm is no longer in A alone")
		}
	})
}

// A unique that holds the partition is per partition: two partitions keep the same reference, a clash inside one is the 409 it always
// was, and the answer to a person of another partition is the same as if the other partition did not exist.
func TestAUniqueClashOnlyWithinAPartition(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		if code, out := w.credit(w.lan, w.A, map[string]string{"ref": "R-1"}); code != 201 {
			t.Fatalf("lan records R-1 in A: %d %s", code, out)
		}
		if code, out := w.credit(w.bea, w.B, map[string]string{"ref": "R-1"}); code != 201 {
			t.Errorf("bea records R-1 in B, which A holds: %d %s, want 201", code, out)
		}
		code, out := w.credit(w.lan, w.A, map[string]string{"ref": "R-1"})
		if code != 409 {
			t.Errorf("lan records R-1 in A twice: %d %s, want 409", code, out)
		}
		for _, id := range []string{w.B, w.invB} {
			if strings.Contains(string(out), id) {
				t.Errorf("the 409 of a clash in A names %s of B: %s", id, out)
			}
		}
		// the clash tells nothing of another partition: a person of B alone records a new reference in B, and one B holds is the 409 of B
		if code, out := w.credit(w.bea, w.B, map[string]string{"ref": "R-1"}); code != 409 {
			t.Errorf("bea records R-1 in B twice: %d %s, want 409", code, out)
		}
		if code, out := w.credit(w.lan, w.B, map[string]string{"ref": "R-9"}); code != 403 {
			t.Errorf("lan records in B: %d %s, want 403", code, out)
		}
		// mai, who enters both, finds each partition keeping its own
		if code, out := w.credit(w.mai, w.A, map[string]string{"ref": "R-2"}); code != 201 {
			t.Errorf("mai records R-2 in A: %d %s", code, out)
		}
		if code, out := w.credit(w.mai, w.B, map[string]string{"ref": "R-2"}); code != 201 {
			t.Errorf("mai records R-2 in B: %d %s", code, out)
		}
	})
}
