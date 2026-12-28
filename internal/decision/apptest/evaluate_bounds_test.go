// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// statements counts, while on, the statements a pool sends whose SQL names table: the Reader.List calls of evaluate and the Members
// queries of their uncorrelated list reads alike.
type statements struct {
	table string
	on    atomic.Bool
	n     atomic.Int32
}

func (s *statements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if s.on.Load() && strings.Contains(d.SQL, s.table) {
		s.n.Add(1)
	}
	return ctx
}

func (*statements) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// traced is pgFor over a pool whose statements tr sees.
func traced(tr pgx.QueryTracer) func(testing.TB, []z0.Interface, ...z0.Option) z0.Option {
	return func(t testing.TB, schemas []z0.Interface, opts ...z0.Option) z0.Option {
		t.Helper()
		cat, err := catalogueOf(schemas, opts...)
		if err != nil {
			t.Fatal(err)
		}
		rs := slices.Collect(maps.Values(cat.Resources))
		slices.SortFunc(rs, func(a, b model.Resource) int { return strings.Compare(a.Name, b.Name) })
		cfg := testdb.NewDB(t, rs...).Config()
		cfg.ConnConfig.Tracer = tr
		pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return z0.WithPool(pool)
	}
}

// T5 and T1: evaluate judges every row of a value table, each as statements of its own. At the save's bound (16 rows that read, the store
// answering no to each) it sends at most 32 statements that read the refunds for a count (one List call and its Unless for each row) and at
// most 64 for a values read (each List call with its Members query); a table of 1,000 literal rows sends none, and answers.
// Law: ValueBounds.value_work_bounded
// Law: ValueBounds.sql_bounded
func TestEvaluateAValueTableReadsWithinItsSaveCount(t *testing.T) {
	t.Parallel()
	tr := &statements{table: "refunds"}
	a := newJudgedOn(t, traced(tr), verify)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	var d string
	a.opened(func() { d = a.decision("level", "") })
	ask := func(table, inputs string) (int, map[string]any, int32) {
		t.Helper()
		a.put(d, "bounds", table)
		for try := 1; ; try++ {
			tr.n.Store(0)
			tr.on.Store(true)
			status, m := a.evaluated("ann", d, `{"inputs":`+inputs+`}`)
			tr.on.Store(false)
			if status != 503 || m["code"] != "timeout" || try == 5 { // (a busy machine takes longer than the five seconds of a read: what is counted is the statements)
				return status, m, tr.n.Load()
			}
		}
	}
	counted := valueTable(`,{"name":"c","value":{"count":{"resource":"refund","where":{"field":"amount","gt":0}}}}`, repeat(16, `{"field":"$input.c","gt":0}`))
	if status, m, n := ask(counted, `{"p":1,"a":1,"b":1}`); status != 200 || m["row"] != "default" || n == 0 || n > 32 {
		t.Errorf("16 rows of a count: %d %v, %d statements read the refunds, want 1 to 32", status, m, n)
	}
	listed := valueTable(`,{"name":"v","value":{"values":{"resource":"refund","field":"amount","where":{"field":"amount","gt":0}}}}`, repeat(16, `{"field":"$input.p","in":{"ref":"$input.v"}}`))
	if status, m, n := ask(listed, `{"p":1,"a":1,"b":1}`); status != 200 || m["row"] != "default" || n == 0 || n > 64 {
		t.Errorf("16 rows of a values read: %d %v, %d statements read the refunds, want 1 to 64", status, m, n)
	}
	if status, m, n := ask(literalRows(1000), `{"n":999}`); status != 200 || m["row"] != "r999" || n != 0 {
		t.Errorf("1,000 literal rows: %d %v, %d statements read the refunds, want none", status, m, n)
	}
}

// What a save measures is what the store keeps. The engine writes every number of a JSON field as jsonb
// prints it, its exponent expanded, before the Hook of the version checks the table (engine.normalize), so the save measures the stored
// digits: 260 rows of 1e999, 9 KiB as written and 260 KiB stored, are refused at save; 1e1000 and 1e-16000 are no number the store holds;
// an output of 1e300 saves and evaluate answers it, never undetermined; and a table of decimals written in full, near condition.MaxBytes,
// saves, and evaluate answers each digit as written.
func TestTheSaveMeasuresTheNumbersAsStored(t *testing.T) {
	t.Parallel()
	a := newJudged(t)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	var d string
	a.opened(func() { d = a.decision("level", "") })
	draft := func(table string) (int, string) {
		status, text, _ := send(t, "ann", "POST", a.url+"/decision_versions", `{"decision_id":"`+d+`","reason":"m1","table":`+table+`}`)
		return status, text
	}
	value := func(rows []string) string {
		return `{"hit":"FIRST","inputs":[{"name":"i","type":"int"}],"outputs":[{"name":"n","type":"decimal"}],"rows":[` + strings.Join(rows, ",") + `]}`
	}
	for _, n := range []string{"1e1000", "1e-16000"} {
		if status, text := draft(value([]string{`{"key":"r","then":{"n":` + n + `}}`})); status != 400 || !strings.Contains(text, "at most 1000 digits once written out") {
			t.Errorf("a table with %s: %d %.300s, want no number of the store", n, status, text)
		}
	}
	grown := make([]string, 260)
	for i := range grown {
		grown[i] = fmt.Sprintf(`{"key":"r%d","then":{"n":1e999}}`, i)
	}
	if table := value(grown); len(table) > 16<<10 {
		t.Fatalf("the grown table has %d bytes as written", len(table))
	} else if status, text := draft(table); status == 201 || !strings.Contains(text, "a table is at most 262144 bytes") {
		t.Errorf("260 rows of 1e999: %d %.300s, want refused by the bytes stored", status, text)
	}
	ask := func(i int) (int, string) {
		status, text, _ := send(t, "ann", "POST", a.url+"/decisions/"+d+"/evaluate", fmt.Sprintf(`{"inputs":{"i":%d}}`, i))
		return status, text
	}
	a.put(d, "e300", value([]string{`{"key":"big","then":{"n":1e300}}`}))
	if status, text := ask(0); status != 200 || !strings.Contains(text, `"n":1`+strings.Repeat("0", 300)+`}`) || !strings.Contains(text, `"row":"big"`) {
		t.Errorf("evaluate of an output of 1e300: %d %.400s", status, text)
	}
	digits := strings.Repeat("7", 300) + ".5"
	rows := make([]string, 680)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"key":"r%d","when":{"field":"$input.i","eq":%d},"then":{"n":%s}}`, i, i, digits)
	}
	if table := value(rows); len(table) < condition.MaxBytes-16<<10 || len(table) > condition.MaxBytes {
		t.Fatalf("the table has %d bytes, want near %d", len(table), condition.MaxBytes)
	} else {
		a.put(d, "near", table)
	}
	if status, text := ask(679); status != 200 || !strings.Contains(text, `"n":`+digits) || !strings.Contains(text, `"row":"r679"`) {
		t.Errorf("evaluate of a table near the bytes: %d %.300s", status, text)
	}
}

// The bytes of a table are measured once, when it is saved. Evaluate does not measure the stored version again, so a table
// whose stored form Go encodes longer than condition.MaxBytes (it writes <, &, U+2028 and U+2029 in six bytes each; jsonb writes numbers its
// own way) is answered, never undetermined, while the save's measure of those bytes refuses them.
func TestEvaluateDoesNotMeasureAStoredTableAgain(t *testing.T) {
	t.Parallel()
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		t.Fatal(err)
	}
	j, err := judgeOf(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	escaped := strings.Repeat(`<& `, 40)
	rows := make([]string, 1000)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"key":"r%04d","when":{"field":"$input.n","eq":%d},"then":{"s":"%s"}}`, i, i, escaped)
	}
	doc := `{"hit":"FIRST","inputs":[{"name":"n","type":"int"}],"outputs":[{"name":"s","type":"string"}],"rows":[` + strings.Join(rows, ",") + `]}`
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.UseNumber()
	var table any
	if err := dec.Decode(&table); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(table)
	if err != nil || len(again) <= condition.MaxBytes {
		t.Fatalf("the stored table encodes to %d bytes (%v), want more than %d", len(again), err, condition.MaxBytes)
	}
	if _, err := decision.CheckDecisionTable(j.App(), "", again); err == nil || !strings.Contains(err.Error(), "at most 262144 bytes") {
		t.Fatalf("the save's measure of the bytes encoded again: %v, want refused", err)
	}
	rd := onlyTables{t, map[string]any{"id": "d1", "name": "prices", "resource": ""},
		map[string]any{"id": "v1", "decision_id": "d1", "status": "draft", "table": table}}
	status, got, err := j.Evaluate(context.Background(), rd, z0.Request{Actor: "ann", At: time.Now()}, "d1",
		decision.EvaluateBody{VersionID: "v1", Inputs: map[string]any{"n": json.Number("7")}})
	if err != nil || status != 200 || got["row"] != "r0007" {
		t.Errorf("a stored table that encodes past the bytes: %d %v %v", status, got, err)
	}
}
