// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// actingAs is h for the principal id acting through via, with the scopes a checked token holds (nil: not checked).
func actingAs(h http.Handler, id, via string, scopes []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		a := model.Actor{ID: id, Via: via}
		if scopes != nil {
			a.Token = &model.Token{Scopes: scopes, Check: true}
		}
		ctx := model.WithActor(req.Context(), a)
		h.ServeHTTP(w, req.WithContext(ctx))
	})
}

func postKeyed(h http.Handler, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/orders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func replayedBy(w *httptest.ResponseRecorder) bool {
	return w.Header().Get("Idempotent-Replayed") == "true"
}

// TestReplayOfAWriteThatFalsifiedItsRule (Lean Replay.lean, law 1): a rule that allows a write of a draft only is not asked again by the
// replay, which would find the record no longer a draft and refuse its own write: the client would retry with a new key and write twice.
func TestReplayOfAWriteThatFalsifiedItsRule(t *testing.T) {
	t.Parallel()
	draftOnly := func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if (req.Op == model.OpPatch || req.Op == model.OpDelete) && req.Old["title"] != "draft" {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	rs := policyApp(draftOnly)
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		w := do(versioned(h), "POST", "/notes", `{"title":"draft"}`)
		var rec model.Record
		unmarshal(t, w.Body.Bytes(), &rec)
		path, body := "/notes/"+rec["id"].(string), ""
		if method == "PATCH" {
			body = `{"title":"sent"}`
		}
		first := keyedAt(h, method, path, body, "k"+method, `"1"`)
		again := keyedAt(h, method, path, body, "k"+method, `"1"`)
		if first.Code/100 != 2 || again.Code != first.Code || !replayedBy(again) || again.Body.String() != first.Body.String() {
			t.Errorf("%s: first %d %s, replay %d %s", method, first.Code, first.Body, again.Code, again.Body)
		}
	}
}

// TestHyperReplayOfDeleteAsksGetWithDeleted and TestPlainReplayOfDeleteAsksKeptNamesOnly (Lean Replay.lean, law 3): the hypermedia answer
// of a delete shows the record it hid, so its replay asks the get of the deleted records, which a rule may hide (a 403); the plain 204
// shows none, and asks the names kept alone.
func TestHyperReplayOfDeleteAsksGetWithDeleted(t *testing.T) {
	t.Parallel()
	hideTrash := func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpGet && req.IncludeDeleted {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	rs := policyApp(hideTrash)
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	w := do(versioned(h), "POST", "/notes", `{"title":"t"}`)
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	path := "/notes/" + rec["id"].(string)
	send := func(accept string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("DELETE", path, nil)
		req.Header.Set("Idempotency-Key", "d")
		req.Header.Set("If-Match", `"1"`)
		req.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := send("application/json"); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := send("application/json"); w.Code != 204 || !replayedBy(w) {
		t.Errorf("the plain replay of the 204: %d %s", w.Code, w.Body)
	}
	if w := send(mediaHyper); w.Code != 204 || !replayedBy(w) || w.Body.Len() != 0 {
		t.Errorf("the hypermedia replay under a rule that hides the deleted: %d %q, want the kept 204 replayed with an empty body", w.Code, w.Body)
	}
}

// TestKeyOwner: the internal handler's owner is a name no client has, with the actor and the Via it acts for (18.4a L5: a handler acting for ann
// through two agents keeps two owners), and a client's is its actor and the Via, the empty actor included; an actor that starts with the separator
// is escaped, so no two owners are one.
func TestKeyOwner(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ handler, by, via, want string }{
		{"h", "by", "via", "\x1fz0:internal:h:by" + model.ViaSep + "via"},
		{"", "", "", model.ViaSep},
		{"", "ann", "bot", "ann" + model.ViaSep + "bot"},
		{"", "\x1fx", "", "\x1fz0:client:\x1fx" + model.ViaSep},
	} {
		if got := keyOwner(c.handler, c.by, c.via); got != c.want {
			t.Errorf("keyOwner(%q, %q, %q) = %q, want %q", c.handler, c.by, c.via, got, c.want)
		}
	}
	if keyOwner("h", "ann", "bot") == keyOwner("h", "ann", "bot2") {
		t.Error("a handler acting for ann through bot and through bot2 keeps its keys under one owner")
	}
}

// TestOnlyTheOpenRowIsInline: the open of a File field is the one row that shows the bytes inline, whatever the names are: a File field
// called open_scan and a move called open_case change nothing.
func TestOnlyTheOpenRowIsInline(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "job", Plural: "jobs", Actions: []model.Action{{Name: "open_case", Field: "s", To: "x"}},
		Fields: []model.Field{{Name: "s", Type: model.String, MaxLength: 5, Optional: true}, {Name: "open_scan", Type: model.File, Accept: []string{"image/png"}, MaxSize: 100}}}
	inline := map[string]bool{}
	for _, row := range model.Catalogue(r) {
		inline[row.Name] = row.Inline
	}
	want := map[string]bool{"open_open_scan": true, "download_open_scan": false, "open_case": false}
	for name, in := range want {
		if got, ok := inline[name]; !ok || got != in {
			t.Errorf("row %s: inline %v (present %v), want %v", name, got, ok, in)
		}
	}
	rec := model.Record{"open_scan": map[string]any{"content_type": "application/pdf"}}
	for _, row := range operations(r) {
		if row.Name == "open_open_scan" && fileOffered(row, rec) || row.Name == "download_open_scan" && !fileOffered(row, rec) {
			t.Errorf("%s of a pdf is offered %v", row.Name, fileOffered(row, rec))
		}
	}
}

// TestAgentTokenDoesNotReplayPersonsKey (Lean Replay.lean, law 4): a key is kept under the actor and its Via, so the agent that sends the
// person's key with the same request writes again, and each one's own retry replays.
func TestAgentTokenDoesNotReplayPersonsKey(t *testing.T) {
	t.Parallel()
	h, err := Handler([]model.Resource{order}, testdb.NewStore(t, order))
	if err != nil {
		t.Fatal(err)
	}
	person, agent := actingAs(h, "ann", "", nil), actingAs(h, "ann", "bot", nil)
	first := postKeyed(person, "k", `{"number":"A"}`)
	other := postKeyed(agent, "k", `{"number":"A"}`)
	if first.Code != 201 || other.Code != 201 || replayedBy(other) || other.Body.String() == first.Body.String() {
		t.Fatalf("the agent with the person's key: %d replayed %v\n%s\n%s", other.Code, replayedBy(other), first.Body, other.Body)
	}
	if again := postKeyed(person, "k", `{"number":"A"}`); !replayedBy(again) || again.Body.String() != first.Body.String() {
		t.Errorf("the person's retry: %d %s", again.Code, again.Body)
	}
	if again := postKeyed(agent, "k", `{"number":"A"}`); !replayedBy(again) || again.Body.String() != other.Body.String() {
		t.Errorf("the agent's retry: %d %s", again.Code, again.Body)
	}
}
