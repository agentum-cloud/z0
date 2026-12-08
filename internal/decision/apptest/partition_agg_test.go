// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// An aggregate in a table counts only the rows of the partitions the asker is entitled to, whatever the table says: a currency is read when
// a number computed from the invoices holds, and the number is the asker's own view.

// aggWorld is firm A with two invoices (totals 10 and 11) and firm B with three (20, 5 and 6), a line of each firm, and a currency "cur".
type aggWorld struct {
	*ptWorld
	cur string
}

func aggEach(t *testing.T, f func(t *testing.T, w *aggWorld)) {
	t.Helper()
	ptEach(t, func(t *testing.T, w *ptWorld) {
		a := &aggWorld{ptWorld: w}
		w.create(w.lan, "/invoices", fmt.Sprintf(`{"total":11,"firm_id":%q}`, w.A))
		w.create(w.bea, "/invoices", fmt.Sprintf(`{"total":5,"firm_id":%q}`, w.B))
		w.create(w.bea, "/invoices", fmt.Sprintf(`{"total":6,"firm_id":%q}`, w.B))
		w.create(w.lan, "/lines", fmt.Sprintf(`{"text":"xyz","firm_id":%q,"invoice_id":%q}`, w.A, w.invA))
		w.create(w.bea, "/lines", fmt.Sprintf(`{"text":"abc","firm_id":%q,"invoice_id":%q}`, w.B, w.invB))
		a.cur = w.create(w.zed, "/currencies", `{"code":"cur"}`)
		f(t, a)
	})
}

// gets says tok reads the currency with the table in force.
func (w *aggWorld) gets(tok string) bool {
	return w.status(tok, "GET", "/currencies/"+w.cur, "") == 200
}

// putAllowWhen puts a table on the currencies that allows the request when the input in holds the condition row; inputs is the list.
func (w *aggWorld) putAllowWhen(inputs, row string) {
	w.T.Helper()
	w.Put("currency", TableJSON(`"inputs":[`+inputs+`],`, RowJSON("r", "allow", row)))
}

func TestCountReadsOnlyEntitledPartitions(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		for _, c := range []struct {
			who, tok string
			count    int
			sum      int
		}{{"lan", w.lan, 2, 21}, {"bea", w.bea, 3, 31}, {"mai", w.mai, 5, 52}, {"zed", w.zed, 0, -1}} {
			for k := range 6 {
				w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"invoice"}}}`, fmt.Sprintf(`{"field":"$input.n","eq":%d}`, k))
				if got := w.gets(c.tok); got != (k == c.count) {
					t.Errorf("%s: the count of the invoices is %d for the table that asks %d: allowed %v", c.who, c.count, k, got)
				}
			}
			if c.sum < 0 {
				continue
			}
			for _, k := range []int{21, 31, 52} {
				w.putAllowWhen(`{"name":"s","value":{"sum":{"resource":"invoice","field":"total"}}}`, fmt.Sprintf(`{"field":"$input.s","eq":%d}`, k))
				if got := w.gets(c.tok); got != (k == c.sum) {
					t.Errorf("%s: the sum of the totals is %d for the table that asks %d: allowed %v", c.who, c.sum, k, got)
				}
			}
		}
		// an arithmetic of two aggregates, and an aggregate with its own where, are the same view
		w.putAllowWhen(`{"name":"a","value":{"+":[{"count":{"resource":"invoice","where":{"field":"total","gt":5}}},{"count":{"resource":"invoice"}}]}}`, `{"field":"$input.a","eq":4}`)
		if !w.gets(w.lan) || w.gets(w.bea) || w.gets(w.mai) {
			t.Errorf("count(total>5)+count: lan %v bea %v mai %v, want true false false (lan 2+2, bea 2+3, mai 4+5)", w.gets(w.lan), w.gets(w.bea), w.gets(w.mai))
		}
	})
}

// A list read through a path of one hop holds the entitled partitions' values alone.
func TestValuesAndPathStayInside(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		// a currency whose id is the id of an invoice that has a line: the lines are read through one hop to their firm
		for _, inv := range []string{w.invA, w.invB} {
			w.create(w.zed, "/currencies", fmt.Sprintf(`{"id":%q,"code":"c"}`, inv))
		}
		w.putAllowWhen(`{"name":"l","value":{"values":{"resource":"line","field":"invoice_id"}}}`, `{"field":"id","in":{"ref":"$input.l"}}`)
		for _, c := range []struct {
			who, tok string
			a, b     bool
		}{{"lan", w.lan, true, false}, {"bea", w.bea, false, true}, {"mai", w.mai, true, true}, {"zed", w.zed, false, false}} {
			for inv, want := range map[string]bool{w.invA: c.a, w.invB: c.b} {
				if got := w.status(c.tok, "GET", "/currencies/"+inv, "") == 200; got != want {
					t.Errorf("%s reads the currency of the invoice %s: %v, want %v", c.who, inv, got, want)
				}
			}
		}
	})
}

// An agent acting for a person counts the meet: what the agent and the person both hold, firm A of lan (2 invoices, 21), whatever the agent
// alone could enter (mai holds A and B: 5). An agent with no one behind it counts its own view.
func TestAnAgentViaAPersonCountsOnlyTheMeet(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		viaLan, alone := "agent."+w.mai+"."+w.lan, "agent."+w.mai+"."
		for _, c := range []struct {
			who, tok string
			count    int
		}{{"mai", w.mai, 5}, {"lan", w.lan, 2}, {"zed", w.zed, 0}, {"an agent for lan", viaLan, 2}, {"an agent for no one", alone, 5}} {
			for k := range 6 {
				w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"invoice"}}}`, fmt.Sprintf(`{"field":"$input.n","eq":%d}`, k))
				if got := w.gets(c.tok); got != (k == c.count) {
					t.Errorf("%s: the count of the invoices is %d for the table that asks %d: allowed %v", c.who, c.count, k, got)
				}
			}
		}
	})
}

// The version in force, evaluated, reads data as the asker: the entitled view too.
func TestAValueTableEvaluateCountsOnlyEntitled(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		_, out := w.Call(worldOwner, "GET", "/decisions?resource=currency", "")
		var ds struct{ Items []struct{ ID string } }
		_ = json.Unmarshal(out, &ds)
		if len(ds.Items) != 1 {
			t.Fatalf("the decision of currency: %s", out)
		}
		w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"invoice"}}}`, `{"field":"$input.n","eq":2}`)
		w.Put("decision", allowAllTable) // every person may evaluate: each reads as itself
		// the caller of an evaluate is the asker: the count it reads is its own view, 2 for lan, 3 for bea, 5 for mai, 0 for zed
		for _, c := range []struct {
			who, tok string
			allow    bool
		}{{"lan", "eval." + w.lan, true}, {"bea", "eval." + w.bea, false}, {"mai", "eval." + w.mai, false}, {"zed", "eval." + w.zed, false}} {
			code, out := w.Call(c.tok, "POST", "/decisions/"+ds.Items[0].ID+"/evaluate", fmt.Sprintf(`{"action":"get","record_id":%q}`, w.cur))
			var a struct{ Effect string }
			_ = json.Unmarshal(out, &a)
			if want := map[bool]int{true: 200, false: 404}[c.allow]; code != want || (code == 200 && a.Effect != "allow") { // an asker the table refuses cannot get the currency: evaluate says not found
				t.Errorf("%s evaluates: %d %s, want %d", c.who, code, out, want)
			}
		}
		// the same table with the count that only the whole of A and B would make: nobody's own view holds it
		w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"invoice"}}}`, `{"field":"$input.n","eq":5}`)
		for _, c := range []struct {
			who, tok string
			allow    bool
		}{{"lan", "eval." + w.lan, false}, {"bea", "eval." + w.bea, false}, {"mai", "eval." + w.mai, true}} {
			code, out := w.Call(c.tok, "POST", "/decisions/"+ds.Items[0].ID+"/evaluate", fmt.Sprintf(`{"action":"get","record_id":%q}`, w.cur))
			var a struct{ Effect string }
			_ = json.Unmarshal(out, &a)
			if want := map[bool]int{true: 200, false: 404}[c.allow]; code != want || (code == 200 && a.Effect != "allow") {
				t.Errorf("%s evaluates the table of 5: %d %s, want %d", c.who, code, out, want)
			}
		}
	})
}

// A NULL in a record of another partition is no part of the asker's view: the where of an aggregate that is NULL for a record of B is
// false for the asker of A, not "uncomputable", so a number of A's own stays a number whatever B holds.
func TestANullInAnotherPartitionDoesNotUndetermine(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		e := w.edgeRecords()
		lineA2 := w.create(w.lan, "/lines", fmt.Sprintf(`{"text":"a2","firm_id":%q,"invoice_id":%q}`, w.A, w.invA))
		for i, line := range []string{e.lineA, lineA2} { // both credits of A have a line: A holds no NULL
			if code, out := w.credit(w.lan, w.A, map[string]string{"line_id": line, "ref": fmt.Sprint("a", i)}); code != 201 {
				t.Fatalf("a credit of A: %d %s", code, out)
			}
		}
		table := func(k int) { // the credits that name the line of A, counted: the where is NULL for a credit that names no line
			w.putAllowWhen(fmt.Sprintf(`{"name":"n","value":{"count":{"resource":"credit","where":{"field":"line_id","eq":%q}}}}`, e.lineA), fmt.Sprintf(`{"field":"$input.n","eq":%d}`, k))
		}
		answers := func() (lan []bool) {
			for k := range 3 {
				table(k)
				lan = append(lan, w.gets(w.lan))
			}
			return lan
		}
		if got, want := answers(), []bool{false, true, false}; !slices.Equal(got, want) {
			t.Fatalf("before B holds a credit: lan's answers %v, want %v", got, want)
		}
		// B holds a credit with no line (the where is NULL for it) and one with a line
		w.credit(w.bea, w.B, map[string]string{"ref": "b-null"})
		w.credit(w.bea, w.B, map[string]string{"ref": "b-line", "line_id": e.lineB})
		if got, want := answers(), []bool{false, true, false}; !slices.Equal(got, want) {
			t.Errorf("B holds a credit with no line: lan's answers %v, want %v as before", got, want)
		}
		// the control: the person of both has the NULL of B in her own view, and for her the count is undetermined, whatever k is
		for k := range 3 {
			table(k)
			if w.gets(w.mai) {
				t.Errorf("mai, who enters A and B, counts %d credits of the line of A: allowed, though a credit of B in her view has a NULL where", k)
			}
		}
	})
}

// A read whose statement would bind over 65,535 values is the 422 of whoever asked for them, and no more: the rows of another partition
// never push a read of A over the limit. The lists of a table are subqueries of the statement, so B's 70,000 invoices bind nothing (the
// values of a client's own filter are bound one by one and are its own; a URL cannot carry enough of them to show it). PostgreSQL counts
// the parameters; the memory store has no limit.
func TestTooManyParametersCountsNoOtherPartition(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		if !strings.HasSuffix(t.Name(), "/postgres") {
			t.Skip("the count of parameters is PostgreSQL's")
		}
		ctx := t.Context()
		c, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(ctx) }()
		if _, err := c.Exec(ctx, fmt.Sprintf(`INSERT INTO invoices (id, version, created_at, updated_at, total, firm_id) SELECT gen_random_uuid(), 1, now(), now(), 1, '%s' FROM generate_series(1, 70000)`, w.B)); err != nil {
			t.Fatal(err)
		}
		// the currency of the id of A's invoice is read when its id is one of the invoices the asker reads
		w.create(w.zed, "/currencies", fmt.Sprintf(`{"id":%q,"code":"c"}`, w.invA))
		w.putAllowWhen(`{"name":"l","value":{"values":{"resource":"invoice","field":"id"}}}`, `{"field":"id","in":{"ref":"$input.l"}}`)
		if got := w.listed(w.lan, "/currencies"); !slices.Equal(got, []string{w.invA}) {
			t.Errorf("lan lists the currencies while B holds 70,000 invoices: %v, want the one of her invoice", got)
		}
		// the list of a table is a subquery of the statement, not a bind of each value: even the person who reads all of it is no 422
		if got := w.listed(w.mai, "/currencies"); !slices.Equal(got, []string{w.invA}) {
			t.Errorf("mai, who reads B's 70,000 invoices, lists the currencies: %v", got)
		}
		if got := w.listed(w.zed, "/currencies"); len(got) != 0 {
			t.Errorf("zed lists %v, want none", got)
		}
	})
}
