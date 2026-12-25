// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"strings"
	"testing"
)

// Shipment is a Strict lifecycle: it starts at new and changes only by its moves.
type Shipment struct{ Schema }

func (Shipment) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "paid", "shipped", "cancelled").Default("new").Strict(),
		String("note").MaxLen(50).Optional(),
	}
}

func (Shipment) Actions() []Action {
	return []Action{
		Act("pay").Sets("status", "paid").From("new"),
		Act("ship").Sets("status", "shipped").From("paid"),
		Act("cancel").Sets("status", "cancelled").From("new", "paid"),
	}
}

func newShipment(t *testing.T, base string) (one string) {
	t.Helper()
	c, _, b := hdo(t, "POST", base+"/shipments", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	return base + "/shipments/" + o.ID
}

var mergeHdr = []string{"Content-Type", "application/merge-patch+json"}

// TestAStrictFieldOverREST: the create starts at the Default, a plain PATCH and PUT of the field are refused unless they are an edge,
// and a refusal says action_refused after the version is checked.
func TestAStrictFieldOverREST(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Shipment{}})
		if c, _, b := hdo(t, "POST", ts.URL+"/shipments", `{"status":"shipped"}`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("a create at shipped: %d %s", c, b)
		}
		one := newShipment(t, ts.URL)
		if c, _, b := hdo(t, "PATCH", one, `{"status":"shipped"}`, append([]string{"If-Match", `"1"`}, mergeHdr...)...); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("new to shipped: %d %s", c, b)
		}
		// the version first: a stale client learns nothing of the state
		if c, _, b := hdo(t, "PATCH", one, `{"status":"shipped"}`, append([]string{"If-Match", `"7"`}, mergeHdr...)...); c != 412 {
			t.Errorf("a stale refused patch: %d %s", c, b)
		}
		if c, _, b := hdo(t, "PATCH", one, `{"status":"paid"}`, append([]string{"If-Match", `"1"`}, mergeHdr...)...); c != 200 {
			t.Fatalf("new to paid: %d %s", c, b)
		}
		// a PUT without the field sets the Default: paid has no edge to new
		if c, _, b := hdo(t, "PUT", one, `{"note":"x"}`, "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("a PUT without status on a paid record: %d %s", c, b)
		}
		if c, _, b := hdo(t, "PUT", one, `{"status":"paid","note":"x"}`, "If-Match", `"2"`); c != 200 {
			t.Errorf("a PUT that keeps the status: %d %s", c, b)
		}
		// a delete and a restore keep the value
		if c, _, b := hdo(t, "DELETE", one, "", "If-Match", `"3"`); c != 200 && c != 204 {
			t.Fatalf("delete: %d %s", c, b)
		}
		if c, _, b := hdo(t, "POST", one+"/restore", "", "If-Match", `"4"`); c != 200 || !strings.Contains(b, `"paid"`) {
			t.Errorf("restore: %d %s", c, b)
		}
	})
}

// TestABatchJudgesStrictMovesInOrder: [pay, ship] is the walk new, paid, shipped; [ship, pay] fails at its first item and, the batch
// being atomic, leaves the record where it was.
func TestABatchJudgesStrictMovesInOrder(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Shipment{}})
		one := newShipment(t, ts.URL)
		id := one[strings.LastIndex(one, "/")+1:]
		item := func(op string, v int) string {
			return `{"resource":"shipments","op":"` + op + `","id":"` + id + `","if_match":` + string(rune('0'+v)) + `}`
		}
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", `{"operations":[`+item("ship", 1)+`,`+item("pay", 2)+`]}`); c == 200 {
			t.Errorf("ship then pay on a new record: %d %s", c, b)
		} else if !strings.Contains(b, "action_refused") {
			t.Errorf("ship then pay: %d %s, want action_refused", c, b)
		}
		if _, _, b := hdo(t, "GET", one, ""); !strings.Contains(b, `"new"`) {
			t.Errorf("a failed batch moved the record: %s", b)
		}
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", `{"operations":[`+item("pay", 1)+`,`+item("ship", 2)+`]}`); c != 200 || !strings.Contains(b, `"shipped"`) {
			t.Errorf("pay then ship: %d %s", c, b)
		}
	})
}

// StrictWrong declares a Strict field wrongly.
type StrictWrong struct{ Schema }

var strictWrong []Field
var strictWrongMoves []Action

func (StrictWrong) Fields() []Field   { return strictWrong }
func (StrictWrong) Actions() []Action { return strictWrongMoves }

//testhygiene:serial writes strictWrong, package state other tests share; writes strictWrongMoves, package state other tests share
func TestAStrictFieldIsRefusedAtStartWithoutItsParts(t *testing.T) {
	to := []Action{Act("proceed").Sets("s", "b").From("a")}
	for want, tc := range map[string]struct {
		f  Field
		ms []Action
	}{
		"needs a Default":               {Enum("s").Values("a", "b").Strict(), to},
		"no action changes it":          {Enum("s").Values("a", "b").Default("a").Strict(), nil},
		"cannot be Optional":            {Enum("s").Values("a", "b").Default("a").Optional().Strict(), to},
		"cannot be Immutable":           {Enum("s").Values("a", "b").Default("a").Immutable().Strict(), to},
		"is no Enum field":              {String("s").Default("a").Strict(), to},
		"needs a Default or Optional()": {Int("s").Strict(), []Action{Act("set").Input("s")}},
		"no action sets it or holds it": {Int("s").Default(0).Strict(), []Action{Act("other")}},
	} {
		strictWrong, strictWrongMoves = []Field{tc.f}, tc.ms
		_, err := pgNew(t, []Interface{StrictWrong{}}, allowAllSeed([]Interface{StrictWrong{}})...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
	strictWrong, strictWrongMoves = []Field{Enum("s").Values("a", "b").Default("a").Strict()}, to
	if a, err := pgNew(t, []Interface{StrictWrong{}}, allowAllSeed([]Interface{StrictWrong{}})...); err != nil {
		t.Errorf("a good Strict field: %v", err)
	} else {
		a.Close()
	}
}
