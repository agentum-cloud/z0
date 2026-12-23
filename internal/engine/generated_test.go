// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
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
	t.Parallel()
	rs := model.Link([]model.Resource{{Name: "job", Plural: "jobs", Fields: []model.Field{
		{Name: "try", Type: model.Int, Optional: true, HookSet: true}, {Name: "compensation_started", Type: model.Bool, Optional: true, HookSet: true},
		{Name: "note", Type: model.String, Optional: true}}}})
	st := testdb.NewStore(t, rs...)
	seed := model.NewRecord(model.Record{"try": json.Number("1"), "compensation_started": false}, model.Stamp{})
	id := seed["id"].(string)
	if err := st.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("job", seed) }); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"compensation_started":true}`, `{"try":7}`, `{"compensation_started":true,"try":2,"note":"x"}`} {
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
