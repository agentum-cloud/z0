// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A text a concat makes is bounded by what a String holds: 25 inputs, each the concat of the one before with itself, would be 2^25 times a
// literal, and are refused at the save, fast (review H1).
func TestConcatChainIsBounded(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}})
	inputs := []string{fmt.Sprintf(`{"name":"x0","value":{"concat":["%s","%[1]s"]}}`, strings.Repeat("a", 1000))}
	const n = 25
	for i := 1; i < n; i++ {
		inputs = append(inputs, fmt.Sprintf(`{"name":"x%d","value":{"concat":[{"ref":"$input.x%d"},{"ref":"$input.x%[2]d"}]}}`, i, i-1))
	}
	table := fmt.Sprintf(`{"hit":"PRIORITY","inputs":[%s],"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},`+
		`"rows":[{"key":"r","when":{"field":"title","eq":{"ref":"$input.x%d"}},"then":{"effect":"deny"}}]}`, strings.Join(inputs, ","), n-1)
	start := time.Now()
	_, err := CheckDecisionTable(cat, "item", []byte(table))
	if err == nil {
		t.Fatal("a chain of 25 doubling concats was saved")
	}
	if d := time.Since(start); d > time.Second*raceScale { // the last concat, built, would be over 30 GB long
		t.Errorf("refused after %v", d)
	}
	t.Log(err)
}

// fold and date are computed by Go alone (design 18.53): fold takes a literal or a fact and never a field of the record, and date is no
// function of a permission table; the functions with a SQL twin stand over a field.
func TestFoldAndDateInAPermissionTable(t *testing.T) {
	t.Parallel()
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
