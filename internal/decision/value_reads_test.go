// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// meter is the resource the reads of the value tables below count; folder has a self edge, which a path walks.
var (
	meter  = model.Resource{Name: "meter", Plural: "meters", Fields: []model.Field{{Name: "amount", Type: model.Int}, {Name: "owner", Type: model.String, Optional: true}}}
	folder = model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent_id", Type: model.Ref, Target: "folder", Optional: true}}}
)

// valueDoc is a value table with the caller inputs p, a and b (ints), then the inputs given, one int output n, a default and the rows given.
func valueDoc(inputs string, rows []string) []byte {
	return []byte(`{"hit":"FIRST","inputs":[{"name":"p","type":"int"},{"name":"a","type":"int"},{"name":"b","type":"int"}` + inputs + `],` +
		`"outputs":[{"name":"n","type":"int"}],"default":{"n":-1},"rows":[` + strings.Join(rows, ",") + `]}`)
}

// rowsOf is n rows whose when is when.
func rowsOf(n int, when string) []string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"key":"r%d","when":%s,"then":{"n":%d}}`, i, when, i)
	}
	return rows
}

// counted is an input name of a count of the meters whose where is where.
func counted(name, where string) string {
	return `,{"name":"` + name + `","value":{"count":{"resource":"meter","where":` + where + `}}}`
}

// faultOf is the one fault of err, a *condition.Error; ok is false for anything else.
func faultOf(err error) (condition.Fault, bool) {
	var ce *condition.Error
	if !errors.As(err, &ce) || len(ce.Faults) != 1 {
		return condition.Fault{}, false
	}
	return ce.Faults[0], true
}

// P29 Go-must 2, in the package of valueReads: each row counts its distinct reads with its computed inputs inlined, its caller inputs and
// facts kept as names, nested reads too, and the conditions of a row that reads, each copy; the rows are summed with no dedup across them,
// and a row with no when, or one that reads nothing, counts nothing.
// Law: ValueBounds.go_counters_undercount
// Law: ValueBounds.zero_literal_dedup_undercounts
// Law: ValueBounds.null_fact_dedup_undercounts
// Law: ValueBounds.nested_reads_count
// Law: ValueBounds.inputs_not_inlined_undercounts
func TestValueReadsCountsEachRowAsWritten(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{meter, folder})
	c := counted("c", `{"field":"amount","gt":0}`)
	for _, x := range []struct {
		name, inputs, when string
		rows, reads, nodes int
	}{
		{"one count in each of 16 rows (T2)", c, `{"field":"$input.c","gt":0}`, 16, 16, 32},
		{"two counts apart by a caller input (T3)", counted("ca", `{"field":"amount","gt":{"ref":"$input.a"}}`) + counted("cb", `{"field":"amount","gt":{"ref":"$input.b"}}`),
			`{"any":[{"field":"$input.ca","gt":0},{"field":"$input.cb","gt":0}]}`, 1, 2, 5},
		{"two counts apart by a fact (T3b)", counted("ca", `{"field":"owner","eq":{"ref":"$actor.id"}}`) + counted("cb", `{"field":"owner","eq":{"ref":"$request.kind"}}`),
			`{"any":[{"field":"$input.ca","gt":0},{"field":"$input.cb","gt":0}]}`, 1, 2, 5},
		{"a count that reads a count (T4b)", counted("n", `{"field":"amount","gt":0}`) + counted("m", `{"field":"amount","gt":{"ref":"$input.n"}}`),
			`{"field":"$input.m","gt":0}`, 1, 2, 3},
		{"one count written twice in a row", c, `{"all":[{"field":"$input.c","gt":0},{"field":"$input.c","lt":9}]}`, 1, 1, 5},
		{"a values read", `,{"name":"v","value":{"values":{"resource":"meter","field":"amount","where":{"field":"amount","gt":0}}}}`,
			`{"field":"$input.p","in":{"ref":"$input.v"}}`, 2, 2, 4},
		{"a literal row", c, `{"all":[{"field":"$input.p","gt":0},{"field":"$input.a","lt":9}]}`, 3, 0, 0},
		{"two counts apart by the operator of their where", counted("cg", `{"field":"amount","gt":0}`) + counted("cl", `{"field":"amount","lt":0}`),
			`{"any":[{"field":"$input.cg","gt":0},{"field":"$input.cl","gt":0}]}`, 1, 2, 5},
		{"a fact and a field named as inputs stay the fact and the field",
			counted("id", `{"field":"amount","gt":0}`) + counted("owner", `{"field":"amount","lt":0}`) + counted("ca", `{"field":"owner","eq":{"ref":"$actor.id"}}`),
			`{"any":[{"field":"$input.id","gt":0},{"field":"$input.owner","gt":0},{"field":"$input.ca","gt":0}]}`, 1, 3, 7},
		{"a path read", `,{"name":"up","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$actor.id"}}}}` +
			`,{"name":"n","value":{"count":{"resource":"folder","where":{"field":"id","in":{"ref":"$input.up"}}}}}`,
			`{"field":"$input.n","gt":0}`, 2, 4, 4},
	} {
		tb, err := CheckDecisionTable(cat, "", valueDoc(x.inputs, append(rowsOf(x.rows, x.when), `{"key":"always","then":{"n":0}}`)))
		if err != nil {
			t.Errorf("%s: %v", x.name, err)
			continue
		}
		if reads, nodes := valueReads(tb); reads != x.reads || nodes != x.nodes {
			t.Errorf("%s: %d reads in %d conditions, want %d in %d", x.name, reads, nodes, x.reads, x.nodes)
		}
	}
}

// P29 T2 and T6 at the save of a value table: past 16 reads, or 327 conditions in the rows that read, the table is refused at /rows; at the
// bound it saves.
// Law: ValueBounds.value_work_bounded
// Law: ValueBounds.nodes_clause_needed
func TestAValueTableIsRefusedPastItsReads(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{meter})
	c := counted("c", `{"field":"amount","gt":0}`)
	refused := func(err error, text string) bool {
		f, ok := faultOf(err)
		return ok && f.Field == "/rows" && f.Code == FaultTooMany && strings.Contains(f.Detail, text)
	}
	if _, err := CheckDecisionTable(cat, "", valueDoc(c, rowsOf(16, `{"field":"$input.c","gt":0}`))); err != nil {
		t.Errorf("16 reads: %v", err)
	}
	if _, err := CheckDecisionTable(cat, "", valueDoc(c, rowsOf(17, `{"field":"$input.c","gt":0}`))); !refused(err, "17 times in 34 conditions") {
		t.Errorf("17 reads: %v, want refused at /rows", err)
	}
	// c's where is an all of 63 atoms (64 conditions); a row of an all of 5 atoms on c (5 x 65) and k atoms on p has 1 + 325 + k
	var atoms []string
	for i := range 63 {
		atoms = append(atoms, fmt.Sprintf(`{"field":"amount","ne":%d}`, i))
	}
	wide := counted("c", `{"all":[`+strings.Join(atoms, ",")+`]}`)
	row := func(k int) []string {
		var as []string
		for i := range 5 {
			as = append(as, fmt.Sprintf(`{"field":"$input.c","ne":%d}`, i))
		}
		for i := range k {
			as = append(as, fmt.Sprintf(`{"field":"$input.p","ne":%d}`, i))
		}
		return rowsOf(1, `{"all":[`+strings.Join(as, ",")+`]}`)
	}
	if _, err := CheckDecisionTable(cat, "", valueDoc(wide, row(1))); err != nil {
		t.Errorf("one read, 327 conditions: %v", err)
	}
	if _, err := CheckDecisionTable(cat, "", valueDoc(wide, row(2))); !refused(err, "1 times in 328 conditions") {
		t.Errorf("one read, 328 conditions: %v, want refused at /rows", err)
	}
	// a table the other checks refuse is refused for that alone: its reads are not counted
	bad := append(rowsOf(17, `{"field":"$input.c","gt":0}`), `{"key":"bad","when":{"field":"nofield","eq":1},"then":{"n":0}}`)
	_, err := CheckDecisionTable(cat, "", valueDoc(c, bad))
	if f, ok := faultOf(err); !ok || f.Field == "/rows" {
		t.Errorf("17 reads and an unknown field: %+v %v, want the unknown field alone", f, ok)
	}
}

// The count of the conditions is capped far past model.MaxScopeNodes: a chain of 32 inputs that each read the one before twice writes out
// about 2^33 conditions, counted as 2^30, and no count wraps.
func TestValueReadsCapsTheConditions(t *testing.T) {
	t.Parallel()
	ins := []string{`{"name":"i0","value":{"count":{"resource":"meter","where":{"field":"amount","gt":0}}}}`}
	for k := 1; k < 32; k++ {
		prev := fmt.Sprintf(`{"ref":"$input.i%d"}`, k-1)
		ins = append(ins, fmt.Sprintf(`{"name":"i%d","value":{"count":{"resource":"meter","where":{"all":[{"field":"amount","gt":%s},{"field":"amount","lt":%s}]}}}}`, k, prev, prev))
	}
	tb := DecisionTable{Table: Table{Inputs: json.RawMessage("[" + strings.Join(ins, ",") + "]"), Rows: []Row{{When: json.RawMessage(`{"field":"$input.i31","gt":0}`)}}}}
	if reads, nodes := valueReads(tb); reads != 32 || nodes != 1<<30 {
		t.Errorf("a chain of 32: %d reads in %d conditions, want 32 in %d", reads, nodes, 1<<30)
	}
}

// storedForm is doc as the store gives a table back: decoded, its numbers kept as text.
func storedForm(t *testing.T, doc []byte) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(string(doc)))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// escaped is a JSON string of about 1,000 bytes of <, & and U+2028, which Go's encoder writes in six bytes each: 3,600 bytes encoded.
func escaped(i int) string { return fmt.Sprintf(`"%02d%s"`, i, strings.Repeat("<& ", 200)) }

// P29 Go-must 5, N1, in the package of the code: a stored table is not measured again. A value table whose stored form encodes past
// condition.MaxBytes is refused by the save's measure (CheckDecisionTable) and read by checkSavedTable, whose every other check still runs,
// and evaluate on it answers.
func TestAStoredValueTableIsNotMeasuredAgain(t *testing.T) {
	t.Parallel()
	rows := make([]string, 80)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"key":"r%02d","when":{"field":"$input.n","eq":%d},"then":{"s":%s}}`, i, i, escaped(i))
	}
	table := storedForm(t, []byte(`{"hit":"FIRST","inputs":[{"name":"n","type":"int"}],"outputs":[{"name":"s","type":"string"}],"rows":[`+strings.Join(rows, ",")+`]}`))
	again, err := json.Marshal(table)
	if err != nil || len(again) <= condition.MaxBytes {
		t.Fatalf("the stored table encodes to %d bytes (%v), want more than %d", len(again), err, condition.MaxBytes)
	}
	cat := AppOf([]model.Resource{meter})
	if _, err := CheckDecisionTable(cat, "", again); err == nil || !strings.Contains(err.Error(), "a table is at most") {
		t.Errorf("the save's measure: %v, want too long", err)
	}
	if _, err := checkSavedTable(cat, "", again); err != nil {
		t.Errorf("the stored table: %v, want it read", err)
	}
	if _, err := checkSavedTable(cat, "", []byte(strings.Replace(string(again), `"FIRST"`, `"LAST"`, 1))); err == nil {
		t.Errorf("a stored table of an unknown hit policy is read")
	}
	j := New([]model.Resource{meter}, nil, Options{})
	rd := inForceReads{versions: map[string]map[string]any{
		"d1": {"id": "d1", "name": "prices", "resource": ""},
		"v1": {"id": "v1", "decision_id": "d1", "table": table},
	}}
	status, got, err := j.Evaluate(context.Background(), rd, model.Request{Actor: "ann", At: time.Now()}, "d1",
		EvaluateBody{VersionID: "v1", Inputs: map[string]any{"n": json.Number("7")}})
	if err != nil || status != 200 || got["row"] != "r07" {
		t.Errorf("evaluate of the stored table: %d %v %v, want row r07", status, got, err)
	}
}

// M3 of 18.24: the judge does not measure the stored permission table in force again (compiled). A table whose strings hold many <, & and
// U+2028 characters, encoded past condition.MaxBytes, is not closed: its allow row admits a get.
func TestAStoredPermissionTableIsNotMeasuredAgain(t *testing.T) {
	t.Parallel()
	rows := []string{`{"key":"read","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}`}
	for r := range 2 { // each when encodes to 144 KiB, under the bound of one condition; the table to 288 KiB
		var vs []string
		for i := range 40 {
			vs = append(vs, escaped(i))
		}
		rows = append(rows, fmt.Sprintf(`{"key":"odd%d","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"title","in":[%s]}]},"then":{"effect":"deny"}}`, r, strings.Join(vs, ",")))
	}
	doc := []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}`)
	table := storedForm(t, doc)
	again, err := json.Marshal(table)
	if err != nil || len(doc) > condition.MaxBytes || len(again) <= condition.MaxBytes {
		t.Fatalf("the table has %d bytes as written and %d encoded (%v), want at most and more than %d", len(doc), len(again), err, condition.MaxBytes)
	}
	if _, err := CheckDecisionTable(AppOf([]model.Resource{warnItem}), "item", again); err == nil {
		t.Fatalf("the save's measure takes the stored form: the test shows nothing")
	}
	j := New([]model.Resource{warnItem}, nil, Options{})
	rd := inForceReads{d: map[string]map[string]any{"d": {"id": "d-id", "name": "items", "resource": "item", "active_version_id": "v1"}},
		versions: map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": table}}}
	if p := j.compiled("item", table); p == nil || p.Closed != "" {
		t.Fatalf("the plan of the stored table is closed: %+v", p)
	}
	d, err := j.Rules("item")(context.Background(), rd, model.Request{Resource: "item", Op: model.OpGet, Actor: "ann", At: time.Now()})
	if err != nil || !d.Allowed {
		t.Errorf("a get under the stored table: %+v %v, want allowed by its row", d, err)
	}
}
