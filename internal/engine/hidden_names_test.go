// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The names an audit row keeps no value of are the table's (Resource.Hides, whatever the writer sees) and the writer's own mask's: both,
// sorted, once each; a resource with no Hides has the mask's alone; the rule is not asked.
func TestHiddenOfIsTheTablesNamesAndTheWritersMask(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "owner", Type: model.String, MaxLength: 50, Optional: true}}}
	shown := map[string]model.Cond{"memo": model.CondEq("owner", "bob")}
	rec := model.Record{"owner": "alice"}
	if got, err := hiddenOf(t.Context(), &reader{mask: shown}, r, rec); err != nil || !slices.Equal(got, []string{"memo"}) {
		t.Errorf("no Hides: %v, %v; want the mask's memo", got, err)
	}
	if got, err := hiddenOf(t.Context(), &reader{}, r, rec); err != nil || got != nil {
		t.Errorf("nothing hides: %v, %v", got, err)
	}
	reads := 0
	r.Hides = func(context.Context, model.Reader) ([]string, error) { reads++; return []string{"memo", "salary"}, nil }
	if got, err := hiddenOf(t.Context(), &reader{}, r, rec); err != nil || !slices.Equal(got, []string{"memo", "salary"}) || reads != 1 {
		t.Errorf("the table alone (the writer sees all): %v, %v, %d reads; want memo and salary, one read", got, err, reads)
	}
	shown["body"] = model.CondEq("owner", "bob")
	if got, err := hiddenOf(t.Context(), &reader{mask: shown}, r, rec); err != nil || !slices.Equal(got, []string{"body", "memo", "salary"}) {
		t.Errorf("table and mask: %v, %v; want body, memo and salary", got, err)
	}
	// the rule of the write already read the table (N3): its names are used, and the table is not read a second time
	reads = 0
	rd := &reader{mask: shown, hides: []string{"tail", "memo"}, hidesKnown: true}
	if got, err := hiddenOf(t.Context(), rd, r, rec); err != nil || !slices.Equal(got, []string{"body", "memo", "tail"}) || reads != 0 {
		t.Errorf("the rule's table names: %v, %v, %d reads; want body, memo and tail, no read", got, err, reads)
	}
}

// G4 M2: r.Redacts names fields of the new image and of the old one, whatever the writer's mask and the table say; nothing else changes.
func TestHiddenOfNamesWhatTheResourceRedactsOnEitherImage(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "value", Type: model.String, MaxLength: 50, Optional: true}}}
	r.Redacts = func(rec model.Record) []string {
		if v, _ := rec["redacted"].(bool); v {
			return []string{"value"}
		}
		return nil
	}
	for name, recs := range map[string][]model.Record{
		"new image": {{"redacted": true}, nil},
		"old image": {{"redacted": false}, {"redacted": true}},
	} {
		if got, err := hiddenOf(t.Context(), &reader{}, r, recs...); err != nil || !slices.Equal(got, []string{"value"}) {
			t.Errorf("%s redacted: %v, %v; want value", name, got, err)
		}
	}
	if got, err := hiddenOf(t.Context(), &reader{}, r, model.Record{"redacted": false}); err != nil || got != nil {
		t.Errorf("an open row: %v, %v; want none", got, err)
	}
}

// An action that edits one field besides its own is asked as the action and as the plain ask of that edit; one that edits nothing
// else is asked as the action alone, and so is a hidden field the write does not name (MaskWrite.changed), whatever its value.
func TestAsksOfAddsThePlainAskOfOneEdit(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{
		{Name: "status", Type: model.String, Enum: []string{"open", "shut"}, Default: "open"},
		{Name: "note", Type: model.String, MaxLength: 50, Optional: true},
	}, Actions: []model.Action{{Name: "shut", Field: "status", To: "shut", From: []string{"open"}}}}
	req := model.Request{Op: model.OpPatch, Action: "shut"}
	old := model.Record{"status": "open", "note": "a"}
	for _, c := range []struct {
		what string
		req  model.Request
		rec  model.Record
		want int
	}{
		{"one edit beside the action", req, model.Record{"status": "shut", "note": "b"}, 2},
		{"the action alone", req, model.Record{"status": "shut", "note": "a"}, 1},
		{"a hidden note the write does not name", model.Named(req, map[string]bool{"note": false}), model.Record{"status": "shut", "note": "b"}, 1},
	} {
		if got := asksOf(r, c.req, old, c.rec); len(got) != c.want {
			t.Errorf("%s: %d asks, want %d", c.what, len(got), c.want)
		}
	}
}

// The Check after the Hook skips a hidden field whose value came from the store (named false) and the Hook left as it was
// (MaskWrite.fromStore): a stored memo past a limit raised since passes; the same value the write names, or with no provenance, is refused.
func TestRunHookSkipsTheCheckOfAHiddenStoredValueAlone(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "memo", Type: model.String, MaxLength: 5, Optional: true}},
		Hook: func(context.Context, model.Request, map[string]any) error { return nil }}
	rec := model.Record{"memo": "too long"}
	for _, c := range []struct {
		hidden map[string]bool
		ok     bool
	}{{map[string]bool{"memo": false}, true}, {map[string]bool{"memo": true}, false}, {nil, false}} {
		if _, err := runHook(t.Context(), nil, r, model.Request{Op: model.OpPatch}, rec, c.hidden); (err == nil) != c.ok {
			t.Errorf("hidden %v: %v, want ok %v", c.hidden, err, c.ok)
		}
	}
}

// The hidden names of an audit row are the fields whose mask condition fails on THIS record, sorted, whether the record holds them or not;
// no mask is no name.
func TestHiddenNamesAreTheFieldsTheMaskHidesOnTheRecord(t *testing.T) {
	t.Parallel()
	str := func(n string) model.Field {
		return model.Field{Name: n, Type: model.String, MaxLength: 50, Optional: true}
	}
	rs := model.Link([]model.Resource{{Name: "note", Plural: "notes", Fields: []model.Field{str("owner"), str("body"), str("memo"), str("tail")}}})
	r := rs[0]
	shown := map[string]model.Cond{
		"memo": model.CondEq("owner", "alice"), // alice's record: shown
		"body": model.CondEq("owner", "bob"),   // hidden
		"tail": model.CondEq("owner", "bob"),   // the same filters as body: judged once, hidden as well
	}
	got, err := hiddenNames(nil, r, shown, model.Record{"owner": "alice", "body": "x"})
	if err != nil || !slices.Equal(got, []string{"body", "tail"}) {
		t.Errorf("hidden %v, %v; want body and tail", got, err)
	}
	if got, err := hiddenNames(nil, r, shown, model.Record{"owner": "bob"}); err != nil || !slices.Equal(got, []string{"memo"}) {
		t.Errorf("on bob's record hidden %v, %v; want memo (a field the record does not hold too)", got, err)
	}
	if got, err := hiddenNames(nil, r, nil, model.Record{"owner": "bob"}); err != nil || got != nil {
		t.Errorf("with no mask hidden %v, %v; want none", got, err)
	}
	// an update: the union of the new image (alice's: body and tail hidden) and the old one (bob's: memo hidden); a create has no old image
	if got, err := hiddenNames(nil, r, shown, model.Record{"owner": "alice"}, model.Record{"owner": "bob"}); err != nil || !slices.Equal(got, []string{"body", "memo", "tail"}) {
		t.Errorf("new and old images hide %v, %v; want body, memo and tail", got, err)
	}
	if got, err := hiddenNames(nil, r, shown, model.Record{"owner": "alice"}, nil); err != nil || !slices.Equal(got, []string{"body", "tail"}) {
		t.Errorf("a create (no old image) hides %v, %v; want body and tail", got, err)
	}
}
