// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// The engine's own PATCH (a handler's, a Hook's Writer, a Direct) is held to the HookSet declarations as a client's is: a body that names
// the try or the mark of a compensation with another value than the stored one is a 400 "generated" (OpPatch is the operation of all of them).
func TestAnEnginePatchNamingAHookSetFieldIsRefused(t *testing.T) {
	rs := model.Link([]model.Resource{{Name: "job", Plural: "jobs", Fields: []model.Field{
		{Name: "try", Type: model.Int, Optional: true, HookSet: true}, {Name: "undoing", Type: model.Bool, Optional: true, HookSet: true},
		{Name: "note", Type: model.String, Optional: true}}}})
	st := testdb.NewStore(t, rs...)
	seed := model.NewRecord(model.Record{"try": json.Number("1"), "undoing": false}, model.Stamp{})
	id := seed["id"].(string)
	if err := st.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("job", seed) }); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"undoing":true}`, `{"try":7}`, `{"undoing":true,"try":2,"note":"x"}`} {
		var patch model.Record
		d := json.NewDecoder(strings.NewReader(body))
		d.UseNumber()
		if err := d.Decode(&patch); err != nil {
			t.Fatal(err)
		}
		err := st.Do(t.Context(), func(tx model.Tx) error {
			_, _, err := engine.OpPatch(t.Context(), tx, rs[0], id, patch, model.Stamp{}, 0)
			return err
		})
		inv, ok := errors.AsType[*engine.Invalid](err)
		if !ok || len(inv.Errs) == 0 || inv.Errs[0].Code != model.CodeGenerated {
			t.Errorf("%s: %v, want a fault with code %q", body, err, model.CodeGenerated)
		}
	}
}

// A replace and a patch never clear a Generated field: a store that replaces the whole record (the memory store) keeps what the
// database gave, and a hook sees it in rec.
func TestAReplaceKeepsAGeneratedValue(t *testing.T) {
	var seen any
	r := model.Resource{Name: "sale", Plural: "sales", Fields: []model.Field{
		{Name: "qty", Type: model.Int}, {Name: "number", Type: model.String, Optional: true, Generated: true}}}
	r.Hook = func(_ context.Context, _ model.Request, rec map[string]any) error { seen = rec["number"]; return nil }
	rs := model.Link([]model.Resource{r})
	st := testdb.NewStore(t, rs...)
	seed := model.NewRecord(model.Record{"qty": json.Number("1"), "number": "SO-1"}, model.Stamp{})
	id := seed["id"].(string)
	if err := st.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("sale", seed) }); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(tx model.Tx) (model.Record, bool, error){
		"replace": func(tx model.Tx) (model.Record, bool, error) {
			return engine.OpUpdate(t.Context(), tx, rs[0], id, model.Record{"qty": json.Number("2")}, model.Stamp{}, 0)
		},
		"patch": func(tx model.Tx) (model.Record, bool, error) {
			return engine.OpPatch(t.Context(), tx, rs[0], id, model.Record{"qty": json.Number("3")}, model.Stamp{}, 0)
		},
	} {
		seen = nil
		var got model.Record
		if err := st.Do(t.Context(), func(tx model.Tx) error {
			var err error
			got, _, err = run(tx)
			return err
		}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got["number"] != "SO-1" || seen != "SO-1" {
			t.Errorf("%s: the answer has number %v and the hook saw %v, want SO-1 in both", name, got["number"], seen)
		}
		if err := st.View(t.Context(), func(tx model.Tx) error {
			if stored, _, _ := tx.Get("sale", id); stored["number"] != "SO-1" {
				t.Errorf("%s: stored number %v, want SO-1", name, stored["number"])
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
