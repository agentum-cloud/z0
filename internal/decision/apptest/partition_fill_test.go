// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The partition column of a record the body does not name is filled: from the first parent the actor can get, else from the one partition the
// actor may enter, else the create is refused with 400 required. No body of these tests names the firm unless it says so.

// firmOf is the firm of the record at path, as tok reads it.
func (w *ptWorld) firmOf(tok, path string) string {
	w.T.Helper()
	code, out := w.Call(tok, "GET", path, "")
	var r struct {
		FirmID string `json:"firm_id"`
	}
	if err := json.Unmarshal(out, &r); code != 200 || err != nil {
		w.T.Fatalf("get %s as %s: %d %s", path, tok, code, out)
	}
	return r.FirmID
}

// A child names its parents and no firm: it takes the firm of the first parent, the required edges before the optional ones.
func TestAChildTakesItsParentsPartition(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, c := range []struct{ who, tok, inv, want string }{
			{"lan", w.lan, w.invA, w.A}, {"bea", w.bea, w.invB, w.B}, {"mai in A", w.mai, w.invA, w.A}, {"mai in B", w.mai, w.invB, w.B},
		} {
			id := w.create(c.tok, "/lines", fmt.Sprintf(`{"text":"x","invoice_id":%q}`, c.inv))
			if got := w.firmOf(c.tok, "/lines/"+id); got != c.want {
				t.Errorf("%s: a line of an invoice of %s is in %s", c.who, c.want, got)
			}
		}
		line := w.create(w.mai, "/lines", fmt.Sprintf(`{"text":"y","invoice_id":%q}`, w.invB))
		id := w.create(w.mai, "/credits", fmt.Sprintf(`{"ref":"c1","line_id":%q,"invoice_id":%q}`, line, w.invB))
		if got := w.firmOf(w.mai, "/credits/"+id); got != w.B {
			t.Errorf("a credit of an invoice and a line of B is in %s, want B", got)
		}
	})
}

// An actor who may enter one partition names none: the create is made in it. One who may enter none is told to name it.
func TestAnActorOfOnePartitionNeedsNoActivePartition(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, c := range []struct{ tok, want string }{{w.lan, w.A}, {w.bea, w.B}} {
			id := w.create(c.tok, "/invoices", `{"total":3}`)
			if got := w.firmOf(c.tok, "/invoices/"+id); got != c.want {
				t.Errorf("an invoice with no firm is in %s, want %s", got, c.want)
			}
		}
		code, out := w.Call(w.zed, "POST", "/invoices", `{"total":3}`)
		if code != 400 || !strings.Contains(string(out), "required") || !strings.Contains(string(out), `"/firm_id"`) {
			t.Errorf("zed, who holds no firm, creates with no firm: %d %s, want 400 required at /firm_id", code, out)
		}
	})
}

// An actor of several partitions must say which: the fill never guesses.
func TestAnActorOfTwoPartitionsMustNameOne(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, tok := range []string{w.mai, "agent." + w.mai + ".", "agent." + w.mai + "." + w.mai} {
			code, out := w.Call(tok, "POST", "/invoices", `{"total":3}`)
			if code != 400 || !strings.Contains(string(out), "required") || !strings.Contains(string(out), `"/firm_id"`) {
				t.Errorf("%s creates with no firm: %d %s, want 400 required at /firm_id", tok, code, out)
			}
		}
		id := w.create(w.mai, "/invoices", fmt.Sprintf(`{"total":3,"firm_id":%q}`, w.B))
		if got := w.firmOf(w.mai, "/invoices/"+id); got != w.B {
			t.Errorf("an invoice that names B is in %s", got)
		}
	})
}

// An agent acting for a person fills from the one partition the agent and the person hold together, and from nothing it cannot decide.
func TestAnAgentViaAPersonFillsFromThePersonsPartition(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, c := range []struct{ tok, want string }{{"agent." + w.mai + "." + w.lan, w.A}, {"agent." + w.mai + "." + w.bea, w.B}} {
			id := w.create(c.tok, "/invoices", `{"total":4}`)
			if got := w.firmOf(w.mai, "/invoices/"+id); got != c.want {
				t.Errorf("%s: an invoice with no firm is in %s, want %s", c.tok, got, c.want)
			}
		}
		for _, tok := range []string{"agent." + w.lan + "." + w.bea, "agent.cli." + w.lan, "agent." + w.lan + ".cli"} {
			if code, out := w.Call(tok, "POST", "/invoices", `{"total":4}`); code != 400 || !strings.Contains(string(out), "required") {
				t.Errorf("%s: %d %s, want 400 required (the two hold nothing together)", tok, code, out)
			}
		}
	})
}

// A parent the actor cannot get is no hint: a create that names it answers as one that names an id that does not exist, in status and in
// body, with the firm named or not, and for an actor of one firm or of two.
func TestACreateNamingAParentOfAnotherPartitionAnswersAsAnAbsentId(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		post := func(tok, resource, firm, parent string) (int, string) {
			t.Helper()
			body := map[string]string{"text": "x", "invoice_id": parent}
			if resource == "/credits" {
				body = map[string]string{"ref": model.NewID()[:8], "invoice_id": parent}
			}
			if firm != "" {
				body["firm_id"] = firm
			}
			b, _ := json.Marshal(body)
			code, out := w.Call(tok, "POST", resource, string(b))
			return code, cutIDs(out)
		}
		for _, c := range []struct {
			who, tok, firm, other string
		}{
			{"lan, no firm", w.lan, "", w.invB}, {"bea, no firm", w.bea, "", w.invA}, {"lan, firm A", w.lan, w.A, w.invB},
			{"mai, firm A", w.mai, w.A, w.invB}, {"mai, firm B", w.mai, w.B, w.invA}, {"zed, no firm", w.zed, "", w.invA},
		} {
			for _, resource := range []string{"/lines", "/credits"} {
				wantCode, wantBody := post(c.tok, resource, c.firm, model.NewID())
				if wantCode < 400 {
					t.Fatalf("%s: a %s of an id that names nothing: %d %s", c.who, resource, wantCode, wantBody)
				}
				if code, body := post(c.tok, resource, c.firm, c.other); code != wantCode || body != wantBody {
					t.Errorf("%s: a %s naming an invoice of the other firm: %d %s, want the answer of an absent id: %d %s", c.who, resource, code, body, wantCode, wantBody)
				}
			}
		}
	})
}

// A child that names parents of two companies is refused with the answer of an absent id, whichever of them gave the firm: the body's, or the
// first required edge's.
func TestAChildNamingAParentOfAnotherPartitionIsUnknownReference(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		e := w.edgeRecords()
		credit := func(body string) (int, string) {
			t.Helper()
			code, out := w.Call(w.mai, "POST", "/credits", body)
			return code, cutIDs(out)
		}
		for _, c := range []struct{ name, bad, absent, field string }{
			{"the firm A of the body, an invoice of B", fmt.Sprintf(`{"ref":"d1","firm_id":%q,"invoice_id":%q}`, w.A, w.invB), fmt.Sprintf(`{"ref":"d1","firm_id":%q,"invoice_id":%q}`, w.A, model.NewID()), "/invoice_id"},
			{"the invoice A fills, a line of B", fmt.Sprintf(`{"ref":"d2","invoice_id":%q,"line_id":%q}`, w.invA, e.lineB), fmt.Sprintf(`{"ref":"d2","invoice_id":%q,"line_id":%q}`, w.invA, model.NewID()), "/line_id"},
			{"the invoice B fills, a line of A", fmt.Sprintf(`{"ref":"d3","invoice_id":%q,"line_id":%q}`, w.invB, e.lineA), fmt.Sprintf(`{"ref":"d3","invoice_id":%q,"line_id":%q}`, w.invB, model.NewID()), "/line_id"},
		} {
			code, body := credit(c.bad)
			wantCode, wantBody := credit(c.absent)
			if code != 400 || !strings.Contains(body, model.CodeUnknownReference) || !strings.Contains(body, `"`+c.field+`"`) || code != wantCode || body != wantBody {
				t.Errorf("%s: %d %s, want the 400 unknown_reference of an absent id at %s: %d %s", c.name, code, body, c.field, wantCode, wantBody)
			}
		}
		if got := w.listed(w.mai, "/credits"); len(got) != 0 {
			t.Errorf("a refused credit was kept: %v", got)
		}
	})
}

// A person of one firm who names the firm of a record in the body of another is refused by the judge (403), before any reference is read.
func TestACreateNamingAnUnentitledRootIs403(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		var codes []int
		var bodies []string
		for _, firm := range []string{w.B, model.NewID()} {
			code, out := w.Call(w.lan, "POST", "/lines", fmt.Sprintf(`{"text":"x","firm_id":%q,"invoice_id":%q}`, firm, model.NewID()))
			codes, bodies = append(codes, code), append(bodies, cutIDs(out))
		}
		if codes[0] != 403 || codes[1] != 403 || bodies[0] != bodies[1] {
			t.Errorf("lan names firm B: %d %s; a firm that does not exist: %d %s; want one 403", codes[0], bodies[0], codes[1], bodies[1])
		}
	})
}

// The root is not read for the partition edge: a closed table of the firms does not stop a member's create.
func TestAClosedRootTableDoesNotBlockAMembersCreate(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.Put("firm", closedTable)
		if code, out := w.Call(w.lan, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.A)); code != 201 {
			t.Errorf("lan creates in A with the firms closed: %d %s, want 201", code, out)
		}
		if code, out := w.Call(w.lan, "POST", "/invoices", `{"total":1}`); code != 201 {
			t.Errorf("lan creates with no firm and the firms closed: %d %s, want 201", code, out)
		}
	})
}

// A put that leaves the column out keeps it, and one that names another firm is refused as a change of an Immutable field, as a patch is.
func TestAPutWithoutThePartitionKeepsIt(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		code, out := w.credit(w.mai, w.B, nil)
		var made struct{ ID string }
		if _ = json.Unmarshal(out, &made); code != 201 {
			t.Fatalf("mai creates a credit in B: %d %s", code, out)
		}
		path := "/credits/" + made.ID
		tag := w.etagOf(w.mai, path)
		if code, out := w.Call(w.mai, "PUT", path, fmt.Sprintf(`{"ref":"p2","invoice_id":%q}`, w.invB), "If-Match", tag); code != 200 {
			t.Fatalf("a put with no firm: %d %s", code, out)
		}
		if got := w.firmOf(w.mai, path); got != w.B {
			t.Errorf("a put with no firm left the credit in %s, want B", got)
		}
		if code, out := w.Call(w.mai, "PATCH", path, `{"ref":"p3"}`, "If-Match", w.etagOf(w.mai, path)); code != 200 || w.firmOf(w.mai, path) != w.B {
			t.Errorf("a patch with no firm: %d %s", code, out)
		}
	})
}

// A child may move to another parent of its own firm and never to one of another firm: the answer is that of an absent id.
func TestMovingAChildToAParentOfAnotherPartitionIsRefused(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		second := w.create(w.lan, "/invoices", `{"total":7}`)
		code, out := w.credit(w.mai, w.A, nil)
		var made struct{ ID string }
		if _ = json.Unmarshal(out, &made); code != 201 {
			t.Fatalf("mai creates a credit in A: %d %s", code, out)
		}
		path := "/credits/" + made.ID
		patch := func(invoice string) (int, string) {
			code, out := w.Call(w.mai, "PATCH", path, fmt.Sprintf(`{"invoice_id":%q}`, invoice), "If-Match", w.etagOf(w.mai, path))
			return code, cutIDs(out)
		}
		wantCode, wantBody := patch(model.NewID())
		if code, body := patch(w.invB); code != 400 || code != wantCode || body != wantBody || !strings.Contains(body, model.CodeUnknownReference) {
			t.Errorf("a credit of A moved to an invoice of B: %d %s, want the answer of an absent id: %d %s", code, body, wantCode, wantBody)
		}
		if code, body := patch(second); code != 200 {
			t.Errorf("a credit moved to another invoice of A: %d %s, want 200", code, body)
		}
		if got := w.firmOf(w.mai, path); got != w.A {
			t.Errorf("the moved credit is in %s, want A", got)
		}
	})
}

// A child that names a parent created earlier in the batch takes its firm, and so does an invoice that names none.
func TestABatchChildTakesTheParentCreatedBeforeIt(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, c := range []struct{ who, tok, firm, want string }{{"lan", w.lan, "", w.A}, {"mai", w.mai, fmt.Sprintf(`,"firm_id":%q`, w.B), w.B}} {
			inv := model.NewID()
			ops := fmt.Sprintf(`{"operations":[{"resource":"invoices","op":"create","body":{"id":%q,"total":1%s}},{"resource":"lines","op":"create","body":{"text":"b","invoice_id":%q}}]}`, inv, c.firm, inv)
			if code, out := w.Call(c.tok, "POST", "/batch", ops); code != 200 {
				t.Fatalf("%s: a batch of an invoice and its line: %d %s", c.who, code, out)
			}
			ids := w.listed(c.tok, "/lines?invoice_id="+inv)
			if len(ids) != 1 {
				t.Fatalf("%s: the lines of the invoice: %v", c.who, ids)
			}
			if got := w.firmOf(c.tok, "/lines/"+ids[0]); got != c.want {
				t.Errorf("%s: the line of a batch is in %s, want %s", c.who, got, c.want)
			}
		}
	})
}

// A create that a stronger login would allow is told to step up, with the firm named or filled: the probe asks about the record with its firm.
func TestACreateNeedingAStepUpAnswers401NotForbidden(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.Put("invoice", TableJSON("", RowJSON("mfa", "deny", `{"all":[{"field":"$request.action","in":["create"]},{"field":"$request.amr","lacks":"mfa"}]}`),
			RowJSON("all", "allow", `{"field":"$request.action","ne":null}`)))
		challenged := func(code int, hdr map[string][]string) bool {
			return code == 401 && strings.Contains(strings.Join(hdr["Www-Authenticate"], " "), "insufficient_user_authentication")
		}
		for _, body := range []string{`{"total":1}`, fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.A)} {
			if code, _, hdr := w.Do("pwd."+w.lan, "POST", "/invoices", body); !challenged(code, hdr) {
				t.Errorf("lan creates %s with a password: %d %v, want the step-up", body, code, hdr)
			}
		}
		// another firm is still no step-up: no login would help
		if code, _, hdr := w.Do("pwd."+w.lan, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.B)); code != 403 || len(hdr["Www-Authenticate"]) != 0 {
			t.Errorf("lan creates in B with a password: %d %v, want a plain 403", code, hdr)
		}
	})
}

// A step-up never widens what is admitted: a create that a stronger login could not make anyway, because the actor may not enter the
// partition, is a plain 403 with no challenge, whichever firm it names (a firm of another, one that does not exist).
func TestAStepUpAnsweredCreateIntoAForeignPartitionIsStill403(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.Put("invoice", TableJSON("", RowJSON("mfa", "deny", `{"all":[{"field":"$request.action","in":["create"]},{"field":"$request.amr","lacks":"mfa"}]}`),
			RowJSON("all", "allow", `{"field":"$request.action","ne":null}`)))
		for _, c := range []struct{ who, tok, firm string }{
			{"lan in B", "pwd." + w.lan, w.B}, {"bea in A", "pwd." + w.bea, w.A}, {"zed, who holds none, in A", "pwd." + w.zed, w.A},
			{"lan in a firm that does not exist", "pwd." + w.lan, model.NewID()}, {"mai in a firm that does not exist", "pwd." + w.mai, model.NewID()},
		} {
			code, out, hdr := w.Do(c.tok, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, c.firm))
			if code != 403 || len(hdr["Www-Authenticate"]) != 0 {
				t.Errorf("%s with a password: %d %s %v, want a plain 403 with no challenge", c.who, code, out, hdr)
			}
		}
		if got := w.listed(w.lan, "/invoices"); len(got) != 1 {
			t.Errorf("a refused create was kept: %v", got)
		}
	})
}
