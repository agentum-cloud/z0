// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"
)

// The tests of Lean L5 P10 (z0-laws Z0laws/HookSetEdit.lean p10_reads, p10_hook_unread, p10_input_witness, the undeclared-keys scope of
// changedAll): a row that lists fields reads the write's edits alone (model.Resource.Edits): no HookSet field, no field or Input of the
// action it is the plain ask of; a changed key the resource does not declare is kept, so such a row refuses it.

// A Quire is the witness: seal is HookSet, shut moves stage, renote's Input is note, rewrap has none. Its Hook sets seal on a PATCH of the
// name "seal", the name on shut, renote's Input on rewrap, and a key no field declares on a PATCH of the name "extra".
type Quire struct{ Schema }

func (Quire) Fields() []Field {
	return []Field{String("name").MaxLen(20).Default(""), String("tag").MaxLen(20).Default(""), Enum("stage").Values("open", "shut").Default("open"),
		String("note").MaxLen(20).Default(""), String("seal").MaxLen(20).HookSet().Default("s0")}
}
func (Quire) Actions() []Action {
	return []Action{Act("shut").Sets("stage", "shut").From("open"), Act("renote").Input("note"), Act("rewrap")}
}
func (Quire) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		switch {
		case req.Op == OpPatch && req.Action == "" && rec["name"] == "seal":
			rec["seal"] = "s1"
		case req.Op == OpPatch && req.Action == "" && rec["name"] == "extra":
			rec["zzz"] = "1"
		case req.Action == "shut":
			rec["name"] = "by-shut"
		case req.Action == "rewrap":
			rec["note"] = "by-rewrap"
		}
		return nil
	}
}

// p10Rows allow a create and a read, the three actions, and a patch of name alone.
const p10Rows = `[{"key":"make","when":{"field":"$request.action","in":["create","get","list"]},"then":{"effect":"allow"}},` +
	`{"key":"acts","when":{"field":"$request.action","in":["shut","renote","rewrap"]},"then":{"effect":"allow"}},` +
	`{"key":"names","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"allow","fields":["name"]}}]`

// L5 items 7 and 8: under a row that gives patch of [name], each write is answered by its edits alone.
func TestP10ARowOfFieldsReadsTheEditsAlone(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Quire{}}, WithSeed([]byte(`[{"name":"allow-quire","resource":"quire","table":{"hit":"PRIORITY","outputs":[`+
		`{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":`+p10Rows+`}}]`)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	for _, s := range []struct {
		what, method, path, body string
		want                     int
	}{
		{"a PATCH of name whose Hook sets the HookSet seal", "PATCH", "", `{"name":"seal"}`, 200},
		{"shut, whose Hook edits name (its own field stage unread)", "POST", "/shut", `{}`, 200},
		{"renote, which changes its own Input note alone", "POST", "/renote", `{"note":"x"}`, 200},
		{"rewrap, whose Hook sets renote's Input: the plain ask of note", "POST", "/rewrap", `{}`, 403},
		{"a PATCH of tag", "PATCH", "", `{"tag":"x"}`, 403},
		{"a PATCH of name whose Hook adds a key no field declares (item 8)", "PATCH", "", `{"name":"extra"}`, 0},
	} {
		c, b := asUser(a, "", "POST", "/quires", `{}`)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		id := idOf(t, b)
		hs := []string{"If-Match", `"1"`}
		if s.method == "PATCH" {
			hs = append(hs, "Content-Type", "application/merge-patch+json")
		}
		c, b = asUser(a, "", s.method, "/quires/"+id+s.path, s.body, hs...)
		switch {
		case s.want == 0 && c < 400: // refused, whatever refuses it (the engine's unknown_field, before any row), and nothing of it stored
			t.Errorf("%s: %d %s, want it refused", s.what, c, b)
		case s.want != 0 && c != s.want:
			t.Errorf("%s: %d %s, want %d", s.what, c, b, s.want)
		}
		if _, got := asUser(a, "", "GET", "/quires/"+id, ""); strings.Contains(got, "zzz") {
			t.Errorf("%s: the undeclared key was stored: %s", s.what, got)
		}
	}
}
