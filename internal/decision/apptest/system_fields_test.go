// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// Every system field of core is one the row check refuses in a list of fields and one the facts of a write never count as changed: the
// two read model.SystemFields, so they cannot disagree. The stamps created_by and updated_by are the one exception of the row check (S19):
// a row may list them so a read shows or hides them, and a write still never counts one changed.
func TestEverySystemFieldIsTreatedAlikeByTheRowCheckAndTheFactsOfAWrite(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	doc := Checked(t, cat, "item", TableJSON("", RowJSON("label-only", "allow", `{"field":"$request.action","eq":"patch"}`, `"fields":["label"]`)))
	for _, s := range model.SystemFields {
		err := CheckOnly(cat, "item", TableJSON("", RowJSON("r", "allow", listAll, `"fields":["`+s.Name+`"]`)))
		if stamp := s.Name == "created_by" || s.Name == "updated_by"; stamp && err != nil {
			t.Errorf("%s: a row may list a stamp: %v", s.Name, err)
		} else if !stamp && (err == nil || !strings.Contains(err.Error(), s.Name)) {
			t.Errorf("%s: a row lists it: %v", s.Name, err)
		}
		req := z0.Request{Resource: "item", Op: z0.OpPatch, Actor: "ann", Kind: z0.KindPerson,
			Old: map[string]any{"id": "x", "label": "a", s.Name: "1"}, New: map[string]any{"id": "x", "label": "b", s.Name: "2"}}
		if a, err := onTable(doc).Eval(cat, nil, req, decision.Credential{}, req.New); err != nil || !a.Allow {
			t.Errorf("%s: a write that changes it and label: %+v %v", s.Name, a, err)
		}
	}
}
