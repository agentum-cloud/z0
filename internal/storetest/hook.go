// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runHookAPI: the hook of a resource, through the API: it sets the owner from the actor, the rule sees the record it leaves, its
// refusal is a 422 where the actor can get the record and a 404 where not, it is not called on a delete and a restore, and a
// change of a system field is undone.
func runHookAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	var calls atomic.Int64
	var kept map[string]any // the rec of a hook that keeps it
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50},
		{Name: "owner", Type: model.String, MaxLength: 20, Filter: true, Optional: true},
		{Name: "note", Type: model.String, MaxLength: 20, Optional: true},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Actor == "" {
			return model.Deny(), nil
		}
		return model.Allow(model.CondEq("owner", req.Actor)), nil
	}, Hook: func(_ context.Context, req model.Request, rec map[string]any) error {
		calls.Add(1)
		switch title, _ := rec["title"].(string); {
		case title == "refuse":
			return errors.New("the title is refused")
		case title == "panic":
			panic("boom")
		case title == "old": // a hook that changes the old record, then refuses
			req.Old["title"] = "CHANGED"
			return errors.New("old changed")
		case title == "nil": // a null removes the member
			rec["note"] = nil
			rec["owner"] = req.Actor
		case title == "keep": // a hook that keeps rec and changes it after it returned
			kept = rec
			rec["owner"] = req.Actor
		case title == "owner:bob": // an owner outside the scope of the actor
			rec["owner"] = "bob"
		case title == "evil": // the system fields are the engine's
			rec["owner"] = req.Actor
			rec["id"], rec["version"], rec["deleted_at"] = "0b7b2c3a-0000-4000-8000-000000000000", json.Number("99"), "2020-01-01T00:00:00Z"
		case req.Op == model.ActionCreate:
			rec["owner"] = req.Actor
		}
		return nil
	}}
	closed := model.Resource{Name: "plain", Plural: "plains", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50}}, // no rule: closed
		Hook: func(context.Context, model.Request, map[string]any) error { return errors.New("no plain") }}
	rs := model.Link([]model.Resource{note, closed})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	alice, bob := as(h, "alice"), as(h, "bob")

	r := mustCreate(t, alice, "notes", `{"title":"t"}`)
	if r.rec["owner"] != "alice" {
		t.Errorf("the hook sets the owner from the actor: %v", r.rec)
	}
	id := r.rec["id"].(string)
	if r := call(alice, "POST", "/notes", `{"title":"owner:bob"}`); r.code != 403 {
		t.Errorf("the scope is tested after the hook: %d %s, want 403", r.code, r.body)
	}

	for _, c := range []struct{ method, path, body string }{{"POST", "/notes", `{"title":"refuse"}`}, {"PUT", "/notes/" + id, `{"title":"refuse"}`}, {"PATCH", "/notes/" + id, `{"title":"refuse"}`}} {
		r := call(alice, c.method, c.path, c.body, "If-Match", `"1"`)
		if r.code != 422 || r.rec["code"] != "hook_refused" || r.rec["detail"] != "the title is refused" {
			t.Errorf("%s %s: %d %s, want 422 hook_refused with the text of the hook", c.method, c.path, r.code, r.body)
		}
	}
	if r := call(alice, "PATCH", "/notes/"+id, `{"title":"old"}`, "If-Match", `"1"`); r.code != 422 {
		t.Fatalf("a hook that changes req.Old and refuses: %d %s", r.code, r.body)
	}
	if g := call(alice, "GET", "/notes/"+id, ""); g.rec["title"] != "t" {
		t.Errorf("the hook changed the stored record through req.Old: %s", g.body)
	}
	nl := mustCreate(t, alice, "notes", `{"title":"nil","note":"x"}`)
	if g := call(alice, "GET", "/notes/"+nl.rec["id"].(string), ""); strings.Contains(nl.body, `"note"`) || strings.Contains(g.body, `"note"`) {
		t.Errorf("a member the hook set to nil: %s and %s, want it absent from both", nl.body, g.body)
	}
	kp := mustCreate(t, alice, "notes", `{"title":"keep"}`)
	kept["title"], kept["owner"] = "EVIL", "mallory"
	if g := call(alice, "GET", "/notes/"+kp.rec["id"].(string), ""); g.rec["title"] != "keep" || g.rec["owner"] != "alice" {
		t.Errorf("the hook changed the stored record after it returned: %s", g.body)
	}
	before := calls.Load()
	if r := call(bob, "PATCH", "/notes/"+id, `{"title":"refuse"}`, "If-Match", `"1"`); r.code != 404 || strings.Contains(r.body, "refused") {
		t.Errorf("a refusing hook on a record the actor cannot get: %d %s, want 404 without its text", r.code, r.body)
	}
	if r := call(alice, "PATCH", "/notes/0b7b2c3a-0000-4000-8000-000000000001", `{"title":"refuse"}`, "If-Match", `"1"`); r.code != 404 {
		t.Errorf("a refusing hook on an absent id: %d %s, want 404", r.code, r.body)
	}
	if n := calls.Load(); n != before+1 {
		t.Errorf("the hook was called %d times for a patch of a record the actor cannot get and one of an absent id, want 1 and 0", n-before)
	}
	if r := call(alice, "POST", "/notes", `{"title":"panic"}`); r.code != 422 || strings.Contains(r.body, "boom") {
		t.Errorf("a hook that panics: %d %s, want 422 without the panic", r.code, r.body)
	}
	if r := call(alice, "POST", "/plains", `{"title":"x"}`); r.code != 422 {
		t.Errorf("a refusing hook on a closed resource: %d %s, want 422", r.code, r.body)
	}

	before = calls.Load()
	if r := call(alice, "DELETE", "/notes/"+id, "", "If-Match", `"1"`); r.code != 204 {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if r := call(alice, "POST", "/notes/"+id+"/restore", "", "If-Match", `"2"`); r.code != 200 {
		t.Fatalf("restore: %d %s", r.code, r.body)
	}
	if calls.Load() != before {
		t.Errorf("a delete and a restore called the hook %d times", calls.Load()-before)
	}

	for _, c := range []struct {
		method, path, body string
		version            int
	}{{"POST", "/notes", `{"title":"evil"}`, 1}, {"PUT", "/notes/" + id, `{"title":"evil"}`, 4}, {"PATCH", "/notes/" + id, `{"title":"evil"}`, 5}} {
		r := call(alice, c.method, c.path, c.body, "If-Match", `"`+strconv.Itoa(c.version-1)+`"`)
		if c.method == "POST" {
			r = call(alice, c.method, c.path, c.body)
		}
		if r.code/100 != 2 {
			t.Fatalf("%s %s: %d %s", c.method, c.path, r.code, r.body)
		}
		if r.rec["id"] == "0b7b2c3a-0000-4000-8000-000000000000" {
			t.Errorf("%s %s: the record has the id the hook wrote", c.method, c.path)
		}
		got := call(alice, "GET", "/notes/"+r.rec["id"].(string), "")
		if got.code != 200 || got.hdr.Get("ETag") != `"`+strconv.Itoa(c.version)+`"` || got.rec["deleted_at"] != nil || (c.method != "POST" && got.rec["id"] != id) {
			t.Errorf("%s %s: after a hook that changes id, version and deleted_at: %d %s etag %s, want the engine's own", c.method, c.path, got.code, got.body, got.hdr.Get("ETag"))
		}
	}
}
