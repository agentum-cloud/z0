// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// colsL is the columns of the tests: the golden ones, and a second column on the amount (two cells of one row on one field).
var colsL = strings.Replace(cols, `{"key":"writers"`, `{"key":"amount2","title":"A2","source":"record","field":"amount"},
 {"key":"actor","title":"Actor","source":"$actor","field":"id"},
 {"key":"anonymous2","title":"Anonymous","source":"$request","field":"anonymous"},
 {"key":"writers"`, 1)

func tbl(key, resource, columns, rows string) string {
	return fmt.Sprintf(`{"key":%q,"title":"T","resource":%q,"columns":%s,"rows":%s}`, key, resource, columns, rows)
}

func lintDoc(tables ...string) string {
	return `{"schema":1,"tables":[` + strings.Join(tables, ",") + `],"meta":` + metaOne + `}`
}

func orderDoc(rows ...string) string {
	return lintDoc(tbl("orders", "order", colsL, "["+strings.Join(rows, ",")+"]"))
}

func rowL(key, when, effect string) string {
	return fmt.Sprintf(`{"key":%q,"title":"R","when":%s,"effect":%q}`, key, when, effect)
}

func runLint(t *testing.T, draft, active string) []finding {
	t.Helper()
	var a []byte
	if active != "" {
		a = []byte(active)
	}
	fs, ex := check(catalogue(t), []byte(draft), a)
	if len(ex) > 0 {
		t.Fatalf("budget exhausted for %v", ex)
	}
	noFinding(t, fs, "invalid") // a control on a document the check refuses proves nothing
	return fs
}

// ofCode is the findings of a code.
func ofCode(fs []finding, code string) (out []finding) {
	for _, f := range fs {
		if f.Code == code {
			out = append(out, f)
		}
	}
	return out
}

func oneFinding(t *testing.T, fs []finding, code string) finding {
	t.Helper()
	got := ofCode(fs, code)
	if len(got) != 1 {
		b, _ := json.Marshal(fs)
		t.Fatalf("want one %s, got %d in %s", code, len(got), b)
	}
	return got[0]
}

func noFinding(t *testing.T, fs []finding, code string) {
	t.Helper()
	if got := ofCode(fs, code); len(got) != 0 {
		b, _ := json.Marshal(got)
		t.Fatalf("want no %s, got %s", code, b)
	}
}

func TestCheckLintMaskedWithWitness(t *testing.T) {
	fs := runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow"),
		rowL("d", `{"action":{"in":["get","list"]}}`, "deny")), "")
	f := oneFinding(t, fs, "masked")
	if f.Severity != "refuses" || !reflect.DeepEqual(f.Rows, []string{"orders/a", "orders/d"}) || f.Pointer != "/tables/0/rows/0" {
		t.Fatalf("%+v", f)
	}
	if f.Witness["action"] != "get" || f.Witness["kind"] != "person" {
		t.Fatalf("the witness is a request the allow row admits: %v", f.Witness)
	}
	// an allow row only partly inside the deny row is not masked
	noFinding(t, runLint(t, orderDoc(
		rowL("a", `{"action":{"in":["get","list"]}}`, "allow"),
		rowL("d", `{"action":{"eq":"get"}}`, "deny")), ""), "masked")
}

func TestCheckLintCellsAreExactOnSetsAndIntervals(t *testing.T) {
	cases := []struct {
		name, allow, deny string
		masked            bool
	}{
		{"between inside gte", `{"amount":{"between":[10,20]}}`, `{"amount":{"gte":10}}`, true},
		{"gt 9 is gte 10 on an int", `{"amount":{"gt":9}}`, `{"amount":{"gte":10}}`, true},
		{"gt 10 is not gte 10 ... but is inside it", `{"amount":{"gt":10}}`, `{"amount":{"gte":10}}`, true},
		{"gte 10 not inside gt 10", `{"amount":{"gte":10}}`, `{"amount":{"gt":10}}`, false},
		{"lt 5 inside lte 4", `{"amount":{"lt":5}}`, `{"amount":{"lte":4}}`, true},
		{"in inside in", `{"status":{"in":["new"]}}`, `{"status":{"in":["new","paid"]}}`, true},
		{"ne is the rest of the domain", `{"status":{"eq":"paid"}}`, `{"status":{"ne":"new"}}`, true},
		{"deny on another column is no cover", `{"status":{"eq":"paid"}}`, `{"amount":{"gt":1}}`, false},
	}
	for _, c := range cases {
		fs := runLint(t, orderDoc(rowL("a", c.allow, "allow"), rowL("d", c.deny, "deny")), "")
		if got := len(ofCode(fs, "masked")) == 1; got != c.masked {
			t.Errorf("%s: masked = %v, want %v", c.name, got, c.masked)
		}
	}
}

func TestCheckLintDeadRowWitness(t *testing.T) {
	fs := runLint(t, orderDoc(rowL("a", `{"amount":{"gt":10},"amount2":{"lt":5}}`, "allow")), "")
	f := oneFinding(t, fs, "dead_row")
	if f.Severity != "refuses" || f.Witness["column"] != "record.amount" || len(f.Witness["cells"].([]string)) != 2 {
		t.Fatalf("%+v", f)
	}
	noFinding(t, runLint(t, orderDoc(rowL("a", `{"amount":{"gt":10},"amount2":{"lt":50}}`, "allow")), ""), "dead_row")
	// x > 1 and x < 2 on an int holds for no value
	oneFinding(t, runLint(t, orderDoc(rowL("a", `{"amount":{"gt":1},"amount2":{"lt":2}}`, "allow")), ""), "dead_row")
}

func TestCheckLintDuplicate(t *testing.T) {
	fs := runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow"),
		rowL("b", `{"kind":{"eq":"person"},"action":{"in":["get"]}}`, "allow"),
		rowL("c", `{"kind":{"eq":"agent"}}`, "allow")), "")
	f := oneFinding(t, fs, "duplicate")
	if f.Severity != "informs" || !reflect.DeepEqual(f.Rows, []string{"orders/a", "orders/b"}) {
		t.Fatalf("%+v", f)
	}
}

func TestCheckLintCutWithWitness(t *testing.T) {
	fs := runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"update"}}`, "allow"),
		rowL("d", `{"amount":{"gt":100}}`, "deny")), "")
	f := oneFinding(t, fs, "cut")
	rec, _ := f.Witness["record"].(map[string]any)
	if f.Witness["action"] != "update" || rec["amount"] != "101" {
		t.Fatalf("the witness is built from the cells' values: %v", f.Witness)
	}
	noFinding(t, fs, "masked")
}

func TestCheckLintDenyUnusedIsSound(t *testing.T) {
	fs := runLint(t, orderDoc(
		rowL("a", `{"kind":{"eq":"person"}}`, "allow"),
		rowL("d", `{"kind":{"eq":"service"}}`, "deny")), "")
	if f := oneFinding(t, fs, "deny_unused"); f.Rows[0] != "orders/d" {
		t.Fatalf("%+v", f)
	}
	// an allow row on another column can match with the deny row: not unused
	noFinding(t, runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"get"}}`, "allow"),
		rowL("d", `{"kind":{"eq":"service"}}`, "deny")), ""), "deny_unused")
}

func TestCheckLintNobodySound(t *testing.T) {
	fs := runLint(t, orderDoc(rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")), "")
	var who []string
	for _, f := range ofCode(fs, "nobody") {
		who = append(who, fmt.Sprint(f.Witness["kind"], " ", f.Witness["action"]))
	}
	if !reflect.DeepEqual(who, []string{"agent get", "service get"}) {
		t.Fatalf("%v", who)
	}
}

func TestCheckLintNarrowsWithWitness(t *testing.T) {
	active := orderDoc(rowL("a", `{"action":{"in":["get","list"]}}`, "allow"))
	draft := orderDoc(rowL("a", `{"action":{"eq":"get"}}`, "allow"))
	f := oneFinding(t, runLint(t, draft, active), "narrows")
	if f.Severity != "informs" || f.Witness["action"] != "list" || f.Old != "orders/a" {
		t.Fatalf("%+v", f)
	}
	noFinding(t, runLint(t, active, draft), "narrows") // the other way is a widening, not a narrowing
	noFinding(t, runLint(t, draft, draft), "narrows")
}

func TestCheckLintExNullDenies(t *testing.T) {
	// a NULL amount: the deny row cannot judge it, so it fires where the allow row matches
	fs := runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"get"}}`, "allow"),
		rowL("d", `{"amount":{"gt":100}}`, "deny")), "")
	f := oneFinding(t, fs, "null_denies")
	rec, _ := f.Witness["record"].(map[string]any)
	if f.Rows[0] != "orders/d" || rec["amount"] != nil {
		t.Fatalf("the witness leaves the amount NULL: %v", f.Witness)
	}
	// every $actor.*: a deny row that compares with the actor fires when there is none
	fs = runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"get"}}`, "allow"),
		rowL("d", `{"creator":{"eq":{"ref":"$actor.id"}}}`, "deny")), "")
	f = oneFinding(t, fs, "null_denies")
	if nulls, _ := f.Witness["null"].([]string); f.Witness["actor"] != nil && !slices.Contains(nulls, "created_by") {
		t.Fatalf("the witness has no actor, or a NULL creator: %v", f.Witness)
	}
	// a request with no actor is an anonymous one, with no kind
	fs = runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"get"}}`, "allow"),
		rowL("d", `{"actor":{"eq":"ann"}}`, "deny")), "")
	if f = oneFinding(t, fs, "null_denies"); f.Witness["actor"] != nil || f.Witness["anonymous"] != true || f.Witness["kind"] != nil {
		t.Fatalf("no actor is an anonymous request: %v", f.Witness)
	}
	// control (null_as_absent): a deny row whose cells are never NULL is not reported
	noFinding(t, runLint(t, orderDoc(
		rowL("a", `{"action":{"eq":"get"}}`, "allow"),
		rowL("d", `{"anonymous2":{"eq":true}}`, "deny")), ""), "null_denies")
}

func TestCheckLintSelfGrantWitness(t *testing.T) {
	cm := `[{"key":"member","title":"Member","source":"exists","field":"membership.order_id"}]`
	ca := `[{"key":"action","title":"Action","source":"$request","field":"action"}]`
	order := tbl("orders", "order", cm[:len(cm)-1]+`,`+ca[1:], `[`+rowL("m", `{"member":{"exists":[{"field":"role","eq":"admin"}]},"action":{"eq":"get"}}`, "allow")+`]`)
	granting := tbl("members", "membership", ca, `[`+rowL("c", `{"action":{"eq":"create"}}`, "allow")+`]`)
	f := oneFinding(t, runLint(t, lintDoc(order, granting), ""), "self_grant")
	if f.Rows[0] != "orders/m" || f.Witness["action"] != "get" {
		t.Fatalf("%+v", f)
	}
	closed := tbl("members", "membership", ca, `[`+rowL("c", `{"action":{"eq":"get"}}`, "allow")+`]`)
	noFinding(t, runLint(t, lintDoc(order, closed), ""), "self_grant")
}

func TestCheckLintLimitExact(t *testing.T) {
	tables := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, tbl(fmt.Sprintf("t%d", i), "order", `[{"key":"action","title":"A","source":"$request","field":"action"}]`, `[`+rowL("r", `{"action":{"eq":"get"}}`, "allow")+`]`))
		}
		return out
	}
	rows := func(n int) string {
		var rs []string
		for i := range n {
			rs = append(rs, fmt.Sprintf(`{"key":"r%d","title":"R","when":{},"effect":"allow","disabled":true}`, i)) // disabled: no scope condition
		}
		return tbl("t", "order", `[{"key":"action","title":"A","source":"$request","field":"action"}]`, "["+strings.Join(rs, ",")+"]")
	}
	colsN := func(n, ex int) string {
		var cs []string
		for i := range n - ex {
			cs = append(cs, fmt.Sprintf(`{"key":"c%d","title":"C","source":"record","field":"amount"}`, i))
		}
		for i := range ex {
			cs = append(cs, fmt.Sprintf(`{"key":"e%d","title":"E","source":"exists","field":"membership.order_id"}`, i))
		}
		return tbl("t", "order", "["+strings.Join(cs, ",")+"]", "[]")
	}
	for _, c := range []struct {
		name string
		doc  string
		over bool
	}{
		{"8 tables", lintDoc(tables(8)...), false}, {"9 tables", lintDoc(tables(9)...), true},
		{"64 rows", lintDoc(rows(64)), false}, {"65 rows", lintDoc(rows(65)), true},
		{"12 columns", lintDoc(colsN(12, 0)), false}, {"13 columns", lintDoc(colsN(13, 0)), true},
		{"2 exists", lintDoc(colsN(2, 2)), false}, {"3 exists", lintDoc(colsN(3, 3)), true},
	} {
		fs, _ := check(catalogue(t), []byte(c.doc), nil)
		got := ofCode(fs, "limit")
		if (len(got) > 0) != c.over {
			b, _ := json.Marshal(fs)
			t.Errorf("%s: limit findings %d, over = %v: %s", c.name, len(got), c.over, b)
		}
		if c.over && got[0].Severity != "refuses" {
			t.Errorf("%s: a limit refuses", c.name)
		}
	}
}

func TestCheckLintInvalidAgainstTheCatalogue(t *testing.T) {
	doc := lintDoc(tbl("t", "nosuch", `[]`, `[]`))
	fs, _ := check(catalogue(t), []byte(doc), nil)
	f := oneFinding(t, fs, "invalid")
	if f.Severity != "refuses" || f.Resource != "nosuch" || f.Pointer != "/tables/0/resource" {
		t.Fatalf("%+v", f)
	}
}

func TestCheckLintReportIsDeterministic(t *testing.T) {
	draft := orderDoc(
		rowL("a", `{"action":{"eq":"update"}}`, "allow"),
		rowL("b", `{"kind":{"in":["person","agent"]}}`, "allow"),
		rowL("c", `{"kind":{"in":["agent","person"]}}`, "allow"),
		rowL("d", `{"amount":{"gt":100}}`, "deny"),
		rowL("e", `{"creator":{"eq":{"ref":"$actor.id"}}}`, "deny"))
	active := orderDoc(rowL("a", `{"action":{"in":["get","update"]}}`, "allow"))
	first, _ := check(catalogue(t), []byte(draft), []byte(active))
	want, _ := json.Marshal(first)
	for range 20 {
		again, _ := check(catalogue(t), []byte(draft), []byte(active))
		if got, _ := json.Marshal(again); string(got) != string(want) {
			t.Fatalf("the findings changed between two checks:\n%s\n%s", want, got)
		}
	}
	if len(first) < 4 {
		t.Fatalf("a document with findings: %s", want)
	}
}

func TestCheckLintAnExhaustedSearchIsNotSearchedAndNeverBlocks(t *testing.T) {
	cat := catalogue(t)
	old := budgetFor
	budgetFor = 0
	t.Cleanup(func() { budgetFor = old })
	fs, ex := check(cat, []byte(orderDoc(
		rowL("a", `{"action":{"eq":"update"}}`, "allow"),
		rowL("d", `{"amount":{"gt":100}}`, "deny"))), nil)
	if !reflect.DeepEqual(ex, []string{"order"}) {
		t.Fatalf("exhausted %v in %v", ex, fs)
	}
	got := notSearched(ex)
	if got[0].Code != "not_searched" || got[0].Severity != "informs" || wideningOf() != "may_widen" {
		t.Fatalf("%+v", got)
	}
}

// A witness is a request a caller can send: the lint never says exact of an impossible one.
func TestCheckLintAWitnessIsAPossibleRequest(t *testing.T) {
	// a move reads no changed fields, so a move is never narrowed by the fields a row lists
	active := orderDoc(rowL("a", `{"action":{"in":["pay","update"]}}`, "allow"))
	draft := orderDoc(rowL("a", `{"action":{"in":["pay","update"]}}`, "allow")[:len(`{"key":"a","title":"R","when":{"action":{"in":["pay","update"]}},"effect":"allow"`)] + `,"fields":["amount"]}`)
	for _, f := range ofCode(runLint(t, draft, active), "narrows") {
		if f.Witness["action"] == "pay" {
			t.Fatalf("a move cannot change fields: %v", f.Witness)
		}
	}
	if f := oneFinding(t, runLint(t, draft, orderDoc(`{"key":"a","title":"R","when":{"action":{"in":["pay","update"]}},"effect":"allow","fields":["note"]}`)), "narrows"); f.Witness["action"] != "update" {
		t.Fatalf("an update that changes the note is narrowed: %v", f.Witness)
	}
	// an anonymous request has no kind: a row that wants a person and a deny row for the anonymous never meet
	fs := runLint(t, orderDoc(rowL("a", `{"kind":{"eq":"person"}}`, "allow"), rowL("d", `{"anonymous2":{"eq":true}}`, "deny")), "")
	noFinding(t, fs, "cut")
}

func TestCheckLintNullDeniesNotOnARequiredColumn(t *testing.T) {
	// status is required: the record never holds NULL in it
	fs := runLint(t, orderDoc(rowL("a", `{"action":{"eq":"get"}}`, "allow"), rowL("d", `{"status":{"eq":"paid"}}`, "deny")), "")
	noFinding(t, fs, "null_denies")
	oneFinding(t, runLint(t, orderDoc(rowL("a", `{"action":{"eq":"get"}}`, "allow"), rowL("d", `{"amount":{"eq":5}}`, "deny")), ""), "null_denies")
}

func TestCheckLintSelfGrantOnlyWhenTheRecordIsKnown(t *testing.T) {
	cm := `[{"key":"member","title":"Member","source":"exists","field":"membership.order_id"},{"key":"action","title":"Action","source":"$request","field":"action"}]`
	cr := `[{"key":"action","title":"Action","source":"$request","field":"action"},{"key":"role","title":"Role","source":"record","field":"role"}]`
	order := tbl("orders", "order", cm, `[`+rowL("m", `{"member":{"exists":[{"field":"role","eq":"admin"}]},"action":{"eq":"get"}}`, "allow")+`]`)
	viewer := tbl("members", "membership", cr, `[`+rowL("c", `{"action":{"eq":"create"},"role":{"eq":"viewer"}}`, "allow")+`]`)
	noFinding(t, runLint(t, lintDoc(order, viewer), ""), "self_grant") // the creator may write a viewer, not the admin the row asks for
	admin := tbl("members", "membership", cr, `[`+rowL("c", `{"action":{"eq":"create"},"role":{"eq":"admin"}}`, "allow")+`]`)
	oneFinding(t, runLint(t, lintDoc(order, admin), ""), "self_grant")
}

// The work of a check is bounded whatever the document: the worst valid ones (every row overlapping, 200 values in a cell) end in bounded time and
// memory, the part of a search that ran out is said, and a document with a fault is not linted.
func TestCheckLintTheWorkIsBounded(t *testing.T) {
	// overlapping lists of 200 values; an allow row for a person and a deny row for the anonymous overlap on the creator and never meet
	ids := func(n int) string {
		var s []string
		for i := range 200 {
			s = append(s, fmt.Sprintf(`"u%d"`, n*5+i))
		}
		return "[" + strings.Join(s, ",") + "]"
	}
	var rows []string
	for i := range 20 {
		if i%2 == 0 {
			rows = append(rows, rowL(fmt.Sprintf("r%d", i), `{"kind":{"eq":"person"},"creator":{"in":`+ids(i)+`}}`, "allow"))
		} else {
			rows = append(rows, rowL(fmt.Sprintf("r%d", i), `{"anonymous2":{"eq":true},"creator":{"in":`+ids(i)+`}}`, "deny"))
		}
	}
	doc := orderDoc(rows...)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	fs, ex := check(catalogue(t), []byte(doc), nil)
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	alloc := (after.TotalAlloc - before.TotalAlloc) >> 20
	t.Logf("%d bytes, %d findings, exhausted %v, %v, %d MB allocated", len(doc), len(fs), ex, took, alloc)
	if took > 2*time.Second || alloc > 200 || !reflect.DeepEqual(ex, []string{"order"}) {
		t.Fatalf("the worst valid document took %v, allocated %d MB, exhausted %v", took, alloc, ex)
	}
	// a fault: nothing else is said
	bad := orderDoc(append(rows, rowL("x", `{"nosuch":{"eq":1}}`, "allow"))...)
	fs, _ = check(catalogue(t), []byte(bad), nil)
	for _, f := range fs {
		if f.Code != "invalid" && f.Code != "limit" {
			t.Fatalf("a document with a fault is not linted: %s", f.Code)
		}
	}
}
