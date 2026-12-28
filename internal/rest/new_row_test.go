// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// archiveRow is a row that exists only in these tests: POST /{id}/archive, on a live record, with If-Match and an
// Idempotency-Key and no body. What it does is one more engine write, held by the row itself.
func archiveRow() operation {
	return operation{
		Operation: model.Operation{
			Name: "archive", ID: "archive_note", Method: http.MethodPost, Path: "/{id}/archive", Summary: "Archive note", On: model.OnRecord,
			Needs: model.StateLive, Writes: true, Result: model.ResultRecord, Success: 200, SuccessMsg: "archived", Version: true, Idempotent: true,
			Outcomes: []model.Outcome{{Status: 404, Text: model.TextNotFound, When: model.Always}},
		},
		run: func(ctx context.Context, tx model.Tx, r model.Resource, id string, _ model.Record, _ engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
			return engine.OpPatch(ctx, tx, r, id, model.Record{"title": "archived"}, by, ifMatch)
		},
	}
}

// TestAMoveIsOneMoreRow is the guard of the table: a row appended to operations, and nothing else, has its route and a
// handler that runs, its control in the hypermedia document, its path and operationId in OpenAPI, its place in /batch and in
// the batch enum, its Idempotency-Key replay, and is refused by a Rule that denies what it does.
//
//testhygiene:serial writes moreRows, package state other tests share
func TestAMoveIsOneMoreRow(t *testing.T) {
	moreRows.Set(func(r model.Resource) []operation {
		if r.Name != "note" {
			return nil
		}
		return []operation{archiveRow()}
	})
	t.Cleanup(moreRows.Reset)

	denyPatch := false
	rule := func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if denyPatch && req.Op == model.OpPatch { // what the row's run does
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	rs := policyApp(rule)
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err) // a row with no handler used to panic here
	}
	h = versioned(h)
	newNote := func() (path string, id string) {
		var c model.Record
		unmarshal(t, do(h, "POST", "/notes", `{"title":"t"}`).Body.Bytes(), &c)
		id = c["id"].(string)
		return "/notes/" + id, id
	}

	// the route, its handler, If-Match
	path, id := newNote()
	if w := do(h, "POST", path+"/archive", ""); w.Code != 428 {
		t.Errorf("archive without If-Match: %d %s", w.Code, w.Body)
	}
	if w := send(h, "POST", path+"/archive", "", "If-Match", `"1"`); w.Code != 200 || w.Header().Get("ETag") != `"2"` || !strings.Contains(w.Body.String(), `"archived"`) {
		t.Fatalf("archive: %d %q %s", w.Code, w.Header().Get("ETag"), w.Body)
	}
	if w := send(h, "POST", path+"/archive", "", "If-Match", `"1"`); w.Code != 412 {
		t.Errorf("archive with a stale version: %d %s", w.Code, w.Body)
	}

	// the control of the hypermedia document
	d := doc(t, call(h, "GET", path, "", asHyper))
	c := controlsOf(d)["archive"]
	if c["method"] != "POST" || c["href"] != path+"/archive" || c["headers"] == nil || c["type"] != nil {
		t.Errorf("the control of archive: %v", c)
	}

	// the path and the operationId of OpenAPI, and the place in the batch
	raw, err := OpenAPI(rs)
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	unmarshal(t, raw, &spec)
	var o struct {
		OperationID string `json:"operationId"`
	}
	unmarshal(t, spec.Paths["/notes/{id}/archive"]["post"], &o)
	if o.OperationID != "archive_note" {
		t.Errorf("the operationId of archive is %q", o.OperationID)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(compact.String(), `"archive"`); n < 2 { // the variant of a batch operation, and the enum of its results
		t.Errorf("the batch of the spec names archive %d times, want 2", n)
	}

	// /batch, and the replay of an Idempotency-Key
	status, res, body := batch(h, "notes", `{"op":"archive","id":"`+id+`","if_match":2}`)
	if status != 200 || len(res.Results) != 1 || res.Results[0].Op != "archive" || res.Results[0].Status != 200 || res.Results[0].Record["version"] != float64(3) {
		t.Errorf("archive in a batch: %d %s", status, body)
	}
	path2, _ := newNote()
	a := call(h, "POST", path2+"/archive", "", map[string]string{"If-Match": `"1"`, "Idempotency-Key": "k2"})
	b := call(h, "POST", path2+"/archive", "", map[string]string{"If-Match": `"1"`, "Idempotency-Key": "k2"})
	if a.Code != 200 || b.Code != 200 || b.Header().Get("Idempotent-Replayed") != "true" || a.Body.String() != b.Body.String() {
		t.Errorf("replay: %d %q / %d %q %s", a.Code, a.Header().Get("Idempotent-Replayed"), b.Code, b.Header().Get("Idempotent-Replayed"), b.Body)
	}

	// a Rule that denies what it does refuses it
	denyPatch = true
	path3, _ := newNote()
	if w := send(h, "POST", path3+"/archive", "", "If-Match", `"1"`); w.Code != 403 {
		t.Errorf("archive under a rule that denies the patch: %d %s", w.Code, w.Body)
	}
}

// TestAReadRowIsOneMoreRow: a read-only row (a ReadOp) appended to operations has its route, which runs it in one snapshot with the object
// posted and answers what its Run gives, as it is.
//
//testhygiene:serial writes moreRows, package state other tests share
func TestAReadRowIsOneMoreRow(t *testing.T) {
	moreRows.Set(func(r model.Resource) []operation {
		if r.Name != "note" {
			return nil
		}
		return []operation{attach(model.Operation{Name: "peek", ID: "peek_note", Method: http.MethodPost, Path: "/{id}/peek", Summary: "Peek note",
			On: model.OnRecord, Needs: model.StateLive, Body: model.BodyRead, Result: model.ResultRecord, Success: 200, Read: &model.ReadOp{Name: "peek",
				Run: func(_ context.Context, _ model.Reader, _ model.Request, _ model.Asks, rec, body model.Record) (model.Record, error) {
					return model.Record{"title": rec["title"], "asked": body["q"]}, nil
				}}})}
	})
	t.Cleanup(moreRows.Reset)
	h := policyServer(t, func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil })
	var c model.Record
	unmarshal(t, do(h, "POST", "/notes", `{"title":"t"}`).Body.Bytes(), &c)
	if w := do(h, "POST", "/notes/"+c["id"].(string)+"/peek", `{"q":"x"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"asked":"x"`) || !strings.Contains(w.Body.String(), `"title":"t"`) {
		t.Errorf("peek: %d %s, want the answer of its Run", w.Code, w.Body)
	}
}

// TestTheTableIsBuiltOncePerHandler: the table of a resource is made when the Handler is, not for each record drawn, each
// control, each item of a batch or each request.
//
//testhygiene:serial writes moreRows, package state other tests share
func TestTheTableIsBuiltOncePerHandler(t *testing.T) {
	built := 0
	moreRows.Set(func(model.Resource) []operation { built++; return nil })
	t.Cleanup(moreRows.Reset)
	rs := policyApp(func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil })
	rs[1].Judge = rs[0].Judge
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	built = 0
	for range 5 {
		do(h, "POST", "/notes", `{"title":"t"}`)
	}
	doc(t, call(h, "GET", "/notes", "", asHyper))
	var p page
	unmarshal(t, do(h, "GET", "/notes", "").Body.Bytes(), &p)
	id := p.Items[0]["id"].(string)
	doc(t, call(h, "GET", "/notes/"+id, "", asHyper))
	if status, _, body := batch(h, "notes", `{"op":"create","body":{"title":"a"}},{"op":"create","body":{"title":"b"}},{"op":"delete","id":"`+id+`","if_match":1}`); status != 200 {
		t.Fatalf("batch: %d %s", status, body)
	}
	if built != 0 {
		t.Errorf("the table was built %d times after the Handler was made", built)
	}
}

// TestHowAReadIsAskedIsSaidByTheRecordsOwnDocument: the control of a read with a body says how it is asked in the document of the record, and not on each item of a list;
// what an action will do is said in both.
func TestHowAReadIsAskedIsSaidByTheRecordsOwnDocument(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "sale", Plural: "sales", Actions: []model.Action{{Name: "settle", Comment: "It is paid."}}, Reads: []model.ReadOp{{Name: "peek", Comment: "Send q."}, {Name: "count"}}}
	h := resourceHandler{r: r, ops: operations(r), plurals: map[string]string{"sale": "sales"}}
	for own, peek := range map[bool]any{true: "Send q.", false: nil} {
		doc := h.recordDoc(httptest.NewRequest("GET", "/sales", nil), model.Record{"id": "1", "version": int64(1)}, own, engine.Denied{})
		for name, want := range map[string]any{"peek": peek, "settle": "It is paid.", "count": nil} {
			c, _ := doc["_controls"].(map[string]any)[name].(map[string]any)
			if got, has := c["description"]; c == nil || got != want || has != (want != nil) {
				t.Errorf("the record's own document %v, the control %s: %v, want the description %v", own, name, c, want)
			}
		}
	}
}
