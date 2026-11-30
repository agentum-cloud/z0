// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runProbeAgrees: the controls a document offers and the writes the rule accepts are the same set. For every rule of a small space (a
// denial of the new record, a denial of the old one, a scope that allows a state, a scope of Any of two states, no rule) and every
// state a record starts in, a move or a delete is offered by the document exactly when its write is accepted (the Input of a move is a
// field the rule does not read: the probe leaves it out). The rule is named by the actor, "kind:state[,state]".
func runProbeAgrees(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	states := []string{"draft", "review", "published"}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{
		{Name: "status", Type: model.String, MaxLength: 20, Enum: states, Default: "draft"},
		{Name: "note", Type: model.String, MaxLength: 20, Optional: true},
	}, Moves: []model.Move{
		{Name: "publish", Field: "status", To: "published", From: []string{"draft", "review"}},
		{Name: "submit", Field: "status", To: "review", From: []string{"draft"}, Input: []string{"note"}},
		{Name: "revert", Field: "status", To: "draft", From: []string{"review", "published"}},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		kind, list, _ := strings.Cut(req.Actor, ":")
		in := strings.Split(list, ",")
		isIn := func(rec model.Record) bool {
			s, _ := rec["status"].(string)
			return rec != nil && slices.Contains(in, s)
		}
		if req.Op == model.ActionGet || req.Op == model.ActionList {
			return model.Allow(), nil
		}
		switch kind {
		case "patchonly": // a move is a patch
			if req.Move != "" && req.Op != model.ActionPatch {
				return model.Deny(), nil
			}
		case "edit": // a plain edit must set the note to "ok"; a move alone is let through
			if req.Move == "" {
				return model.Allow(model.CondEq("note", "ok")), nil
			}
		case "newdeny": // the record the write leaves must not be in the list
			if isIn(req.New) {
				return model.Deny(), nil
			}
		case "olddeny":
			if isIn(req.Old) {
				return model.Deny(), nil
			}
		case "scope": // the old record and the new one must be in the list
			conds := make([]model.Cond, len(in))
			for i, s := range in {
				conds[i] = model.CondEq("status", s)
			}
			return model.Allow(model.CondAny(conds...)), nil
		}
		return model.Allow(), nil
	}}
	rs := model.Link([]model.Resource{doc})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, kind := range []string{"newdeny", "olddeny", "scope"} {
		for _, s := range states {
			rules = append(rules, kind+":"+s)
		}
		rules = append(rules, kind+":draft,review", kind+":review,published", kind+":draft,published")
	}
	rules = append(rules, "patchonly:x", "none")
	writes := []struct{ control, method, path, body string }{
		{"publish", "POST", "/publish", `{}`},
		{"submit", "POST", "/submit", `{"note":"n"}`},
		{"revert", "POST", "/revert", `{}`},
		{"delete", "DELETE", "", ""},
	}
	for _, rule := range rules {
		for _, from := range states {
			for _, w := range writes {
				id := mustCreate(t, as(h, "admin"), "docs", `{"status":"`+from+`"}`).rec["id"].(string)
				offered := strings.Contains(" "+controlsOf(call(as(h, rule), "GET", "/docs/"+id, "", "Accept", hyperType).rec)+" ", " "+w.control+" ")
				got := call(as(h, rule), w.method, "/docs/"+id+w.path, w.body, "If-Match", `"1"`)
				if accepted := got.code/100 == 2; offered != accepted {
					t.Errorf("rule %s, record %s, %s: offered %v, the write answers %d %s", rule, from, w.control, offered, got.code, got.body)
				}
			}
		}
	}
	// the order: a record the write leaves out of the scope is a refusal even when the old record is out too (a 404 would hide a record
	// the actor can read)
	id := mustCreate(t, as(h, "admin"), "docs", `{"status":"draft"}`).rec["id"].(string)
	if r := call(as(h, "scope:review"), "POST", "/docs/"+id+"/publish", `{}`, "If-Match", `"1"`); r.code != 403 {
		t.Errorf("a move out of the scope from a record out of it: %d %s, want 403", r.code, r.body)
	}
	// a move and another edit asks the rule for the edits as well, and the record must be in both scopes
	patch := func(body string) reply {
		id := mustCreate(t, as(h, "admin"), "docs", `{"status":"draft","note":"ok"}`).rec["id"].(string)
		return call(as(h, "edit:x"), "PATCH", "/docs/"+id, body, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
	}
	if r := patch(`{"status":"published"}`); r.code != 200 {
		t.Errorf("a move alone: %d %s, want 200", r.code, r.body)
	}
	if r := patch(`{"status":"published","note":"no"}`); r.code != 403 {
		t.Errorf("a move and an edit the rule refuses: %d %s, want 403", r.code, r.body)
	}
}
