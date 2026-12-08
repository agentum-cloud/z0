// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"testing"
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
		w.create(w.lan, "/lines", fmt.Sprintf(`{"text":"xyz","invoice_id":%q}`, w.invA))
		w.create(w.bea, "/lines", fmt.Sprintf(`{"text":"abc","invoice_id":%q}`, w.invB))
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

// An agent for a person has no aggregate over a partitioned resource: the table is refused before any row is read. A person, and an agent
// with no one behind it, read as before.
func TestAnAgentViaAPersonGetsNoAggregateOnTheWire(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"invoice"}}}`, `{"field":"$input.n","gte":0}`)
		viaLan, alone := "agent."+w.mai+"."+w.lan, "agent."+w.mai+"."
		for _, c := range []struct {
			who, tok string
			want     bool
		}{{"mai", w.mai, true}, {"lan", w.lan, true}, {"zed", w.zed, true}, {"an agent for lan", viaLan, false}, {"an agent for no one", alone, true}} {
			if got := w.gets(c.tok); got != c.want {
				t.Errorf("%s reads a currency with a count of the invoices: %v, want %v", c.who, got, c.want)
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
		for _, c := range []struct {
			who, tok string
			allow    bool
		}{{"lan", w.lan, true}, {"bea", w.bea, false}, {"mai", w.mai, false}} {
			code, out := w.Call(c.tok, "POST", "/decisions/"+ds.Items[0].ID+"/evaluate", fmt.Sprintf(`{"action":"get","record_id":%q}`, w.cur))
			var a struct{ Effect string }
			_ = json.Unmarshal(out, &a)
			if code == 403 || code == 404 { // a caller who may not evaluate: the tables of this world allow it to the owner alone
				continue
			}
			if code != 200 || (a.Effect == "allow") != c.allow {
				t.Errorf("%s evaluates: %d %s, want allow=%v", c.who, code, out, c.allow)
			}
		}
	})
}
