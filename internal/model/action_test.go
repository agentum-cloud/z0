// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"testing"
)

// TestEveryOpIsReservedForMoves: a move and an action are one string to a Rule, so a constant of type Op that
// policy.go gains must be in Ops, and so in ReservedActions. The constants are read from the source, so a new one cannot be missed.
func TestEveryOpIsReservedForMoves(t *testing.T) {
	t.Parallel()
	f, err := parser.ParseFile(token.NewFileSet(), "policy.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok {
			if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "Op" {
				for _, v := range vs.Values {
					found = append(found, v.(*ast.BasicLit).Value[1:len(v.(*ast.BasicLit).Value)-1])
				}
			}
		}
		return true
	})
	if len(found) < 7 {
		t.Fatalf("found only the actions %v", found)
	}
	for _, a := range found {
		if !slices.Contains(ReservedActions, a) {
			t.Errorf("the action %q is not in ReservedActions: add it to Ops", a)
		}
	}
}

// Edits leave out the move's field and Input and a HookSet field, whatever changed, and whatever the provenance says of them, and a
// field the write keeps.
func TestEditsLeaveOutTheMovesOwnAndAHookSetField(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "doc", Fields: []Field{
		{Name: "status", Type: String, Enum: []string{"open", "shut"}, Default: "open"},
		{Name: "qty", Type: String}, {Name: "hs", Type: String, HookSet: true}, {Name: "note", Type: String}, {Name: "tag", Type: String},
	}}
	m := Action{Name: "shut", Field: "status", To: "shut", From: []string{"open"}, Input: []string{"qty"}}
	old := map[string]any{"status": "open", "qty": "1", "hs": "a", "note": "x", "tag": "t"}
	rec := map[string]any{"status": "shut", "qty": "2", "hs": "b", "note": "y", "tag": "t"}
	for _, named := range []map[string]bool{nil, {"status": true, "qty": true, "hs": true}} {
		if got := r.Edits(m, old, rec, named); !slices.Equal(got, []string{"note"}) {
			t.Errorf("named %v: %v, want note alone", named, got)
		}
	}
}

// Whatever is stored, a write is judged as an action that was foretold of it, or its record is in no state that the route's action starts from: every pair of a stored
// and a sent value, of steps that share an end, one that takes any value, two fields with steps, and an edit that names no action.
func TestAnActionIsForetold(t *testing.T) {
	t.Parallel()
	states, seals := []string{"new", "sent", "approved", "void"}, []string{"wax", "ink"}
	r := Resource{Name: "deed", Fields: []Field{{Name: "status", Type: String, Enum: states}, {Name: "seal", Type: String, Enum: seals}}, Actions: []Action{
		{Name: "set", Field: "status", Any: true}, // before those with an end, which a write is all the same
		{Name: "approve", Field: "status", From: []string{"new"}, To: "approved"},
		{Name: "force", Field: "status", From: []string{"sent", "void"}, To: "approved"},
		{Name: "send", Field: "status", From: []string{"new"}, To: "sent"},
		{Name: "press", Field: "seal", From: []string{"ink"}, To: "wax"},
		{Name: "note"},
	}}
	pairs, others := 0, 0
	for _, want := range []string{"", "set", "approve", "force", "send", "press", "note", "activate"} {
		m, named := r.ActionByName(want)
		for _, was := range append([]string{""}, states...) {
			for _, wasSeal := range append([]string{""}, seals...) {
				for _, status := range append([]string{""}, states...) {
					for _, seal := range append([]string{""}, seals...) {
						ends := map[string]any{}
						if status != "" {
							ends["status"] = status
						}
						if seal != "" {
							ends["seal"] = seal
						}
						if named && !m.Any && m.Field != "" { // the route puts the end in
							ends = map[string]any{m.Field: m.To}
						}
						old := map[string]any{"status": was, "seal": wasSeal}
						left := maps.Clone(old)
						maps.Copy(left, ends)
						got, _ := r.Derive(old, left, want)
						if named && !m.Offered(old) || want == "activate" {
							continue // it is refused as no step; and what core does itself is no step of a field
						}
						pairs++
						if got != want {
							others++
						}
						if may := r.Derivable(want, ends); !slices.Contains(may, got) {
							t.Errorf("%q from %v with %v is judged as %q, and was foretold as %q", want, old, ends, got, may)
						}
					}
				}
			}
		}
	}
	if pairs < 500 || others < 50 {
		t.Errorf("the draw is too thin: %d pairs, %d judged as another", pairs, others)
	}
	if may := r.Derivable("approve", map[string]any{"status": "approved"}); !slices.Equal(may, []string{"approve"}) {
		t.Errorf("an approval is foretold as %q: only its own rows are read", may)
	}
	if may := r.Derivable("activate", nil); !slices.Equal(may, []string{"activate"}) {
		t.Errorf("core's own action is foretold as %q", may)
	}
}
