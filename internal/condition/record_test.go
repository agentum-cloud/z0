// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// lines are the records an exists asks: no Ref to an order, so such an exists joins on nothing and names the record asked by $record.
var lines = model.Resource{Name: "line", Fields: []model.Field{
	{Name: "region", Type: model.String, Optional: true},
	{Name: "count", Type: model.Int, Optional: true},
	{Name: "pin", Type: model.String, Secret: true, Optional: true},
}}

func withLines() model.Resource {
	o := orders
	o.Peers = map[string]model.Resource{"line": lines}
	return o
}

func recordEnv(record map[string]any) Env {
	e := env(nil, nil, nil)
	e.Mode = ModeScope
	e.Slots[ExistsSlot("line")] = Slot{Fields: fieldsOf(lines)}
	if record != nil {
		e.Slots[RecordSlot] = Slot{Fields: fieldsOf(orders), Rec: record}
	}
	return e
}

func existsDoc(where string) string {
	return `{"exists":{"resource":"line","where":[` + where + `]}}`
}

const refRegion = `{"field":"region","eq":{"ref":"$record.region"}}`

func TestRecordAnExistsWithNoFieldJoinsOnNothingAndNamesTheRecordAsked(t *testing.T) {
	doc := existsDoc(refRegion)
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := n.MarshalJSON(); string(b) != doc {
		t.Fatalf("round trip: %s", b)
	}
	e := recordEnv(nil)
	if err := n.Check(decl(e), ModeScope); err != nil {
		t.Fatal(err)
	}
	c, err := n.Bind(e)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := withLines().Scope([]model.Cond{c})
	if err != nil {
		t.Fatal(err)
	}
	w := ws[0]
	if w.Cmp != model.Exists || w.Field != "" || len(w.Sub) != 1 || w.Sub[0].Cmp != model.Outer || w.Sub[0].Field != "region" || w.Sub[0].Value != "region" {
		t.Fatalf("the tree: %+v", w)
	}
}

func TestRecordTheReferenceIsRefusedWhereItCannotBeJudged(t *testing.T) {
	for name, tc := range map[string]struct{ doc, code string }{
		"outside an exists":    {`{"field":"region","eq":{"ref":"$record.region"}}`, "unknown_path"},
		"in":                   {existsDoc(`{"field":"region","in":[{"ref":"$record.region"}]}`), "kind_mismatch"},
		"an order":             {existsDoc(`{"field":"count","gt":{"ref":"$record.count"}}`), "bad_reference"},
		"a missing field":      {existsDoc(`{"field":"region","eq":{"ref":"$record.nothing"}}`), "unknown_path"},
		"a Secret field":       {existsDoc(`{"field":"region","eq":{"ref":"$record.pin"}}`), "secret_field"},
		"another kind":         {existsDoc(`{"field":"region","eq":{"ref":"$record.count"}}`), "kind_mismatch"},
		"a related Secret":     {existsDoc(`{"field":"pin","eq":{"ref":"$record.region"}}`), "secret_field"},
		"a missing related":    {existsDoc(`{"field":"nothing","eq":{"ref":"$record.region"}}`), "unknown_path"},
		"a reference in a not": {existsDoc(`{"field":"region","eq":{"ref":"$record.region.x"}}`), "bad_reference"},
	} {
		n, err := ParseNode([]byte(tc.doc))
		if err == nil {
			err = n.Check(decl(recordEnv(nil)), ModeScope)
		}
		if err == nil || !slices.ContainsFunc(codes(err), func(c string) bool { return strings.HasSuffix(c, tc.code) }) {
			t.Errorf("%s: %v (want %s)", name, codes(err), tc.code)
		}
	}
}

func TestRecordADeclaredRecordSlotIsAnOrdinaryReference(t *testing.T) {
	n, err := ParseNode([]byte(existsDoc(refRegion)))
	if err != nil {
		t.Fatal(err)
	}
	bind := func(record map[string]any) model.Where {
		c, err := n.Bind(recordEnv(record))
		if err != nil {
			t.Fatal(err)
		}
		ws, err := withLines().Scope([]model.Cond{c})
		if err != nil {
			t.Fatal(err)
		}
		return ws[0].Sub[0]
	}
	if w := bind(map[string]any{"region": "eu"}); w.Cmp != model.Eq || w.Value != "eu" {
		t.Fatalf("a value of the record binds as a constant: %+v", w)
	}
	if w := bind(map[string]any{"region": nil}); w.Cmp != model.Any || len(w.Sub) != 0 {
		t.Fatalf("a NULL binds a condition nothing meets: %+v", w)
	}
}

func TestRecordAModelOuterIsRefusedOutsideAnExistsAndOnADenySide(t *testing.T) {
	o := withLines()
	for name, cs := range map[string][]model.Cond{
		"outside an exists":      {model.CondOuter("region", "region")},
		"another type":           {model.CondExists("line", "", model.CondOuter("count", "region"))},
		"a missing field":        {model.CondExists("line", "", model.CondOuter("region", "nothing"))},
		"a deny side":            {model.CondUnless(model.CondAll(), model.CondAll(model.CondOuter("region", "region")))},
		"a nested exists":        {model.CondExists("line", "", model.CondExists("line", "", model.CondOuter("region", "region")))},
		"under an any":           {model.CondExists("line", "", model.CondAny(model.CondOuter("region", "region"), model.CondEq("region", "eu")))},
		"under an all in an any": {model.CondExists("line", "", model.CondAny(model.CondAll(model.CondOuter("region", "region"))))},
	} {
		if _, err := o.Scope(cs); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	if _, err := o.Scope([]model.Cond{model.CondExists("line", "", model.CondOuter("region", "region"))}); err != nil {
		t.Fatal(err)
	}
}

// the reference names the record the outermost exists is asked of: a nested exists would read the enclosing related record, and an any is
// not a flat conjunction, so both are refused wherever the reference could name another record than the one asked.
func TestRecordTheReferenceIsRefusedInANestedExistsAndUnderAnAny(t *testing.T) {
	for name, doc := range map[string]string{
		"a nested exists":                     existsDoc(existsDoc(refRegion)),
		"a nested exists after an outer atom": existsDoc(`{"field":"region","eq":"eu"},` + existsDoc(refRegion)),
		"under an any":                        existsDoc(`{"any":[` + refRegion + `,{"field":"region","eq":"eu"}]}`),
		"under an all in an any":              existsDoc(`{"any":[{"all":[` + refRegion + `]}]}`),
	} {
		n, err := ParseNode([]byte(doc))
		if err == nil {
			err = n.Check(decl(recordEnv(nil)), ModeScope)
		}
		if err == nil || !strings.Contains(err.Error(), "outermost exists") && !strings.Contains(err.Error(), "under an any") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := n.Bind(recordEnv(nil)); err == nil {
			t.Errorf("%s: bound", name)
		}
	}
	// an any beside the reference, or a nested exists that holds none, leaves the outermost reference as it was
	for name, doc := range map[string]string{
		"an any beside the reference":       existsDoc(`{"any":[{"field":"region","eq":"eu"},{"field":"region","eq":"us"}]},` + refRegion),
		"a nested exists with no reference": existsDoc(existsDoc(`{"field":"region","eq":"eu"}`) + `,` + refRegion),
	} {
		n, err := ParseNode([]byte(doc))
		if err == nil {
			err = n.Check(decl(recordEnv(nil)), ModeScope)
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
