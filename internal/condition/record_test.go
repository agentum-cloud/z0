// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"slices"
	"strings"
	"testing"
	"time"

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
	if w.Cmp != model.Exists || w.Field != "" || len(w.Sub) != 1 || w.Sub[0].Cmp != model.Outer || w.Sub[0].Field != "region" || w.Sub[0].Value != (model.OuterRef{Field: "region", Cmp: model.Eq}) {
		t.Fatalf("the tree: %+v", w)
	}
}

func TestRecordTheReferenceIsRefusedWhereItCannotBeJudged(t *testing.T) {
	for name, tc := range map[string]struct{ doc, code string }{
		"outside an exists":    {`{"field":"region","eq":{"ref":"$record.region"}}`, "unknown_path"},
		"in":                   {existsDoc(`{"field":"region","in":[{"ref":"$record.region"}]}`), "kind_mismatch"},
		"an order on a string": {existsDoc(`{"field":"region","gt":{"ref":"$record.region"}}`), "kind_mismatch"},
		"in on an id":          {existsDoc(`{"field":"id","in":[{"ref":"$record.region"}]}`), "bad_reference"},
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

func TestRecordAnOrderedReferenceCarriesItsComparison(t *testing.T) {
	for _, op := range []model.Cmp{model.Eq, model.Gt, model.Gte, model.Lt, model.Lte} {
		n, err := ParseNode([]byte(existsDoc(`{"field":"count","` + string(op) + `":{"ref":"$record.count"}}`)))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Check(decl(recordEnv(nil)), ModeScope); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		c, err := n.Bind(recordEnv(nil))
		if err != nil {
			t.Fatal(err)
		}
		ws, err := withLines().Scope([]model.Cond{c})
		if err != nil {
			t.Fatal(err)
		}
		if got := ws[0].Sub[0]; got.Cmp != model.Outer || got.Value != (model.OuterRef{Field: "count", Cmp: op}) {
			t.Errorf("%s: %+v", op, got)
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
		"outside an exists":      {model.CondOuter("region", "region", model.Eq)},
		"another type":           {model.CondExists("line", "", model.CondOuter("count", "region", model.Eq))},
		"a missing field":        {model.CondExists("line", "", model.CondOuter("region", "nothing", model.Eq))},
		"a deny side":            {model.CondUnless(model.CondAll(), model.CondAll(model.CondOuter("region", "region", model.Eq)))},
		"an order on a string":   {model.CondExists("line", "", model.CondOuter("region", "region", model.Gte))},
		"an in":                  {model.CondExists("line", "", model.CondOuter("region", "region", model.In))},
		"no comparison":          {model.CondExists("line", "", model.CondOuter("region", "region", "like"))},
		"a nested exists":        {model.CondExists("line", "", model.CondExists("line", "", model.CondOuter("region", "region", model.Eq)))},
		"under an any":           {model.CondExists("line", "", model.CondAny(model.CondOuter("region", "region", model.Eq), model.CondEq("region", "eu")))},
		"under an all in an any": {model.CondExists("line", "", model.CondAny(model.CondAll(model.CondOuter("region", "region", model.Eq))))},
	} {
		if _, err := o.Scope(cs); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	if _, err := o.Scope([]model.Cond{model.CondExists("line", "", model.CondOuter("region", "region", model.Eq))}); err != nil {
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

func TestRecordTheActorIDNamesARecordOrNone(t *testing.T) {
	const uid, none = "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c", "00000000-0000-0000-0000-000000000000"
	fields := []Field{{Name: "owner", Kind: "ref"}}
	n, err := ParseNode([]byte(`{"field":"owner","eq":{"ref":"$actor.id"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{uid: uid, "mona": none, strings.ToUpper(uid): none} {
		e := Env{At: time.Now(), Mode: ModeScope, Slots: map[string]Slot{
			Subject: {Fields: fields}, "actor": {Fields: []Field{{Name: "id", Kind: "string"}}, Rec: map[string]any{"id": id}},
		}}
		if err := n.Check(decl(e), ModeScope); err != nil {
			t.Fatal(err)
		}
		c, err := n.Bind(e)
		if err != nil {
			t.Fatal(err)
		}
		ws, err := model.Resource{Name: "r", Fields: []model.Field{{Name: "owner", Type: model.Ref}}}.Scope([]model.Cond{c})
		if err != nil || ws[0].Cmp != model.Eq || ws[0].Value != want {
			t.Errorf("%s binds %+v %v, want %s", id, ws, err, want)
		}
	}
}
