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

// outputDoc is a FIRST value table of the inputs, outputs and rows given, with a default.
func outputDoc(inputs, outputs, deflt string, rows ...string) []byte {
	return []byte(`{"hit":"FIRST","inputs":[` + inputs + `],"outputs":[` + outputs + `],"default":` + deflt + `,"rows":[` + strings.Join(rows, ",") + `]}`)
}

// At the save: a row's output is a literal of its type or a term of the table's inputs whose kind fits it; an int takes a whole
// term (T10b: no division, no fraction), an output with values a literal of them (T11b, and T11 under PRIORITY), and a term reads the inputs
// alone (no fact, no date). The default stays literals.
func TestAnOutputTermIsCheckedAtTheSave(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{meter})
	ins := `{"name":"a","type":"int"},{"name":"d","type":"decimal"},{"name":"s","type":"string"},{"name":"c","value":{"count":{"resource":"meter"}}},` +
		`{"name":"h","value":{"/":[{"ref":"$input.a"},2]}},{"name":"z","value":null}`
	outs := `{"name":"n","type":"int"},{"name":"x","type":"decimal"},{"name":"t","type":"string"},{"name":"b","type":"bool"},{"name":"v","values":["lo","hi"]}`
	then := func(n, x, s string) string {
		return `{"key":"r","then":{"n":` + n + `,"x":` + x + `,"t":` + s + `,"b":true,"v":"lo"}}`
	}
	deflt := `{"n":0,"x":0,"t":"","b":false,"v":"lo"}`
	for name, c := range map[string]struct{ row, fault, at string }{
		"whole terms":                 {then(`{"*":[{"ref":"$input.a"},{"ref":"$input.c"}]}`, `{"/":[{"ref":"$input.d"},3]}`, `{"concat":[{"ref":"$input.s"},"x"]}`), "", ""},
		"a NULL term":                 {then(`{"+":[{"ref":"$input.a"},null]}`, `0`, `""`), "", ""},
		"an int into a decimal":       {then(`0`, `{"ref":"$input.a"}`, `""`), "", ""},
		"a NULL input into each":      {then(`{"ref":"$input.z"}`, `{"ref":"$input.z"}`, `{"ref":"$input.z"}`), "", ""},
		"a decimal times 2 to an int": {then(`{"*":[{"ref":"$input.d"},2]}`, `0`, `""`), condition.FaultWrongType, "/rows/0/then/n"},
		"a function into an int":      {then(`{"abs":[{"ref":"$input.d"}]}`, `0`, `""`), condition.FaultWrongType, "/rows/0/then/n"},
		"a text literal into an int":  {then(`"x"`, `0`, `""`), FaultBadValue, "/rows/0/then/n"},
		"a division into an int":      {then(`{"/":[{"ref":"$input.a"},2]}`, `0`, `""`), condition.FaultWrongType, "/rows/0/then/n"},
		"a fraction into an int":      {then(`{"*":[{"ref":"$input.a"},1.5]}`, `0`, `""`), condition.FaultWrongType, "/rows/0/then/n"},
		"a decimal input into an int": {then(`{"ref":"$input.d"}`, `0`, `""`), condition.FaultWrongType, "/rows/0/then/n"},
		"a halved input into an int":  {then(`{"ref":"$input.h"}`, `0`, `""`), condition.FaultWrongType, "/rows/0/then/n"},
		"a number into a string":      {then(`0`, `0`, `{"ref":"$input.a"}`), condition.FaultWrongType, "/rows/0/then/t"},
		"a text into a decimal":       {then(`0`, `{"ref":"$input.s"}`, `""`), condition.FaultWrongType, "/rows/0/then/x"},
		"a term into values (T11b)":   {`{"key":"r","then":{"n":0,"x":0,"t":"","b":true,"v":{"concat":["l","o"]}}}`, condition.FaultWrongType, "/rows/0/then/v"},
		"a fact":                      {then(`0`, `0`, `{"ref":"$request.action"}`), FaultKindMismatch, "/rows/0/then/t"},
		"a date":                      {then(`0`, `0`, `{"date":[{"now":"0s"},"UTC"]}`), FaultKindMismatch, "/rows/0/then/t"},
		"an input that is none":       {then(`{"ref":"$input.nope"}`, `0`, `""`), condition.FaultUnknownPath, "/rows/0/then/n/ref"},
		"a read in the term":          {then(`{"count":{"resource":"meter"}}`, `0`, `""`), condition.FaultNotScalar, "/rows/0/then/n/count"},
	} {
		_, err := CheckDecisionTable(cat, "", outputDoc(ins, outs, deflt, c.row))
		if c.fault == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		var ce *condition.Error
		if !errors.As(err, &ce) || ce.Faults[0].Code != c.fault || ce.Faults[0].Field != c.at {
			t.Errorf("%s: %v, want %s at %s", name, err, c.fault, c.at)
		}
		if name == "a read in the term" && (ce == nil || !strings.Contains(ce.Faults[0].Detail, "an aggregate")) { // the parse's own fault
			t.Errorf("%s: %v, want the parse's fault", name, err)
		}
	}
	if _, err := CheckDecisionTable(cat, "", outputDoc(ins, outs, `{"n":{"ref":"$input.a"},"x":0,"t":"","b":false,"v":"lo"}`, then(`1`, `1`, `""`))); err == nil {
		t.Error("a term in the default saves")
	}
	prio := `{"hit":"PRIORITY","outputs":[{"name":"v","values":["lo","hi"]}],"rows":[{"key":"r","then":{"v":{"concat":["l","o"]}}}]}`
	if f, ok := faultOf(func() error { _, err := CheckDecisionTable(cat, "", []byte(prio)); return err }()); !ok || f.Code != condition.FaultWrongType || f.Field != "/rows/0/then/v" {
		t.Errorf("a term ranked by PRIORITY (T11): %+v %v", f, ok)
	}
}

// Each output term of each row counts with the row's when, its computed inputs inlined (a caller input a name), its distinct
// reads; the rows are summed. T12: a literal when whose output reads a computed input holding 17 reads is refused at /rows, 16 save; T13: 17 rows
// whose output reads a count are refused; T14: the tax table counts 2 reads.
// Law: ValueBounds.output_escapes_count
// Law: ValueBounds.tax_output_saves
func TestAnOutputTermCountsItsReads(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{meter})
	chain := func(k int) string { // s<k> is the sum of k counts that differ by their where
		ins := `{"name":"p","type":"int"},{"name":"c1","value":{"count":{"resource":"meter","where":{"field":"amount","gt":1}}}},{"name":"s1","value":{"ref":"$input.c1"}}`
		for i := 2; i <= k; i++ {
			ins += fmt.Sprintf(`,{"name":"c%d","value":{"count":{"resource":"meter","where":{"field":"amount","gt":%d}}}}`, i, i) +
				fmt.Sprintf(`,{"name":"s%d","value":{"+":[{"ref":"$input.s%d"},{"ref":"$input.c%d"}]}}`, i, i-1, i)
		}
		return ins + fmt.Sprintf(`,{"name":"n","value":{"ref":"$input.s%d"}}`, k)
	}
	row := `{"key":"r","when":{"field":"$input.p","gt":0},"then":{"o":{"*":[{"ref":"$input.n"},2]}}}`
	refused := func(err error, text string) bool {
		f, ok := faultOf(err)
		return ok && f.Field == "/rows" && f.Code == FaultTooMany && strings.Contains(f.Detail, text) && strings.Contains(f.Detail, "an input the caller gives")
	}
	tb, err := CheckDecisionTable(cat, "", outputDoc(chain(16), `{"name":"o","type":"int"}`, `{"o":0}`, row))
	if err != nil {
		t.Fatalf("16 reads behind an output: %v", err)
	}
	if reads, _ := valueReads(tb); reads != 16 {
		t.Errorf("16 reads behind an output counted %d", reads)
	}
	if _, err := CheckDecisionTable(cat, "", outputDoc(chain(17), `{"name":"o","type":"int"}`, `{"o":0}`, row)); !refused(err, "17 times") {
		t.Errorf("17 reads behind an output (T12): %v", err)
	}
	counted := `{"name":"n","value":{"count":{"resource":"meter"}}}`
	rows := func(k int) []string {
		var out []string
		for i := range k {
			out = append(out, fmt.Sprintf(`{"key":"r%d","then":{"o":{"*":[{"ref":"$input.n"},2]}}}`, i))
		}
		return out
	}
	if _, err := CheckDecisionTable(cat, "", outputDoc(counted, `{"name":"o","type":"int"}`, `{"o":0}`, rows(16)...)); err != nil {
		t.Errorf("16 rows whose output reads a count: %v", err)
	}
	if _, err := CheckDecisionTable(cat, "", outputDoc(counted, `{"name":"o","type":"int"}`, `{"o":0}`, rows(17)...)); !refused(err, "17 times") {
		t.Errorf("17 rows whose output reads a count (T13): %v", err)
	}
	tax, err := CheckDecisionTable(cat, "", taxDoc())
	if err != nil {
		t.Fatal(err)
	}
	if reads, _ := valueReads(tax); reads != 2 {
		t.Errorf("the tax table counts %d reads, want 2 (T14)", reads)
	}
}

// taxDoc is a tax table: gross is the sum of the meters' amounts, and above 10,000 the tax is (gross - 10000) * 0.2 + 1500.
func taxDoc() []byte {
	return outputDoc(`{"name":"gross","value":{"sum":{"resource":"meter","field":"amount"}}}`, `{"name":"tax","type":"decimal"}`, `{"tax":-1}`,
		`{"key":"high","when":{"field":"$input.gross","gt":10000},"then":{"tax":{"+":[{"*":[{"-":[{"ref":"$input.gross"},10000]},0.2]},1500]}}}`,
		`{"key":"low","then":{"tax":0}}`)
}

// mustOut is the outputs of an answer, none for a refusal.
func mustOut(got map[string]any) map[string]any {
	out, _ := got["outputs"].(map[string]any)
	return out
}

// computes is a Reader of one value table in force whose engine computes an output term as told, and says what it was asked.
type computes struct {
	inForceReads
	v     any
	ok    bool
	err   error
	asked *[]string
}

func (c computes) Compute(anchor string, e *model.Expr) (any, bool, error) {
	*c.asked = append(*c.asked, anchor+" "+string(e.Op))
	return c.v, c.ok, c.err
}

// valueInForce is a Reader whose decision d1 has the table doc in force.
func valueInForce(t *testing.T, doc []byte) inForceReads {
	return inForceReads{versions: map[string]map[string]any{
		"d1": {"id": "d1", "name": "prices", "resource": "", "active_version_id": "v1"},
		"v1": {"id": "v1", "decision_id": "d1", "table": storedForm(t, doc)},
	}}
}

// At run time (ValueOut): FIRST computes the winner's output terms once it is chosen. T9 (per_head_story): 300 over 3 heads gives
// 100 and 300; over 0 heads it is 422 with row 1's key, never the default and never row 2. T10 (D4, L-b): a computed input that is NULL (a null
// value: the NULL a caller's input never is) makes the term NULL, and the table undetermined. A term that reads records is computed by the
// engine's Reader on the anchor of the rows (decision_version), once; it is undetermined when the engine cannot compute it, and its error is
// the evaluate's; a Reader that computes nothing is an error, never the default.
// Law: ValueOut.uncomputable_output_refuses
// Law: ValueOut.null_output_refuses
func TestAnOutputTermIsComputedOnceItWins(t *testing.T) {
	t.Parallel()
	j := New([]model.Resource{meter}, nil, Options{})
	ask := func(rd model.Reader, inputs map[string]any) (int, map[string]any, error) {
		return j.Evaluate(context.Background(), rd, model.Request{Actor: "ann", At: time.Now()}, "d1", EvaluateBody{Inputs: inputs})
	}
	perHead := outputDoc(`{"name":"amount","type":"int"},{"name":"heads","type":"int"},{"name":"d","value":null}`,
		`{"name":"per","type":"decimal"},{"name":"total","type":"int"}`, `{"per":0,"total":0}`,
		`{"key":"r1","when":{"field":"$input.heads","gte":0},"then":{"per":{"/":[{"ref":"$input.amount"},{"ref":"$input.heads"}]},"total":{"ref":"$input.amount"}}}`,
		`{"key":"r2","then":{"per":0,"total":0}}`)
	rd := valueInForce(t, perHead)
	status, got, err := ask(rd, map[string]any{"amount": json.Number("300"), "heads": json.Number("3")})
	if out, _ := got["outputs"].(map[string]any); err != nil || status != 200 || got["row"] != "r1" || out["per"] != json.Number("100") || out["total"] != json.Number("300") {
		t.Errorf("300 over 3 heads: %d %v %v", status, got, err)
	}
	status, got, err = ask(rd, map[string]any{"amount": json.Number("300"), "heads": json.Number("0")})
	if err != nil || status != 422 || got["code"] != model.CodeUndetermined || got["row"] != "r1" {
		t.Errorf("300 over 0 heads (T9): %d %v %v, want undetermined at r1", status, got, err)
	}
	nullOut := outputDoc(`{"name":"d","value":null}`, `{"name":"x","type":"decimal"}`, `{"x":5}`, `{"key":"r1","then":{"x":{"-":[300,{"ref":"$input.d"}]}}}`)
	if status, got, err := ask(valueInForce(t, nullOut), nil); err != nil || status != 422 || got["row"] != "r1" {
		t.Errorf("a NULL output (T10): %d %v %v, want undetermined at r1, never the default 5", status, got, err)
	}
	// a term over a count: the engine's Reader computes it
	counts := outputDoc(`{"name":"c","value":{"count":{"resource":"meter"}}}`, `{"name":"n","type":"int"}`, `{"n":-1}`, `{"key":"r1","then":{"n":{"*":[{"ref":"$input.c"},2]}}}`)
	var asked []string
	for _, c := range []struct {
		v      any
		ok     bool
		err    error
		status int
		n      any
	}{
		{"40", true, nil, 200, json.Number("40")},
		{nil, false, nil, 422, nil},
		{"40", false, nil, 422, nil},
		{nil, true, nil, 422, nil},
	} {
		asked = nil
		status, got, err := ask(computes{valueInForce(t, counts), c.v, c.ok, c.err, &asked}, nil)
		out, _ := got["outputs"].(map[string]any)
		if err != nil || status != c.status || out["n"] != c.n || len(asked) != 1 || asked[0] != "decision_version *" {
			t.Errorf("computed %v %v: %d %v %v, asked %v", c.v, c.ok, status, got, err, asked)
		}
	}
	broke := errors.New("the database")
	if _, _, err := ask(computes{valueInForce(t, counts), nil, false, broke, &asked}, nil); !errors.Is(err, broke) {
		t.Errorf("the engine's error: %v", err)
	}
	if _, _, err := ask(valueInForce(t, counts), nil); err == nil {
		t.Error("a term that reads records is answered with no Reader that computes it")
	}
	// outputs itself: an error is never a computed answer, whatever raised it (the bind, the Reader, a Reader that computes nothing)
	term := func(doc string) condition.Value {
		v, err := condition.ParseValue([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for name, e := range map[string]*Evaluator{
		"a fault of the bind": {res: model.Resource{Name: "value table"}, req: model.Request{At: time.Now()},
			computed: []condition.Input{{Name: "s", Value: condition.Value{Kind: condition.Literal, Text: "x", Str: true}}},
			t:        DecisionTable{Outputs: []output{{Name: "n", Type: "int"}}, Values: []map[string]any{{"n": term(`{"*":[{"ref":"$input.s"},2]}`)}}}},
		"no Reader that computes": {res: model.Resource{Name: "value table"}, req: model.Request{At: time.Now()}, anchor: "decision_version", rd: inForceReads{},
			computed: []condition.Input{{Name: "c", Value: condition.Value{Kind: condition.Aggregate, Fn: "count", Resource: "meter"}}}, cat: AppOf([]model.Resource{meter}),
			t: DecisionTable{Outputs: []output{{Name: "n", Type: "int"}}, Values: []map[string]any{{"n": term(`{"*":[{"ref":"$input.c"},2]}`)}}}},
		"the Reader's error": {res: model.Resource{Name: "value table"}, req: model.Request{At: time.Now()}, anchor: "decision_version", rd: computes{err: broke, asked: &asked},
			computed: []condition.Input{{Name: "c", Value: condition.Value{Kind: condition.Aggregate, Fn: "count", Resource: "meter"}}}, cat: AppOf([]model.Resource{meter}),
			t: DecisionTable{Outputs: []output{{Name: "n", Type: "int"}}, Values: []map[string]any{{"n": term(`{"*":[{"ref":"$input.c"},2]}`)}}}},
	} {
		if out, computed, err := e.outputs(0); err == nil || computed || out != nil {
			t.Errorf("%s: %v %v %v, want the error and no answer", name, out, computed, err)
		}
	}
}

// The reference $request.handler is bound under handler_ref, which no document names: a row that names it is refused at save as no field of the
// request.
func TestHandlerRefIsNoName(t *testing.T) {
	t.Parallel()
	doc := outputDoc(`{"name":"p","type":"int"}`, `{"name":"n","type":"int"}`, `{"n":0}`, `{"key":"r","when":{"field":"$request.handler_ref","eq":"x"},"then":{"n":1}}`)
	if f, ok := faultOf(func() error { _, err := CheckDecisionTable(AppOf([]model.Resource{meter}), "", doc); return err }()); !ok || f.Code != condition.FaultUnknownPath || f.Field != "/rows/0/when/field" {
		t.Errorf("a row that names handler_ref: %+v %v, want refused", f, ok)
	}
}

// T16: a caller input of type time (RFC 3339, at the microsecond stored), date (2006-01-02) or id (a UUID) answers 200 with a good
// value, compared as its kind, and 400 "inputs/x: a time is required" with a bad one; an id takes eq and in only, so one under lt is refused at
// save.
func TestTimeDateAndIdInputs(t *testing.T) {
	t.Parallel()
	j := New([]model.Resource{meter}, nil, Options{})
	cat := j.App()
	doc := outputDoc(`{"name":"x","type":"time"},{"name":"d","type":"date"},{"name":"who","type":"id"},{"name":"s","type":"string"}`,
		`{"name":"n","type":"int"},{"name":"l","type":"string"}`, `{"n":0,"l":""}`,
		`{"key":"late","when":{"all":[{"field":"$input.x","gt":"2026-12-19T10:00:00Z"},{"field":"$input.d","lt":"2027-01-01"},`+
			`{"field":"$input.who","eq":"7c9e6679-7425-40de-944b-e07fc1f90ae7"}]},"then":{"n":1,"l":{"concat":[{"ref":"$input.s"},"!"]}}}`)
	if _, err := CheckDecisionTable(cat, "", doc); err != nil {
		t.Fatal(err)
	}
	rd := valueInForce(t, doc)
	good := map[string]any{"x": "2026-12-19T17:00:00.0000019+07:00", "d": "2026-12-31", "who": "7C9E6679-7425-40DE-944B-E07FC1F90AE7", "s": "hi"}
	ask := func(name string, v any) (int, map[string]any) {
		in := map[string]any{}
		for k, x := range good {
			in[k] = x
		}
		if name != "" {
			in[name] = v
		}
		status, got, err := j.Evaluate(context.Background(), rd, model.Request{Actor: "ann", At: time.Now()}, "d1", EvaluateBody{Inputs: in})
		if err != nil {
			t.Fatal(err)
		}
		return status, got
	}
	if status, got := ask("", nil); status != 200 || got["row"] != "late" || mustOut(got)["l"] != "hi!" {
		t.Errorf("good values: %d %v", status, got)
	}
	if status, got := ask("x", "2026-12-19T10:00:00Z"); status != 200 || got["row"] != "default" {
		t.Errorf("an instant not after: %d %v", status, got)
	}
	for name, bad := range map[string]any{"x": "tomorrow", "d": "2026-12-31T00:00:00Z", "who": "ann"} {
		want := map[string]string{"x": "inputs/x: a time is required", "d": "inputs/d: a date is required", "who": "inputs/who: an id is required"}[name]
		if status, got := ask(name, bad); status != 400 || got["detail"] != want {
			t.Errorf("%s = %v: %d %v, want 400 %q", name, bad, status, got, want)
		}
	}
	// with version_id (nothing read: every input is given), a caller input of another form, or none, is 400 too ("an id")
	for name, c := range map[string]struct {
		in   map[string]any
		want string
	}{
		"good":    {good, ""},
		"an id":   {map[string]any{"x": good["x"], "d": good["d"], "who": "ann", "s": "hi"}, "inputs/who: an id is required"},
		"no date": {map[string]any{"x": good["x"], "who": good["who"], "s": "hi"}, "inputs/d: a date is required"},
	} {
		status, got, err := j.Evaluate(context.Background(), rd, model.Request{Actor: "ann", At: time.Now()}, "d1", EvaluateBody{VersionID: "v1", Inputs: c.in})
		if err != nil || c.want == "" && (status != 200 || got["row"] != "late") || c.want != "" && (status != 400 || got["detail"] != c.want) {
			t.Errorf("version_id, %s: %d %v %v, want %q", name, status, got, err, c.want)
		}
	}
	lt := outputDoc(`{"name":"who","type":"id"}`, `{"name":"n","type":"int"}`, `{"n":0}`, `{"key":"r","when":{"field":"$input.who","lt":"x"},"then":{"n":1}}`)
	if f, ok := faultOf(func() error { _, err := CheckDecisionTable(cat, "", lt); return err }()); !ok || f.Code != condition.FaultKindMismatch || f.Field != "/rows/0/when/lt" {
		t.Errorf("an id under lt: %+v %v, want refused at the comparison", f, ok)
	}
}
