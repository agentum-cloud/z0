// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"testing"
)

// 18.54 T8 (ValueOut tax_story), on the store: gross is the sum of the refunds between lo and hi, and a row above 10,000 gives
// (gross - 10000) * 0.2 + 1500. Lines of 8,000 and 12,000 give 3,500; a line of 5,000 gives row low's 0; with no line in the range the sum
// is 0 (Cond3 empty_sum_zero, other_lines_story), row low's 0 again; with no lo every line's where is unknown, so the sum cannot be computed
// and the table is undetermined at row high, never the default. A sum over a resource with no record at all (refund_approval) is 0 too
// (empty_sum_story), and a min of it cannot be computed.
// T15 (ValueBounds.work_cost_le): a table at the save's bound, 8 rows whose when and output each read a count, sends at most 32 statements that
// read the refunds, the winner's output one of them; an output that reads the count twice asks it once.
// Law: ValueOut.first_out_spec
func TestAValueTableComputesItsOutputTermsOnTheStore(t *testing.T) {
	t.Parallel()
	tr := &statements{table: "refunds"}
	a := newJudgedOn(t, traced(tr), verify)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	var d string
	a.opened(func() {
		d = a.decision("tax", "")
		for _, amount := range []string{"5000", "8000", "12000"} {
			a.want(201, "POST", "/refunds", `{"amount":`+amount+`}`)
		}
	})
	a.put(d, "tax", `{"hit":"FIRST","inputs":[{"name":"lo","type":"int"},{"name":"hi","type":"int"},`+
		`{"name":"gross","value":{"sum":{"resource":"refund","field":"amount","where":{"all":[{"field":"amount","gte":{"ref":"$input.lo"}},{"field":"amount","lte":{"ref":"$input.hi"}}]}}}}],`+
		`"outputs":[{"name":"tax","type":"decimal"}],"default":{"tax":-1},"rows":[`+
		`{"key":"high","when":{"field":"$input.gross","gt":10000},"then":{"tax":{"+":[{"*":[{"-":[{"ref":"$input.gross"},10000]},0.2]},1500]}}},`+
		`{"key":"low","then":{"tax":0}}]}`)
	for _, c := range []struct {
		lo, hi, status int
		row            string
		tax            any
	}{
		{6000, 20000, 200, "high", float64(3500)},
		{1, 5000, 200, "low", float64(0)},
		{100000, 200000, 200, "low", float64(0)},
	} {
		status, m := a.evaluated("ann", d, fmt.Sprintf(`{"inputs":{"lo":%d,"hi":%d}}`, c.lo, c.hi))
		out, _ := m["outputs"].(map[string]any)
		if status != c.status || m["row"] != c.row || out["tax"] != c.tax {
			t.Errorf("lines from %d to %d: %d %v, want %d at %s with %v", c.lo, c.hi, status, m, c.status, c.row, c.tax)
		}
	}
	if status, m := a.evaluated("ann", d, `{"inputs":{"hi":20000}}`); status != 422 || m["row"] != "high" {
		t.Errorf("lines with no lo: %d %v, want 422 at high", status, m)
	}
	for agg, want := range map[string]int{"sum": 200, "min": 422} {
		a.put(d, "empty", `{"hit":"FIRST","inputs":[{"name":"g","value":{"`+agg+`":{"resource":"refund_approval","field":"refund_version",`+
			`"where":{"field":"refund_version","gte":0}}}}],"outputs":[{"name":"n","type":"int"}],"rows":[{"key":"g","then":{"n":{"ref":"$input.g"}}}]}`)
		status, m := a.evaluated("ann", d, `{"inputs":{}}`)
		if out, _ := m["outputs"].(map[string]any); status != want || want == 200 && out["n"] != float64(0) {
			t.Errorf("the %s of no refund_approval: %d %v, want %d", agg, status, m, want)
		}
	}
	count := `,{"name":"c","value":{"count":{"resource":"refund","where":{"field":"amount","gt":0}}}}`
	read := func(key, when, out string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"n":` + out + `}}`
	}
	twice := `{"*":[{"ref":"$input.c"},2]}`
	var rows []string
	for i := range 7 {
		rows = append(rows, read(fmt.Sprintf("r%d", i), `{"field":"$input.c","lt":0}`, twice))
	}
	rows = append(rows, read("win", `{"field":"$input.c","gte":0}`, twice))
	ask := func(table string) (int, map[string]any, int32) {
		t.Helper()
		a.put(d, "bounds", table)
		tr.n.Store(0)
		tr.on.Store(true)
		status, m := a.evaluated("ann", d, `{"inputs":{"p":1,"a":1,"b":1}}`)
		tr.on.Store(false)
		return status, m, tr.n.Load()
	}
	n := func(m map[string]any) any { out, _ := m["outputs"].(map[string]any); return out["n"] }
	if status, m, sent := ask(valueTable(count, rows)); status != 200 || m["row"] != "win" || n(m) != float64(6) || sent == 0 || sent > 32 {
		t.Errorf("8 rows of a count and its output (T15): %d %v, %d statements read the refunds, want 1 to 32", status, m, sent)
	}
	if status, m, sent := ask(valueTable(count, []string{`{"key":"sum","then":{"n":{"+":[{"ref":"$input.c"},{"ref":"$input.c"}]}}}`})); status != 200 || n(m) != float64(6) || sent != 1 {
		t.Errorf("an output that reads one count twice: %d %v, %d statements read the refunds, want 1", status, m, sent)
	}
}
