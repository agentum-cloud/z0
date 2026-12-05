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
// two read model.SystemFields, so they cannot disagree.
func TestEverySystemFieldIsTreatedAlikeByTheRowCheckAndTheFactsOfAWrite(t *testing.T) {
	cat := itemCatalogue(t)
	doc := checked(t, cat, "item", tableJSON("", rowJSON("label-only", "allow", `{"field":"$request.action","eq":"patch"}`, `"fields":["label"]`)))
	for _, s := range model.SystemFields {
		if err := checkOnly(cat, "item", tableJSON("", rowJSON("r", "allow", listAll, `"fields":["`+s.Name+`"]`))); err == nil || !strings.Contains(err.Error(), s.Name) {
			t.Errorf("%s: a row lists it: %v", s.Name, err)
		}
		req := z0.Request{Resource: "item", Op: z0.OpPatch, Actor: "ann", Kind: z0.KindPerson,
			Old: map[string]any{"id": "x", "label": "a", s.Name: "1"}, New: map[string]any{"id": "x", "label": "b", s.Name: "2"}}
		if a, err := doc.Eval(cat, nil, req, decision.Credential{}, req.New); err != nil || !a.Allow {
			t.Errorf("%s: a write that changes it and label: %+v %v", s.Name, a, err)
		}
	}
}
