// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A 403 says that others may approve the write when the engine says so of the refusal, and has no such member otherwise.
func TestARefusalThatOthersCanLiftSaysSo(t *testing.T) {
	t.Parallel()
	for _, approvable := range []bool{true, false} {
		req := httptest.NewRequest("POST", "/sales", nil)
		req = req.WithContext(model.WithActor(req.Context(), model.Actor{ID: "ann"}))
		w := httptest.NewRecorder()
		resourceHandler{}.forbidden(w, req, &model.Refusal{Why: &model.Why{Table: "sale", Row: "needs-a-vote", Code: model.CodeForbidden}, Approvable: approvable})
		if body := w.Body.String(); w.Code != 403 || strings.Contains(body, `"approvable":true`) != approvable || strings.Contains(body, `"approvable"`) != approvable {
			t.Errorf("approvable %v: %d %s", approvable, w.Code, body)
		}
	}
}

// The document of a record has no control for a write the rules refuse; it lists the one that waits for the approval of others, with what a request names and
// what it takes, and says nothing of one that waits for nobody.
// Law: Controls.delete_offered_waits_or_never
func TestTheDocumentListsWhatWaitsInPlaceOfItsControl(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "sale", Plural: "sales", Fields: []model.Field{{Name: "amount", Type: model.Int, Optional: true}},
		Actions: []model.Action{{Name: "settle", Input: []string{"amount"}}, {Name: "void", Any: true}},
		Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
			if req.Action == "" {
				return model.Allow(), nil
			}
			d := model.Deny()
			d.Why = &model.Why{Table: "sale", Row: "needs-a-vote", Code: model.CodeForbidden}
			return d, nil
		},
		Waits: func(_ context.Context, _ model.Reader, req model.Request, _ model.Record, _ string, _ func(model.Cond) (bool, error)) (bool, error) {
			return req.Action == "settle", nil
		}}
	inner, err := Handler([]model.Resource{r}, testdb.NewStore(t, r))
	if err != nil {
		t.Fatal(err)
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		inner.ServeHTTP(w, req.WithContext(model.WithActor(req.Context(), model.Actor{ID: "ann"})))
	})
	var made struct{ ID string }
	unmarshal(t, call(h, "POST", "/sales", `{"amount":5}`, nil).Body.Bytes(), &made)
	var doc struct {
		Controls map[string]any `json:"_controls"`
		Waits    []struct {
			Name, Operation string
			Fields          []struct{ Name string }
		} `json:"_approvable"`
	}
	w := call(h, "GET", "/sales/"+made.ID, "", map[string]string{"Accept": "application/vnd.z0+json"})
	unmarshal(t, w.Body.Bytes(), &doc)
	if doc.Controls["settle"] != nil || doc.Controls["void"] != nil || doc.Controls["patch"] == nil {
		t.Errorf("the controls are %v, want patch and neither action", doc.Controls)
	}
	if len(doc.Waits) != 1 || doc.Waits[0].Name != "settle" || doc.Waits[0].Operation != "settle_sale" || len(doc.Waits[0].Fields) != 1 || doc.Waits[0].Fields[0].Name != "amount" {
		t.Errorf("what waits is %+v, want settle alone: %s", doc.Waits, w.Body)
	}
}

// A read that cites a request gives the control of the operation the request is for, and no other, the header that runs it.
func TestTheControlOfACitedRequestHasItsHeader(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "sale", Plural: "sales", Fields: []model.Field{{Name: "amount", Type: model.Int, Optional: true}}, Actions: []model.Action{{Name: "settle", Any: true}}}
	h := resourceHandler{r: r, ops: operations(r), plurals: map[string]string{"sale": "sales"}}
	req := httptest.NewRequest("GET", "/sales/1", nil)
	cited := model.CitationFor(model.WithActor(req.Context(), model.Actor{ID: "ann"}), "r1", "sale", "1")
	cited.Operation = "settle_sale"
	doc := h.recordDoc(req.WithContext(model.Verified(req.Context(), cited)), model.Record{"id": "1", "version": int64(1)}, false, engine.Denied{})
	controls, _ := doc["_controls"].(map[string]any)
	if len(controls) < 3 {
		t.Fatalf("the controls are %v", controls)
	}
	for name, c := range controls {
		headers, _ := c.(map[string]any)["headers"].(map[string]any)
		if got, want := headers[headerApproval], map[bool]any{true: "r1", false: nil}[name == "settle"]; got != want {
			t.Errorf("the control %s has the header %v, want %v", name, got, want)
		}
	}
}
