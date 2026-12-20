// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// guardRes has a field of every kind a guard reads: a Strict Enum two actions move, an Enum a third moves, a Strict Int no action sets, an
// Immutable, a HookSet and a Generated field, the Enum and the Input of an action r.Only gives a handler, a File, and a plain note no guard reads.
var guardRes = model.Resource{Name: "g", Fields: []model.Field{
	{Name: "status", Type: model.String, Enum: []string{"open", "paid", "shut"}, Default: "open", Strict: true},
	{Name: "stage", Type: model.String, Enum: []string{"a", "b"}, Default: "a"},
	{Name: "count", Type: model.Int, Default: 0, Strict: true},
	{Name: "imm", Type: model.Int, Immutable: true},
	{Name: "hs", Type: model.String, Optional: true, HookSet: true},
	{Name: "gen", Type: model.String, Optional: true, Generated: true},
	{Name: "eff", Type: model.String, Enum: []string{"x", "y"}, Default: "x"},
	{Name: "effin", Type: model.Int, Optional: true},
	{Name: "doc", Type: model.File, Optional: true},
	{Name: "note", Type: model.String, Optional: true},
}, Actions: []model.Action{
	{Name: "pay", Field: "status", To: "paid", From: []string{"open"}},
	{Name: "shut", Field: "status", To: "shut", From: []string{"paid"}},
	{Name: "go", Field: "stage", To: "b", From: []string{"a"}},
	{Name: "recount", Input: []string{"count"}},
	{Name: "settle", Field: "eff", To: "y", From: []string{"x"}, Input: []string{"effin"}},
}, Only: map[string]string{"settle": "billing"}}

// guardVals are values of each field of guardRes, a stale status (no longer in Values) and none among them.
var guardVals = map[string][]any{
	"status": {"open", "paid", "shut", "gone", nil},
	"stage":  {"a", "b", nil},
	"count":  {json.Number("0"), json.Number("5"), nil},
	"imm":    {json.Number("1"), json.Number("2"), nil},
	"hs":     {"p", "q", nil},
	"gen":    {"p", "q", nil},
	"eff":    {"x", "y", nil},
	"effin":  {json.Number("1"), json.Number("2"), nil},
	"doc":    {"d1", "d2", nil},
	"note":   {"n", "m", nil},
}

// guardBases are (old, rec) pairs of writes: none changed, a legal move, a Strict Int changed, two moves at once, a note changed, the effect
// of another's action, and a stale status kept.
func guardBases() [][2]model.Record {
	old := model.Record{"status": "open", "stage": "a", "count": json.Number("0"), "imm": json.Number("1"), "hs": "p", "gen": "p", "eff": "x", "note": "n"}
	with := func(r model.Record, kv ...any) model.Record {
		r = maps.Clone(r)
		for i := 0; i < len(kv); i += 2 {
			r[kv[i].(string)] = kv[i+1]
		}
		return r
	}
	stale := with(old, "status", "gone")
	return [][2]model.Record{
		{old, old}, {old, with(old, "status", "paid")}, {old, with(old, "count", json.Number("5"))}, {old, with(old, "status", "paid", "stage", "b")},
		{old, with(old, "note", "m")}, {old, with(old, "eff", "y", "effin", json.Number("1"))}, {old, with(old, "imm", json.Number("2"), "hs", "q")},
		{stale, stale}, {stale, with(stale, "status", "open")},
	}
}

// guardAnswer is what a guard answers, every fault with its field, for comparing two answers.
func guardAnswer(err error) string {
	if inv, ok := errors.AsType[*Invalid](err); ok {
		return fmt.Sprint(inv.Errs)
	}
	return fmt.Sprint(err)
}

// undeclaredReads are the ways g breaks its declaration on r (MaskWrite hcover, hrefl, and Go-must 7): its answer changes with the stored
// value of a field it does not declare (the new value held), or with the value of a field a write leaves as it is (old and new alike, the
// field declared or not), or it refuses a write that changes nothing. The body is the new record, as a PUT names it.
func undeclaredReads(r model.Resource, g guard) (out []string) {
	ctx := context.Background()
	run := func(old, rec model.Record) string { return guardAnswer(g.check(ctx, r, old, rec, rec)) }
	for _, w := range guardBases() {
		old, rec := w[0], w[1]
		if a := run(old, old); a != fmt.Sprint(nil) {
			out = append(out, fmt.Sprintf("it refuses a write that changes nothing of %v: %s", old, a))
		}
		for _, f := range r.Fields {
			for _, x := range guardVals[f.Name] {
				for _, y := range guardVals[f.Name] {
					set := func(r model.Record, v any) model.Record { r = maps.Clone(r); r[f.Name] = v; return r }
					if ax, ay := run(set(old, x), set(rec, x)), run(set(old, y), set(rec, y)); ax != ay {
						out = append(out, fmt.Sprintf("%s kept at %v or %v answers %s or %s", f.Name, x, y, ax, ay))
					}
					if !g.reads(r, f) {
						if ax, ay := run(set(old, x), rec), run(set(old, y), rec); ax != ay {
							out = append(out, fmt.Sprintf("it reads the stored %s, which it does not declare: %v or %v answers %s or %s", f.Name, x, y, ax, ay))
						}
					}
				}
			}
		}
	}
	return out
}

// MaskWrite Go-must 1 and 7 (hcover, hrefl, narrow_guarded_breaks): each guard reads the stored value of the fields it declares alone, each
// its own field's, and accepts a value a write leaves as it is; guarded is what they declare, the File a claim reads included, and never the
// plain note. The check catches a guard that reads a field it does not declare: checkImmutable declared for imm alone reads count too.
func TestEachGuardReadsOnlyWhatItDeclares(t *testing.T) {
	t.Parallel()
	for i, g := range guards {
		if g.check == nil {
			continue
		}
		if bad := undeclaredReads(guardRes, g); len(bad) > 0 {
			t.Errorf("guard %d: %d breaks of its declaration, the first: %s", i, len(bad), bad[0])
		}
	}
	lying := guard{func(_ model.Resource, f model.Field) bool { return f.Name == "imm" }, guards[1].check}
	if bad := undeclaredReads(guardRes, lying); !slices.ContainsFunc(bad, func(s string) bool { return strings.HasPrefix(s, "it reads the stored count") }) {
		t.Errorf("a guard that reads count without declaring it is not caught: %v", bad)
	}
	var got []string
	for _, f := range guardRes.Fields {
		if guarded(guardRes, f) {
			got = append(got, f.Name)
		}
	}
	if want := []string{"status", "stage", "count", "imm", "hs", "gen", "eff", "effin", "doc"}; !slices.Equal(got, want) {
		t.Errorf("the guarded fields are %v, want %v", got, want)
	}
}
