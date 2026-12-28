// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// pc is one expected fault: the pointer and the code.
type pc struct{ ptr, code string }

func faultsOf(err error) []pc {
	e, ok := err.(*Error)
	if !ok {
		return nil
	}
	var out []pc
	for _, f := range e.Faults {
		out = append(out, pc{f.Field, f.Code})
	}
	return out
}

func TestParseTable(t *testing.T) {
	t.Parallel()
	deep := func(n int) string { // n nested alls around one atom
		return strings.Repeat(`{"all":[`, n) + `{"field":"a","eq":1}` + strings.Repeat(`]}`, n)
	}
	list := func(n int) string {
		vs := make([]string, n)
		for i := range vs {
			vs[i] = fmt.Sprint(i)
		}
		return `{"field":"a","in":[` + strings.Join(vs, ",") + `]}`
	}
	cases := []struct {
		name, in string
		want     []pc // nil: parses
	}{
		{"eq literal", `{"field":"amount","eq":5}`, nil},
		{"gt decimal", `{"field":"amount","gt":500.00}`, nil},
		{"lte string", `{"field":"s","lte":"x"}`, nil},
		{"bool", `{"field":"done","eq":true}`, nil},
		{"in list", `{"field":"s","in":["a","b"]}`, nil},
		{"in refs", `{"field":"s","in":[{"ref":"$actor.id"},"b"]}`, nil},
		{"ref trigger", `{"field":"r","eq":{"ref":"$trigger.region"}}`, nil},
		{"ref step", `{"field":"r","eq":{"ref":"$steps.calc.value"}}`, nil},
		{"ref actor input request", `{"all":[{"field":"a","eq":{"ref":"$actor.x"}},{"field":"a","eq":{"ref":"$input.x"}},{"field":"a","eq":{"ref":"$request.action"}}]}`, nil},
		{"now", `{"field":"t","gt":{"now":"-72h"}}`, nil},
		{"now compound", `{"field":"t","lte":{"now":"1h30m"}}`, nil},
		{"all any", `{"all":[{"any":[{"field":"a","eq":1},{"field":"b","eq":2}]},{"field":"c","gte":3}]}`, nil},
		{"depth 4 ok", deep(4), nil},
		{"in 200 ok", list(200), nil},

		{"not json", `{"field":`, []pc{{"/field", FaultInvalidJSON}}},
		{"empty", ``, []pc{{"", FaultInvalidJSON}}},
		{"trailing data", `{"field":"a","eq":1} {}`, []pc{{"", FaultInvalidJSON}}},
		{"not an object", `[1]`, []pc{{"", FaultWrongType}}},
		{"duplicate key", `{"field":"a","eq":1,"eq":2}`, []pc{{"/eq", FaultDuplicateKey}}},
		{"duplicate field", `{"field":"a","field":"b","eq":2}`, []pc{{"/field", FaultDuplicateKey}}},
		{"duplicate nested", `{"all":[{"field":"a","eq":1,"eq":2}]}`, []pc{{"/all/0/eq", FaultDuplicateKey}}},
		{"duplicate in ref", `{"field":"a","eq":{"ref":"$a.b","ref":"$a.c"}}`, []pc{{"/eq/ref", FaultDuplicateKey}}},
		{"two operators", `{"field":"a","eq":1,"gt":2}`, []pc{{"", FaultTwoOperators}}},
		{"a duplicate and two operators", `{"field":"a","eq":1,"eq":2,"gt":3}`, []pc{{"/eq", FaultDuplicateKey}, {"", FaultTwoOperators}}},
		{"operator and group", `{"field":"a","eq":1,"all":[]}`, []pc{{"", FaultTwoOperators}}},
		{"no operator", `{"field":"a"}`, []pc{{"", FaultMissingOp}}},
		{"no field", `{"eq":1}`, []pc{{"", FaultMissingField}}},
		{"unknown key", `{"field":"a","eq":1,"where":2}`, []pc{{"/where", FaultUnknownKey}}},
		{"unknown operator", `{"field":"a","like":"x"}`, []pc{{"/like", FaultUnknownKey}, {"", FaultMissingOp}}},
		{"not", `{"not":{"field":"a","eq":1}}`, nil},
		{"not of not", `{"not":{"not":{"all":[{"field":"a","eq":1}]}}}`, nil},
		{"not beside", `{"field":"a","eq":1,"not":true}`, []pc{{"", FaultTwoOperators}}},
		{"not of a number", `{"not":1}`, []pc{{"/not", FaultWrongType}}},
		{"not of a list", `{"not":[{"field":"a","eq":1}]}`, []pc{{"/not", FaultWrongType}}},
		{"not with a field", `{"field":"a","not":{"field":"a","eq":1}}`, []pc{{"/field", FaultUnknownKey}}},
		{"not of an empty group", `{"not":{"all":[]}}`, []pc{{"/not/all", FaultEmptyGroup}}},
		{"not too deep", `{"not":{"not":{"not":{"not":{"not":{"field":"a","eq":1}}}}}}`, []pc{{"/not/not/not/not/not", FaultTooDeep}}},
		{"neq", `{"field":"a","neq":1}`, []pc{{"/neq", FaultUnknownKey}, {"", FaultMissingOp}}},
		{"nin", `{"field":"a","nin":[1]}`, []pc{{"/nin", FaultUnknownKey}, {"", FaultMissingOp}}},
		{"nor", `{"field":"a","nor":[1]}`, []pc{{"/nor", FaultUnknownKey}, {"", FaultMissingOp}}},
		{"empty all", `{"all":[]}`, []pc{{"/all", FaultEmptyGroup}}},
		{"empty any nested", `{"all":[{"any":[]}]}`, []pc{{"/all/0/any", FaultEmptyGroup}}},
		{"all not a list", `{"all":{}}`, []pc{{"/all", FaultWrongType}}},
		{"field on group", `{"field":"a","all":[{"field":"a","eq":1}]}`, []pc{{"/field", FaultUnknownKey}}},
		{"empty in", `{"field":"a","in":[]}`, []pc{{"/in", FaultEmptyList}}},
		{"in not a list", `{"field":"a","in":3}`, []pc{{"/in", FaultWrongType}}},
		{"in over cap", list(201), []pc{{"/in", FaultListTooLong}}},
		{"list value", `{"field":"a","eq":[1]}`, []pc{{"/eq", FaultNotScalar}}},
		{"null value", `{"field":"a","gt":null}`, []pc{{"/gt", FaultNotScalar}}},
		{"object value", `{"field":"a","eq":{"x":1}}`, []pc{{"/eq", FaultNotScalar}}},
		{"object value two members", `{"field":"a","eq":{"ref":"$a.b","now":"1h"}}`, []pc{{"/eq", FaultNotScalar}}},
		{"nested list in in", `{"field":"a","in":[[1]]}`, []pc{{"/in/0", FaultNotScalar}}},
		{"ref too deep", `{"field":"a","eq":{"ref":"$trigger.a.b"}}`, []pc{{"/eq/ref", FaultBadReference}}},
		{"ref steps short", `{"field":"a","eq":{"ref":"$steps.calc"}}`, []pc{{"/eq/ref", FaultBadReference}}},
		{"ref no dollar", `{"field":"a","eq":{"ref":"trigger.a"}}`, []pc{{"/eq/ref", FaultBadReference}}},
		{"ref arithmetic", `{"field":"a","eq":{"ref":"$trigger.a+1"}}`, []pc{{"/eq/ref", FaultBadReference}}},
		{"ref index", `{"field":"a","eq":{"ref":"$trigger.a[0]"}}`, []pc{{"/eq/ref", FaultBadReference}}},
		{"ref not a string", `{"field":"a","eq":{"ref":3}}`, []pc{{"/eq/ref", FaultWrongType}}},
		{"now days", `{"field":"a","gt":{"now":"-3d"}}`, []pc{{"/gt/now", FaultCalendarUnit}}},
		{"now months", `{"field":"a","gt":{"now":"-1mo"}}`, []pc{{"/gt/now", FaultCalendarUnit}}},
		{"now junk", `{"field":"a","gt":{"now":"soon"}}`, []pc{{"/gt/now", FaultBadDuration}}},
		{"now empty", `{"field":"a","gt":{"now":""}}`, []pc{{"/gt/now", FaultBadDuration}}},
		{"now fractional", `{"field":"a","gt":{"now":"1.5h"}}`, []pc{{"/gt/now", FaultBadDuration}}},
		{"now too far", `{"field":"a","gt":{"now":"999999h"}}`, []pc{{"/gt/now", FaultBadDuration}}},
		{"bad field name", `{"field":"a.b","eq":1}`, []pc{{"/field", FaultBadName}}},
		{"field not a string", `{"field":1,"eq":1}`, []pc{{"/field", FaultWrongType}}},
		{"NUL in string", `{"field":"a","eq":"x\u0000y"}`, []pc{{"/eq", FaultForbiddenCharacter}}},
		{"depth 5", deep(5), []pc{{"/all/0/all/0/all/0/all/0/all", FaultTooDeep}}},
		{"all faults, not the first", `{"all":[{"field":"a","eq":1,"eq":2},{"field":"b"},{"not":1},{"field":"c","eq":{"ref":"$x"}}]}`, []pc{
			{"/all/0/eq", FaultDuplicateKey}, {"/all/1", FaultMissingOp}, {"/all/2/not", FaultWrongType}, {"/all/3/eq/ref", FaultBadReference}}},
	}
	if len(cases) < 30 {
		t.Fatal("the table has fewer than 30 inputs")
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseNode([]byte(c.in))
			got := faultsOf(err)
			if !slices.Equal(got, c.want) {
				t.Fatalf("faults\n got %v\nwant %v (err %v)", got, c.want, err)
			}
		})
	}
}

// Marshal writes the canonical form, and parsing it again and writing it gives the same bytes.
func TestRoundTripCanonical(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		`{ "eq" : 5 , "field" : "a" }`:                                    `{"field":"a","eq":5}`,
		`{"field":"a","gt":500.00}`:                                       `{"field":"a","gt":500.00}`,
		`{"field":"a","gt":1E2}`:                                          `{"field":"a","gt":1E2}`,
		`{"field":"a","in":["é","<&>",true,{"ref":"$steps.s.v"}]}`:        `{"field":"a","in":["é","\u003c\u0026\u003e",true,{"ref":"$steps.s.v"}]}`,
		`{"field":"t","gt":{"now":"+90m"}}`:                               `{"field":"t","gt":{"now":"1h30m"}}`,
		`{"field":"t","gt":{"now":"-0s"}}`:                                `{"field":"t","gt":{"now":"0s"}}`,
		`{"field":"t","gt":{"now":"-3600s"}}`:                             `{"field":"t","gt":{"now":"-1h"}}`,
		`{"any":[{"all":[{"field":"a","eq":1}]},{"field":"b","lt":"x"}]}`: `{"any":[{"all":[{"field":"a","eq":1}]},{"field":"b","lt":"x"}]}`,
		`{ "not" : {"all":[{"not":{"field":"a","eq":1}}]} }`:              `{"not":{"all":[{"not":{"field":"a","eq":1}}]}}`,
		`{"field":"a","eq":"line\nbreak \"q\" é"}`:                        `{"field":"a","eq":"line\nbreak \"q\" é"}`,
	}
	for in, want := range cases {
		n, err := ParseNode([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		out, _ := json.Marshal(n)
		if string(out) != want {
			t.Errorf("%s\n got %s\nwant %s", in, out, want)
		}
		n2, err := ParseNode(out)
		if err != nil {
			t.Fatalf("again %s: %v", out, err)
		}
		out2, _ := json.Marshal(n2)
		if string(out2) != string(out) {
			t.Errorf("round trip differs: %s then %s", out, out2)
		}
	}
}

// Every atom of the table, inside a node and alone: the same atom, the same codes.
func TestAtomAloneEqualsAtomInNode(t *testing.T) {
	t.Parallel()
	atoms := []string{
		`"eq":5`, `"gt":500.00`, `"lte":"x"`, `"eq":true`, `"in":["create","ship"]`, `"in":[{"ref":"$actor.id"}]`,
		`"eq":{"ref":"$request.action"}`, `"gte":{"now":"-72h"}`, `"lt":{"now":"1h30m"}`,
		// faults
		`"eq":1,"gt":2`, `"like":1`, `"in":[]`, `"in":3`, `"eq":[1]`, `"eq":null`, `"gt":null`, `"eq":{"x":1}`, `"eq":{"ref":"$a"}`,
		`"gt":{"now":"-3d"}`, `"nor":1`, `"in":[[1]]`, `"eq":"a\u0000"`,
	}
	for _, a := range atoms {
		alone, errA := ParseAtom([]byte(`{` + a + `}`))
		node, errN := ParseNode([]byte(`{"field":"f",` + a + `}`))
		fa, fn := faultsOf(errA), faultsOf(errN)
		// the node reports a missing operator at "", the atom alone too; a missing field cannot arise here
		if !slices.Equal(fa, fn) {
			t.Errorf("%s: alone %v, in a node %v", a, fa, fn)
		}
		if errA == nil {
			if len(alone.Vals) != len(node.Vals) || alone.Op != node.Op {
				t.Errorf("%s: alone %v, in a node %v", a, alone, node.Atom)
			}
			bA, _ := json.Marshal(alone)
			bN, _ := json.Marshal(node.Atom)
			if string(bA) != string(bN) {
				t.Errorf("%s: written alone %s, in a node %s", a, bA, bN)
			}
		}
	}
	// the same atom one level down reports the same code at a longer pointer
	_, err := ParseNode([]byte(`{"all":[{"field":"f","in":[]}]}`))
	if got := faultsOf(err); !slices.Equal(got, []pc{{"/all/0/in", FaultEmptyList}}) {
		t.Errorf("nested: %v", got)
	}
}

func TestValuesAreRead(t *testing.T) {
	t.Parallel()
	n, err := ParseNode([]byte(`{"field":"a","in":["s",12.50,false,{"ref":"$steps.calc.value"},{"ref":"$actor.region"},{"now":"-72h"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	v := n.Vals
	if v[0].Kind != Literal || !v[0].Str || v[0].Text != "s" {
		t.Errorf("string: %+v", v[0])
	}
	if v[1].Kind != Literal || v[1].Str || v[1].Text != "12.50" {
		t.Errorf("number is kept as written: %+v", v[1])
	}
	if !v[2].IsBool || v[2].Bool {
		t.Errorf("bool: %+v", v[2])
	}
	if v[3].Kind != Ref || v[3].Slot != "steps" || v[3].Step != "calc" || v[3].Field != "value" {
		t.Errorf("step ref: %+v", v[3])
	}
	if v[4].Kind != Ref || v[4].Slot != "actor" || v[4].Field != "region" || v[4].Step != "" {
		t.Errorf("actor ref: %+v", v[4])
	}
	if v[5].Kind != Now || v[5].Dur != -72*time.Hour {
		t.Errorf("now: %+v", v[5])
	}
}

// The error is the shape of the errors of a 400 invalid_record.
func TestErrorJSON(t *testing.T) {
	t.Parallel()
	_, err := ParseNode([]byte(`{"all":[{"field":"a","eq":1,"eq":2},{"field":"b"}]}`))
	b, _ := json.Marshal(err)
	want := `{"errors":[{"field":"/all/0/eq","code":"duplicate_key","detail":"the member \"eq\" is given twice"},` +
		`{"field":"/all/1","code":"missing_operator","detail":"a condition has one of eq, ne, lt, lte, gt, gte, in, not_in, has, lacks, intersects, subset, superset, all, any or not"}]}`
	if string(b) != want {
		t.Errorf("\n got %s\nwant %s", b, want)
	}
	var back struct{ Errors []map[string]string }
	if json.Unmarshal(b, &back) != nil || len(back.Errors) != 2 {
		t.Errorf("not JSON: %s", b)
	}
}

// A document with a pointer-hostile name: the pointer is escaped and cut.
func TestPointerEscapeAndCut(t *testing.T) {
	t.Parallel()
	_, err := ParseNode([]byte(`{"a/b~c":1,"field":"a","eq":1}`))
	if got := faultsOf(err); !slices.Equal(got, []pc{{"/a~1b~0c", FaultUnknownKey}}) {
		t.Errorf("escape: %v", got)
	}
	long := strings.Repeat("é", 1000)
	_, err = ParseNode([]byte(`{"` + long + `":1,"field":"a","eq":1}`))
	f := err.(*Error).Faults[0]
	if len(f.Field) > maxTokenLen+1 || !strings.HasPrefix(f.Field, "/é") || strings.ContainsRune(f.Field, '�') {
		t.Errorf("a long name is cut at a character: %d bytes", len(f.Field))
	}
}

// Hostile documents are refused fast and with bounded work.
func TestHostileDocuments(t *testing.T) {
	t.Parallel()
	big := `{"field":"a","eq":"` + strings.Repeat("x", MaxBytes) + `"}`
	if got := faultsOf(parseErr(big)); !slices.Equal(got, []pc{{"", FaultTooLarge}}) {
		t.Errorf("a document over MaxBytes: %v", got)
	}
	longString := `{"field":"a","eq":"` + strings.Repeat("x", MaxStringLen+1) + `"}`
	if got := faultsOf(parseErr(longString)); !slices.Equal(got, []pc{{"/eq", FaultTooLarge}}) {
		t.Errorf("a long string: %v", got)
	}
	longNumber := `{"field":"a","eq":` + strings.Repeat("9", MaxNumberLen+1) + `}`
	if got := faultsOf(parseErr(longNumber)); !slices.Equal(got, []pc{{"/eq", FaultTooLarge}}) {
		t.Errorf("a long number: %v", got)
	}
	raw := strings.Repeat("[", 100000)
	if got := faultsOf(parseErr(raw)); len(got) != 1 || got[0].code != FaultTooDeep {
		t.Errorf("deep raw nesting: %v", got)
	}
	members := `{` + strings.Repeat(`"k":1,`, 50000) + `"field":"a","eq":1}`
	got := faultsOf(parseErr(members))
	if len(got) > MaxFaults || len(got) == 0 {
		t.Errorf("a repeated member: %d faults", len(got))
	}
	// a list holds MaxIn conditions at most, so the nodes past the bound are in two of them
	half := `{"all":[` + strings.Repeat(`{"field":"a","eq":1},`, model.MaxIn-1) + `{"field":"a","eq":1}]}`
	if got := faultsOf(parseErr(`{"all":[` + half + `,` + half + `]}`)); !hasCode(got, FaultTooManyNodes) {
		t.Errorf("too many nodes: %v", got)
	}
	arr := `{"field":"a","in":[` + strings.Repeat(`1,`, 100000) + `1]}`
	if got := faultsOf(parseErr(arr)); !hasCode(got, FaultListTooLong) {
		t.Errorf("a huge list: %v", got)
	}
	// every fault list is capped
	many2 := `{"all":[` + strings.Repeat(`{"x":1},`, 60) + `{"x":1}]}`
	if got := faultsOf(parseErr(many2)); len(got) > MaxFaults {
		t.Errorf("faults not capped: %d", len(got))
	}
}

func parseErr(s string) error { _, err := ParseNode([]byte(s)); return err }

func hasCode(got []pc, code string) bool {
	for _, p := range got {
		if p.code == code {
			return true
		}
	}
	return false
}

//testhygiene:serial testing.AllocsPerRun panics while a parallel test runs
func TestHostileAllocationIsBounded(t *testing.T) {
	docs := []string{
		strings.Repeat("[", MaxBytes),
		`{` + strings.Repeat(`"k":1,`, 40000) + `}`,
		`{"field":"a","in":[` + strings.Repeat(`1,`, 120000) + `1]}`,
		`{"all":[` + strings.Repeat(`{"x":{"y":[]}},`, 15000) + `{}]}`,
	}
	for _, d := range docs {
		if len(d) > MaxBytes {
			d = d[:MaxBytes]
		}
		allocs := testing.AllocsPerRun(1, func() { _, _ = ParseNode([]byte(d)) })
		if allocs > 5000 {
			t.Errorf("%d allocations for a %d-byte hostile document", int(allocs), len(d))
		}
	}
}

func TestDuration(t *testing.T) {
	t.Parallel()
	ok := map[string]time.Duration{"72h": 72 * time.Hour, "-72h": -72 * time.Hour, "+15m": 15 * time.Minute, "1h30m": 90 * time.Minute, "90s": 90 * time.Second, "0s": 0}
	for s, want := range ok {
		d, code, _ := ParseDuration(s)
		if code != "" || d != want {
			t.Errorf("%q: %v %q", s, d, code)
		}
		if back, code, _ := ParseDuration(FormatDuration(d)); code != "" || back != d {
			t.Errorf("%q: format %q does not parse back", s, FormatDuration(d))
		}
	}
	for _, s := range []string{"", "-", "h", "1", "1x", "1H", "1.5h", "1 h", "--1h", "1h-1m", "100000000000h"} {
		if _, code, _ := ParseDuration(s); code != FaultBadDuration {
			t.Errorf("%q: code %q", s, code)
		}
	}
	for _, s := range []string{"1d", "2w", "1y", "1mo", "3M"[:0] + "1mo"} {
		if _, code, _ := ParseDuration(s); code != FaultCalendarUnit {
			t.Errorf("%q: code %q", s, code)
		}
	}
}

// A condition that nests too deep is told how to be written flatter.
func TestAConditionTooDeepSaysHowToWriteItFlatter(t *testing.T) {
	t.Parallel()
	_, err := ParseNode([]byte(strings.Repeat(`{"not":`, 5) + `{"field":"a","eq":1}` + strings.Repeat(`}`, 5)))
	var ce *Error
	if !errors.As(err, &ce) || ce.Faults[0].Code != FaultTooDeep || !strings.Contains(ce.Faults[0].Detail, "4") || !strings.Contains(ce.Faults[0].Detail, "opposites") {
		t.Errorf("%v", err)
	}
}
