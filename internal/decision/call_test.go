// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// fold and date are computed by Go alone (design 18.53): fold takes a literal or a fact and never a field of the record, and date is no
// function of a permission table; the functions with a SQL twin stand over a field.
func TestFoldAndDateInAPermissionTable(t *testing.T) {
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{
		{Name: "title", Type: model.String, Optional: true},
		{Name: "due", Type: model.Date, Optional: true},
		{Name: "price", Type: model.Decimal, Precision: 10, Scale: 2, Optional: true},
	}}
	cat := AppOf([]model.Resource{item})
	table := func(inputs, when string) []byte {
		return []byte(`{"hit":"PRIORITY","inputs":[` + inputs + `],"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"r","when":` + when + `,"then":{"effect":"deny"}},{"key":"all","then":{"effect":"allow"}}]}`)
	}
	const dateRow = `{"field":"due","eq":{"date":[{"ref":"$request.at"},"UTC"]}}`
	for name, c := range map[string]struct {
		inputs, when string
		want         string // "" saves; else a part of the refusal
	}{
		"fold over a literal":      {``, `{"field":"title","eq":{"fold":["NGUYỄN"]}}`, ""},
		"fold over a fact":         {``, `{"field":"title","eq":{"fold":[{"ref":"$request.action"}]}}`, ""},
		"fold over a field":        {`{"name":"x","value":{"fold":[{"ref":"$record.title"}]}}`, `{"field":"$input.x","eq":"a"}`, "kind_mismatch"},
		"fold in an input":         {`{"name":"x","value":{"fold":["A"]}}`, `{"field":"title","eq":{"ref":"$input.x"}}`, ""},
		"date in a row":            {``, dateRow, "no function of a permission table"},
		"date in an input":         {`{"name":"x","value":{"date":[{"ref":"$request.at"},"UTC"]}}`, `{"field":"due","eq":{"ref":"$input.x"}}`, "no function of a permission table"},
		"date over a field":        {`{"name":"x","value":{"date":[{"ref":"$record.due"},"UTC"]}}`, `{"field":"$input.x","ne":null}`, "kind_mismatch"},
		"round over a field":       {`{"name":"x","value":{"round":[{"ref":"$record.price"},1]}}`, `{"field":"price","eq":{"ref":"$input.x"}}`, ""},
		"round to 13 places":       {``, `{"field":"price","eq":{"round":[1.5,13]}}`, "wrong_type"},
		"max of two":               {``, `{"field":"price","gt":{"max":[{"ref":"$request.auth_age"},5]}}`, ""},
		"concat with a text field": {`{"name":"x","value":{"concat":[{"ref":"$record.title"},"!"]}}`, `{"field":"title","eq":{"ref":"$input.x"}}`, ""},
	} {
		_, err := CheckDecisionTable(cat, "item", table(c.inputs, c.when))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v (want a refusal with %q)", name, err, c.want)
		}
	}
}
