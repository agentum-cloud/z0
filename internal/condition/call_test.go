// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The grammar of the built-in functions: parse, check and bind. Their meaning on PostgreSQL is internal/postgres/builtins_test.go, and the
// Go meaning of model.Call internal/model/call_test.go.

package condition

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestCallRoundTripsAndMinMaxAreTwoThings(t *testing.T) {
	t.Parallel()
	doc := `{"field":"amount","eq":{"round":[{"+":[{"abs":[-1]},{"min":[1,2]}]},2]}}`
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(n); string(b) != doc {
		t.Fatalf("round trip: %s", b)
	}
	if v := n.Vals[0]; v.Kind != Call || v.Fn != "round" || v.Args[0].Args[1].Kind != Call {
		t.Fatalf("not read as calls: %+v", v)
	}
	in, err := ParseInputs([]byte(`[{"name":"x","value":{"min":{"resource":"approval","field":"n"}}}]`))
	if err != nil || in[0].Value.Kind != Aggregate {
		t.Fatalf("min of an object is the aggregate: %v %+v", err, in)
	}
}

func TestCallParseRefusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ doc, code string }{
		"too few":          {`{"field":"amount","eq":{"round":[1]}}`, FaultWrongType},
		"too many":         {`{"field":"region","eq":{"trim":["a","b"]}}`, FaultWrongType},
		"not a list":       {`{"field":"region","eq":{"concat":"a"}}`, FaultNotScalar},
		"no such function": {`{"field":"region","eq":{"upper":["a"]}}`, FaultNotScalar},
	} {
		_, err := ParseNode([]byte(tc.doc))
		if err == nil || !strings.Contains(strings.Join(codes(err), " "), tc.code) {
			t.Errorf("%s: %v (want %s)", name, err, tc.code)
		}
	}
}

// Check: fold and date are Go's alone, so an open term (a field of the record judged) is refused; the functions with a twin take one; round's
// S is a literal from 0 to 12; a text takes a text.
func TestCallCheckRefusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ value, code string }{
		"fold over a field":     {`{"fold":[{"ref":"$record.region"}]}`, FaultKindMismatch},
		"fold inside a trim":    {`{"trim":[{"fold":[{"ref":"$record.region"}]}]}`, FaultKindMismatch},
		"date over a field":     {`{"date":[{"ref":"$record.placed"},"UTC"]}`, FaultKindMismatch},
		"round to 13 places":    {`{"round":[1,13]}`, FaultWrongType},
		"round to -1 places":    {`{"round":[1,-1]}`, FaultWrongType},
		"round to 1.5 places":   {`{"round":[1,1.5]}`, FaultWrongType},
		"round to a ref":        {`{"round":[1,{"ref":"$trigger.count"}]}`, FaultWrongType},
		"round to null":         {`{"round":[1,null]}`, FaultWrongType},
		"trim of a number":      {`{"trim":[1]}`, FaultKindMismatch},
		"abs of a text":         {`{"abs":["a"]}`, FaultKindMismatch},
		"concat of a number":    {`{"concat":["a",{"ref":"$trigger.count"}]}`, FaultKindMismatch},
		"date of a text":        {`{"date":["not an instant","UTC"]}`, FaultKindMismatch},
		"fold over a literal":   {`{"fold":["ABC"]}`, ""},
		"fold over a fact":      {`{"fold":[{"ref":"$trigger.region"}]}`, ""},
		"round over a field":    {`{"round":[{"ref":"$record.amount"},2]}`, ""},
		"split over a field":    {`{"split_part":[{"ref":"$record.region"},",",1]}`, ""},
		"a function in a sum":   {`{"+":[{"length":["abc"]},{"round":[{"ref":"$record.amount"},0]}]}`, ""},
		"a dated now":           {`{"date":[{"now":"-24h"},"UTC"]}`, ""},
		"fold the record again": {`{"fold":[{"concat":["a",{"ref":"$record.region"}]}]}`, FaultKindMismatch},
	} {
		in, err := ParseInputs([]byte(`[{"name":"x","value":` + tc.value + `}]`))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		n, err := ParseNode([]byte(`{"field":"$input.x","ne":null}`))
		if err == nil {
			err = n.Check(decl(env(nil, nil, nil)), in...)
		}
		if tc.code == "" && err != nil || tc.code != "" && (err == nil || !strings.Contains(strings.Join(codes(err), " "), tc.code)) {
			t.Errorf("%s: %v (want %q)", name, err, tc.code)
		}
	}
}

// A function of a text takes an Email as its text (a field of the record, a generated value's operand), gives a String, and still refuses a
// number-only function; an Email compared with a String is kind_mismatch, whichever side the Email is.
func TestCallsOfATextTakeAnEmail(t *testing.T) {
	t.Parallel()
	email, text := model.Types[model.Email].Name, model.Types[model.String].Name
	fields := []Field{{Name: "mail", Kind: email}, {Name: "name", Kind: text}}
	for name, tc := range map[string]struct{ value, kind string }{
		"split_part": {`{"split_part":[{"ref":"$record.mail"},"@",2]}`, text},
		"trim":       {`{"trim":[{"ref":"$record.mail"}]}`, text},
		"length":     {`{"length":[{"ref":"$record.mail"}]}`, decimalKind},
		"concat":     {`{"concat":[{"ref":"$record.mail"},"!"]}`, text},
	} {
		v, err := ParseValue([]byte(tc.value))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if e, kind, err := RecordValue(v, fields); err != nil || kind != tc.kind || e == nil {
			t.Errorf("%s: %v, %q (want the kind %q)", name, err, kind, tc.kind)
		}
	}
	v, _ := ParseValue([]byte(`{"abs":[{"ref":"$record.mail"}]}`))
	if _, _, err := RecordValue(v, fields); err == nil || !strings.Contains(strings.Join(codes(err), " "), FaultKindMismatch) {
		t.Errorf("abs of an Email: %v (want %s)", err, FaultKindMismatch)
	}
	for name, doc := range map[string]string{
		"an Email against a String field":  `{"field":"name","eq":{"ref":"$record.mail"}}`,
		"a String field against an Email":  `{"field":"mail","eq":{"ref":"$record.name"}}`,
		"an Email against a function text": `{"field":"mail","eq":{"trim":[{"ref":"$record.mail"}]}}`,
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := RecordNode(n, fields); err == nil || !strings.Contains(strings.Join(codes(err), " "), FaultKindMismatch) {
			t.Errorf("%s: %v (want %s)", name, err, FaultKindMismatch)
		}
	}
}

// An argument that could not be read has its one fault and no second one: the kind of a value never read is not judged (call.go, `read &&`).
func TestCallOfAnUnreadArgumentIsItsOneFault(t *testing.T) {
	t.Parallel()
	only := func(doc string, err error, want string) {
		t.Helper()
		var got []string
		for _, c := range codes(err) {
			got = append(got, c[strings.LastIndex(c, " ")+1:])
		}
		if !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("%s: faults %q, want exactly [%s] (%v)", doc, got, want, err)
		}
	}
	fields := []Field{{Name: "mail", Kind: model.Types[model.Email].Name}}
	for _, doc := range []string{`{"trim":[{"ref":"$record.nope"}]}`, `{"split_part":[{"ref":"$record.nope"},"@",2]}`} {
		v, err := ParseValue([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		_, _, err = RecordValue(v, fields)
		only(doc, err, FaultUnknownPath)
	}
	// a fact whose value is a list is not read; its declared kind (a String, not a number abs takes) is not judged on top
	const doc = `{"field":"amount","eq":{"abs":[{"ref":"$actor.region"}]}}`
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	_, err = n.Bind(env(map[string]any{"region": []any{"eu"}}, nil, nil))
	only(doc, err, FaultNotScalar)
}

// The same in a bind, where Go computes: a fact of the kind Email is the text of a function, and a comparison with a String stays refused.
func TestCallOfAnEmailFactIsComputedInGo(t *testing.T) {
	t.Parallel()
	d := append(FieldsOf(orders), Field{Name: "mail", Kind: model.Types[model.Email].Name})
	e := env(nil, nil, nil)
	e.Slots["trigger"] = Slot{Fields: d, Rec: map[string]any{"mail": "ann@example.com"}}
	for _, tc := range []struct {
		doc  string
		want bool
	}{
		{`{"field":"region","eq":{"split_part":[{"ref":"$trigger.mail"},"@",2]}}`, true},
		{`{"field":"region","ne":{"split_part":[{"ref":"$trigger.mail"},"@",1]}}`, true},
		{`{"field":"count","eq":{"length":[{"ref":"$trigger.mail"}]}}`, true},
	} {
		got, err := judge(t, tc.doc, e, map[string]any{"region": "example.com", "count": json.Number("15")})
		if err != nil || got != tc.want {
			t.Errorf("%s: %v, %v (want %v)", tc.doc, got, err, tc.want)
		}
	}
	if _, err := judge(t, `{"field":"region","eq":{"ref":"$trigger.mail"}}`, e, map[string]any{"region": "ann@example.com"}); err == nil || !strings.Contains(strings.Join(codes(err), " "), FaultKindMismatch) {
		t.Errorf("an Email fact against a String field: %v (want %s)", err, FaultKindMismatch)
	}
}

// Bind computes a function over closed values in Go, where fold runs the app's fold and round goes half to even.
func TestCallBinds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		doc  string
		rec  map[string]any
		want bool
	}{
		// fold: the default fold strips accents and case, and only what is folded is compared
		{`{"field":"region","eq":{"fold":["NGUYỄN"]}}`, map[string]any{"region": "nguyen"}, true},
		{`{"field":"region","eq":{"fold":["NGUYỄN"]}}`, map[string]any{"region": "Nguyen"}, false},
		{`{"field":"region","eq":{"fold":["한국"]}}`, map[string]any{"region": "한국"}, true},                      // the fold of a rule ends with the composed form, as a literal is typed
		{`{"field":"region","eq":{"fold":[{"ref":"$trigger.region"}]}}`, map[string]any{"region": "eu"}, true}, // the trigger holds "EU"
		// round: half to even
		{`{"field":"amount","eq":{"round":[2.345,2]}}`, map[string]any{"amount": "2.34"}, true},
		{`{"field":"amount","eq":{"round":[2.355,2]}}`, map[string]any{"amount": "2.36"}, true},
		{`{"field":"amount","eq":{"round":[-2.5,0]}}`, map[string]any{"amount": "-2.00"}, true},
		{`{"field":"amount","eq":{"round":[-1.5,0]}}`, map[string]any{"amount": "-2.00"}, true},
		{`{"field":"amount","eq":{"round":[0.5,0]}}`, map[string]any{"amount": "0.00"}, true},
		{`{"field":"amount","eq":{"round":[1.5,0]}}`, map[string]any{"amount": "2.00"}, true},
		{`{"field":"amount","eq":{"round":[1.5,0]}}`, map[string]any{"amount": "1.00"}, false},
		// the rest
		{`{"field":"region","eq":{"trim":["  a  "]}}`, map[string]any{"region": "a"}, true},
		{`{"field":"region","eq":{"trim":["\tA"]}}`, map[string]any{"region": "A"}, false}, // only U+0020 is stripped
		{`{"field":"count","eq":{"length":["Straße"]}}`, map[string]any{"count": json.Number("6")}, true},
		{`{"field":"amount","eq":{"abs":[-3.5]}}`, map[string]any{"amount": "3.50"}, true},
		{`{"field":"region","eq":{"concat":["a","b"]}}`, map[string]any{"region": "ab"}, true},
		{`{"field":"amount","eq":{"min":[3,2.5]}}`, map[string]any{"amount": "2.50"}, true},
		{`{"field":"amount","eq":{"max":[3,2.5]}}`, map[string]any{"amount": "3.00"}, true},
		{`{"field":"region","eq":{"split_part":["a,b,c",",",2]}}`, map[string]any{"region": "b"}, true},
		{`{"field":"region","eq":{"split_part":["a,b,c",",",9]}}`, map[string]any{"region": ""}, true},
		// NULL in gives NULL, and what cannot be computed is NULL too: neither eq nor ne holds
		{`{"field":"region","eq":{"concat":["a",null]}}`, map[string]any{"region": "a"}, false},
		{`{"field":"region","ne":{"concat":["a",null]}}`, map[string]any{"region": "a"}, false},
		{`{"field":"region","ne":{"split_part":["a,b",",",0]}}`, map[string]any{"region": "a"}, false},
		{`{"field":"region","ne":{"split_part":["a,b","",1]}}`, map[string]any{"region": "a"}, false},
	} {
		e := env(nil, map[string]any{"region": "EU"}, nil)
		got, err := judge(t, tc.doc, e, tc.rec)
		if err != nil || got != tc.want {
			t.Errorf("%s on %v: %v, %v (want %v)", tc.doc, tc.rec, got, err, tc.want)
		}
	}
}

// date and fold over facts are decided at bind to TRUE, FALSE or NULL; a zone is the IANA database's, never the host's.
func TestCallDateAndTheAppsFold(t *testing.T) {
	t.Parallel()
	date, instant, text := model.Types[model.Date].Name, model.Types[model.Time].Name, model.Types[model.String].Name
	fields := []Field{{Name: "day", Kind: date}, {Name: "seen", Kind: instant}, {Name: "who", Kind: text}}
	rec := map[string]any{"day": "2026-12-10", "seen": time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC), "who": "ABC"}
	e := Env{At: at, Slots: map[string]Slot{Subject: {Fields: fields}, "request": {Fields: fields, Rec: rec}}}
	for _, tc := range []struct {
		doc  string
		want model.Tri
	}{
		{`{"field":"$request.day","eq":{"date":["2026-12-09T20:00:00Z","Asia/Ho_Chi_Minh"]}}`, model.TriTrue},
		{`{"field":"$request.day","eq":{"date":["2026-12-09T20:00:00Z","UTC"]}}`, model.TriFalse},
		{`{"field":"$request.day","eq":{"date":[{"ref":"$request.seen"},"UTC"]}}`, model.TriTrue},
		{`{"field":"$request.day","eq":{"date":[{"ref":"$request.seen"},"America/New_York"]}}`, model.TriFalse}, // 2026-12-09 there
		{`{"field":"$request.day","eq":{"date":[{"now":"-24h"},"UTC"]}}`, model.TriFalse},                       // 2026-12-01
		{`{"field":"$request.day","eq":{"date":[null,"UTC"]}}`, model.TriUnknown},
		{`{"field":"$request.day","eq":{"date":["2026-12-10T00:00:00Z",null]}}`, model.TriUnknown},
		{`{"field":"$request.day","eq":{"date":["2026-12-10T00:00:00Z","Mars/Base"]}}`, model.TriUnknown},
		{`{"field":"$request.day","eq":{"date":["2026-12-10T00:00:00Z",""]}}`, model.TriUnknown},      // "" is UTC to LoadLocation: refused
		{`{"field":"$request.day","eq":{"date":["2026-12-10T00:00:00Z","Local"]}}`, model.TriUnknown}, // the host's own: refused
		{`{"field":"$request.who","eq":{"fold":["abc"]}}`, model.TriFalse},                            // the default fold of "abc" is "abc", not "ABC"
	} {
		n, err := ParseNode([]byte(tc.doc))
		if err != nil {
			t.Fatalf("%s: %v", tc.doc, err)
		}
		c, err := n.Bind(e)
		if err != nil {
			t.Fatalf("%s: %v", tc.doc, err)
		}
		if got, ok := model.ConstOf(c); !ok || got != tc.want {
			t.Errorf("%s: %v %v (want %v)", tc.doc, got, ok, tc.want)
		}
	}
	e.Fold = strings.ToUpper // the app's own fold is the one fold runs
	n, _ := ParseNode([]byte(`{"field":"$request.who","eq":{"fold":["abc"]}}`))
	if c, err := n.Bind(e); err != nil {
		t.Fatal(err)
	} else if got, ok := model.ConstOf(c); !ok || got != model.TriTrue {
		t.Errorf("the app's fold: %v %v", got, ok)
	}
}

// A fact that holds U+0000 never reaches a function: the bind refuses it as it does for every comparison (kind_mismatch, an error of the run
// with the text of no value), so no function computes on a text PostgreSQL could not hold (Builtins).
func TestCallOfAFactWithNUL(t *testing.T) {
	t.Parallel()
	e := env(nil, map[string]any{"region": "a\x00b"}, nil)
	for _, doc := range []string{
		`{"field":"region","eq":{"ref":"$trigger.region"}}`, // the old behaviour, the control
		`{"field":"region","eq":{"concat":["a",{"ref":"$trigger.region"}]}}`,
		`{"field":"region","ne":{"fold":[{"ref":"$trigger.region"}]}}`,
	} {
		if _, err := judge(t, doc, e, map[string]any{"region": "a"}); err == nil || !strings.Contains(strings.Join(codes(err), " "), FaultKindMismatch) {
			t.Errorf("%s: %v", doc, err)
		}
	}
}
