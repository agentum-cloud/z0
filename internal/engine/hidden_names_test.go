// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// noted is notedOf of the write of old to rec, which must not fail.
func noted(ctx context.Context, t *testing.T, rd *reader, r model.Resource, old, rec model.Record) model.Noted {
	t.Helper()
	n, err := notedOf(ctx, rd, r, old, rec)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The names an audit row hides are the table's (Resource.Hides, whatever the writer sees) and the writer's own mask's: both,
// sorted, once each; a resource with no Hides has the mask's alone; the rule is not asked.
func TestHiddenIsTheTablesNamesAndTheWritersMask(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "owner", Type: model.String, MaxLength: 50, Optional: true}}}
	shown := map[string]model.Cond{"memo": model.CondEq("owner", "bob")}
	rec := model.Record{"owner": "alice"}
	hidden := func(rd *reader) []string { t.Helper(); return noted(t.Context(), t, rd, r, nil, rec).Hidden }
	if got := hidden(&reader{mask: shown}); !slices.Equal(got, []string{"memo"}) {
		t.Errorf("no Hides: %v; want the mask's memo", got)
	}
	if got := hidden(&reader{}); got != nil {
		t.Errorf("nothing hides: %v", got)
	}
	reads := 0
	r.Hides = func(context.Context, model.Reader) ([]string, error) { reads++; return []string{"memo", "salary"}, nil }
	if got := hidden(&reader{}); !slices.Equal(got, []string{"memo", "salary"}) || reads != 1 {
		t.Errorf("the table alone (the writer sees all): %v, %d reads; want memo and salary, one read", got, reads)
	}
	shown["body"] = model.CondEq("owner", "bob")
	if got := hidden(&reader{mask: shown}); !slices.Equal(got, []string{"body", "memo", "salary"}) {
		t.Errorf("table and mask: %v; want body, memo and salary", got)
	}
	// the rule of the write already read the table: its names are used, and the table is not read a second time
	reads = 0
	if got := hidden(&reader{mask: shown, hides: []string{"tail", "memo"}, hidesKnown: true}); !slices.Equal(got, []string{"body", "memo", "tail"}) || reads != 0 {
		t.Errorf("the rule's table names: %v, %d reads; want body, memo and tail, no read", got, reads)
	}
	failed := errors.New("the table cannot be read")
	r.Hides = func(context.Context, model.Reader) ([]string, error) { return nil, failed }
	if _, err := notedOf(t.Context(), &reader{}, r, nil, rec); !errors.Is(err, failed) {
		t.Errorf("a table that cannot be read: %v", err)
	}
}

// r.Redacts names fields of the new image and of the old one, whatever the writer's mask and the table say; nothing else changes. It keeps no side, sent
// or not.
func TestHiddenNamesWhatTheResourceRedactsOnEitherImage(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "value", Type: model.String, MaxLength: 50, Optional: true}}}
	r.Redacts = func(rec model.Record) []string {
		if v, _ := rec["redacted"].(bool); v {
			return []string{"value"}
		}
		return nil
	}
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann"})
	for name, c := range map[string]struct{ old, rec model.Record }{
		"new image": {nil, model.Record{"redacted": true, "value": "v"}},
		"old image": {model.Record{"redacted": true}, model.Record{"redacted": false, "value": "v"}},
	} {
		if got := noted(ann, t, &reader{given: model.Record{"value": "v"}}, r, c.old, c.rec); !reflect.DeepEqual(got, model.Noted{Hidden: []string{"value"}}) {
			t.Errorf("%s redacted: %+v; want value hidden, no side kept", name, got)
		}
	}
	if got := noted(ann, t, &reader{}, r, nil, model.Record{"redacted": false}); got.Hidden != nil {
		t.Errorf("an open row: %+v; want none", got)
	}
}

// Of a write that is the writer's own a hidden field keeps its old side where the writer saw it, and its new one where they see it or gave what is stored: a
// field of the table's names, a Secret and a Digest keep none. A write with no actor, a handler's and one made for an outer write keep no side at all.
// Law: MaskWrite.sides_apart
func TestTheSidesThatAreKeptAreOfTheWritersOwnWrite(t *testing.T) {
	t.Parallel()
	str := func(n string) model.Field {
		return model.Field{Name: n, Type: model.String, MaxLength: 50, Optional: true}
	}
	sealed, digest := str("pin"), str("key")
	sealed.Secret, digest.Secret, digest.Digest = true, true, true
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{str("owner"), str("body"), str("memo"), str("tail"), str("salary"), sealed, digest,
		{Name: "n", Type: model.Int, Optional: true}}}
	mine := model.CondEq("owner", "alice")
	shown := map[string]model.Cond{"created_by": mine}
	for _, f := range r.Fields {
		shown[f.Name] = mine
	}
	rd := func(given model.Record) *reader {
		return &reader{mask: shown, hides: []string{"salary"}, hidesKnown: true, given: given}
	}
	sent := model.Record{"owner": "bob", "body": "b", "memo": "m", "salary": "s", "pin": "p", "key": "k", "tail": nil, "n": json.Number("0")}
	rec := model.Record{"owner": "bob", "body": "b", "memo": "the Hook's", "salary": "s", "pin": "p", "key": "k", "n": json.Number("-0")}
	hers := model.Record{"owner": "alice", "body": "x"}
	all := []string{"body", "created_by", "key", "memo", "n", "owner", "pin", "salary", "tail"}
	secrets := []string{"pin", "key"}
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann"})
	outer := context.WithValue(ann, outerKey{}, &model.Request{})
	code := model.ByCode(ann) // z0.As
	for name, c := range map[string]struct {
		ctx      context.Context
		old, rec model.Record
		given    model.Record
		want     model.Noted
	}{
		"a blind create":                {ann, nil, rec, sent, model.Noted{Hidden: all, Secrets: secrets, KeepNew: []string{"body", "n", "owner", "tail"}}},
		"a blind update":                {ann, model.Record{"owner": "bob"}, rec, sent, model.Noted{Hidden: all, Secrets: secrets, KeepNew: []string{"body", "n", "owner", "tail"}}},
		"out of sight":                  {ann, hers, rec, model.Record{"owner": "bob"}, model.Noted{Hidden: all, Secrets: secrets, KeepOld: []string{"body", "memo", "n", "owner", "tail"}, KeepNew: []string{"owner"}}},
		"into sight":                    {ann, model.Record{"owner": "bob", "pin": "p", "key": "k"}, hers, nil, model.Noted{Hidden: all, Secrets: secrets, KeepNew: []string{"body", "memo", "n", "owner", "tail"}}},
		"in sight, before and after":    {ann, hers, hers, nil, model.Noted{Hidden: []string{"key", "pin", "salary"}}},
		"a module's code, out of sight": {code, hers, rec, sent, model.Noted{Hidden: all, Secrets: secrets, KeepOld: []string{"body", "memo", "n", "owner", "tail"}}},
		"a module's code, blind":        {code, nil, rec, sent, model.Noted{Hidden: all, Secrets: secrets}},
		"a module's code, into sight":   {code, model.Record{"owner": "bob", "pin": "p", "key": "k"}, hers, nil, model.Noted{Hidden: all, Secrets: secrets, KeepNew: []string{"body", "memo", "n", "owner", "tail"}}},
		"no actor":                      {t.Context(), hers, rec, sent, model.Noted{Hidden: all, Secrets: secrets}},
		"an anonymous visitor":          {model.WithActor(t.Context(), model.Actor{Anonymous: true}), nil, rec, sent, model.Noted{Hidden: all, Secrets: secrets}},
		"a handler's, with an actor":    {model.WithActor(t.Context(), model.Actor{ID: "ann", Handler: "h"}), hers, rec, sent, model.Noted{Hidden: all, Secrets: secrets}},
		"a Hook's, or a cascade":        {outer, hers, rec, sent, model.Noted{Hidden: all, Secrets: secrets}},
	} {
		if got := noted(c.ctx, t, rd(c.given), r, c.old, c.rec); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, c.want)
		}
	}
}

// What a client gives is the members they named, never of a Generated field; of a create the Defaults too, but not of a field that no client may send.
// Law: MaskWrite.hookset_default_breaks
func TestWhatAClientGives(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "note", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "level", Type: model.Int, Default: 1}, {Name: "made", Type: model.String, Generated: true},
		{Name: "flag", Type: model.Bool, HookSet: true, Default: false}}}
	body := model.Record{"id": "x", "title": "a", "level": 1, "made": "m", "flag": false}
	for name, c := range map[string]struct {
		names Names
		want  model.Record
	}{
		"a create":               {nil, model.Record{"title": "a", "level": 1}},
		"a replace of the names": {Names{"title": {}, "made": {}, "flag": {}, "gone": {}}, model.Record{"title": "a", "flag": false}},
		"a body of no name":      {Names{}, model.Record{}},
	} {
		if got := givenOf(r, body, c.names); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s gives %v, want %v", name, got, c.want)
		}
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
	shown := map[string]model.Cond{
		"memo": model.CondEq("owner", "alice"), // alice's record: shown
		"body": model.CondEq("owner", "bob"),   // hidden
		"tail": model.CondEq("owner", "bob"),   // the same filters as body: judged once, hidden as well
	}
	hidden := func(mask map[string]model.Cond, old, rec model.Record) []string {
		t.Helper()
		return noted(t.Context(), t, &reader{mask: mask}, rs[0], old, rec).Hidden
	}
	if got := hidden(shown, nil, model.Record{"owner": "alice", "body": "x"}); !slices.Equal(got, []string{"body", "tail"}) {
		t.Errorf("hidden %v; want body and tail", got)
	}
	if got := hidden(shown, nil, model.Record{"owner": "bob"}); !slices.Equal(got, []string{"memo"}) {
		t.Errorf("on bob's record hidden %v; want memo (a field the record does not hold too)", got)
	}
	if got := hidden(nil, nil, model.Record{"owner": "bob"}); got != nil {
		t.Errorf("with no mask hidden %v; want none", got)
	}
	// an update: the union of the new image (alice's: body and tail hidden) and the old one (bob's: memo hidden)
	if got := hidden(shown, model.Record{"owner": "bob"}, model.Record{"owner": "alice"}); !slices.Equal(got, []string{"body", "memo", "tail"}) {
		t.Errorf("new and old images hide %v; want body, memo and tail", got)
	}
}
