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

	"github.com/agentum-cloud/z0"
)

// colsW is the columns of the tests: the golden ones, a second one on the amount, and the sources of the request that name a token, a chain and whether an actor is present.
var colsW = strings.Replace(cols, `{"key":"writers"`, `{"key":"amount2","title":"A2","source":"record","field":"amount"},
 {"key":"token","title":"Token","source":"$request","field":"token"},
 {"key":"scopes","title":"Scopes","source":"$request","field":"scopes"},
 {"key":"via","title":"Via","source":"$actor","field":"via"},
 {"key":"present","title":"Present","source":"$actor","field":"present"},
 {"key":"writers"`, 1)

func catW(t *testing.T) Catalogue {
	t.Helper()
	cat, err := NewCatalogue([]z0.Interface{Order{}, Tag{}, Membership{}}, WithScopes("orders:pay", "orders:read"))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func docW(rows ...string) string {
	return lintDoc(tbl("orders", "order", colsW, "["+strings.Join(rows, ",")+"]"))
}

func checkW(t *testing.T, draft, active string) []finding {
	t.Helper()
	var a []byte
	if active != "" {
		a = []byte(active)
	}
	fs, ex := check(catW(t), []byte(draft), a)
	if len(ex) > 0 {
		t.Fatalf("lint budget exhausted for %v", ex)
	}
	noFinding(t, fs, "invalid")
	return fs
}

// ---- the oracle: a witness is re-run through the reference evaluator and through the compiled Rule of a version

// request reads the witness of a finding as the request and the record it stands for (the reading of the check's own witness).
func witnessRequest(w map[string]any) (z0.Request, Credential, map[string]any) {
	req := z0.Request{Resource: "order", At: time.Now(), Kind: z0.Kind(str(w, "kind")), Actor: str(w, "actor"), Via: str(w, "via")}
	req.Anonymous, _ = w["anonymous"].(bool)
	req.Internal, _ = w["internal"].(bool)
	req.Handler = str(w, "handler")
	if a := str(w, "action"); slices.Contains(standardOps, a) {
		req.Op = z0.Op(a)
	} else {
		req.Move = a
	}
	switch {
	case str(w, "writers") == "other":
		req.Writers = []z0.Author{{Actor: "someone-else"}}
	case str(w, "writers") == "" && req.Actor != "":
		req.Writers = []z0.Author{{Actor: req.Actor}}
	}
	if ch, _ := w["changes"].([]string); len(ch) > 0 {
		req.Old, req.New = map[string]any{}, map[string]any{}
		for _, c := range ch {
			req.Old[c], req.New[c] = "a", "b"
		}
	}
	cr := Credential{Held: req.Actor != "" && w["no_token"] != true || w["token_without_actor"] == true, Kind: str(w, "token")}
	cr.Scopes, _ = w["scopes"].([]string)
	rec := map[string]any{}
	vals, _ := w["record"].(map[string]any)
	for k, v := range vals {
		s := fmt.Sprint(v)
		switch k {
		case "amount":
			var n int
			_, _ = fmt.Sscan(s, &n)
			rec[k] = n
		case "rush":
			rec[k] = s == "true"
		default:
			rec[k] = s
		}
	}
	if nulls, _ := w["null"].([]string); len(nulls) > 0 {
		for _, k := range nulls {
			rec[k] = nil
		}
	}
	return req, cr, rec
}

// admits says whether the version admits the witness: the evaluator says so, and the compiled Rule never refuses a request the evaluator
// admits; for a document whose rows read no record, the two are the same answer. A disagreement fails the test (a witness the compiled Rule
// does not bear out is a lie).
func admits(t *testing.T, doc string, w map[string]any) bool {
	t.Helper()
	d, err := ParseDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	cat := catW(t)
	req, cr, rec := witnessRequest(w)
	a, err := d.EvalWith(cat, nil, req, cr, rec)
	if err != nil || a.Closed != "" {
		t.Fatalf("eval: %v closed %q", err, a.Closed)
	}
	dec, tr, err := Compile(d, cat, "").DecideWith(req, cr)
	if err != nil {
		t.Fatal(err)
	}
	if a.Allow && reflect.DeepEqual(dec, z0.Deny()) {
		t.Fatalf("the evaluator admits the witness %v and the compiled Rule refuses it outright\n%s", w, doc)
	}
	if readsNoRecord(d) { // every cell is judged on the request: the compiled Rule answers alone, and it says what the evaluator does
		if compiled := len(tr.Allow) > 0 && len(tr.Deny) == 0; compiled != a.Allow {
			t.Fatalf("the compiled Rule says %v and the evaluator %v for the witness %v\n%s", compiled, a.Allow, w, doc)
		}
	}
	return a.Allow
}

// readsNoRecord says no row of the document has a cell on a record or an exists column.
func readsNoRecord(d Document) bool {
	for _, t := range d.Tables {
		src := map[string]string{}
		for _, c := range t.Columns {
			src[c.Key] = c.Source
		}
		for _, r := range t.Rows {
			for _, c := range r.When {
				if s := src[c.Column]; s == "record" || s == "exists" {
					return false
				}
			}
		}
	}
	return true
}

// bearsOut re-runs the witness of a widens finding: the version in force refuses it and this version admits it.
func bearsOut(t *testing.T, f finding, draft, active string) {
	t.Helper()
	if f.Witness == nil {
		t.Fatalf("a widens finding has a witness: %+v", f)
	}
	if !admits(t, draft, f.Witness) {
		t.Fatalf("this version refuses the witness %v of its own finding %+v", f.Witness, f)
	}
	if active != "" && admits(t, active, f.Witness) {
		t.Fatalf("the version in force admits the witness %v: the finding lies %+v", f.Witness, f)
	}
}

// widensWith checks a change that must be read as a widening, with its witness borne out by both versions.
func widensWith(t *testing.T, draft, active string) finding {
	t.Helper()
	fs := checkW(t, draft, active)
	f := oneFinding(t, fs, "widens")
	if f.Severity != "blocks" || wideningOf(fs, true) != "widens" {
		t.Fatalf("%+v %s", f, wideningOf(fs, true))
	}
	bearsOut(t, f, draft, active)
	return f
}

func passes(t *testing.T, draft, active string) {
	t.Helper()
	fs := checkW(t, draft, active)
	for _, c := range []string{"widens", "may_widen", "incomplete"} {
		noFinding(t, fs, c)
	}
	if w := wideningOf(fs, true); w != "pass" && w != "narrows" {
		t.Fatalf("widening %s: %v", w, fs)
	}
}

var (
	rGet     = rowL("a", `{"action":{"eq":"get"}}`, "allow")
	rGetList = rowL("a", `{"action":{"in":["get","list"]}}`, "allow")
)

// ---- the attack list

func TestCheckWidenAReorderIsNoWidening(t *testing.T) {
	a := rowL("a", `{"action":{"eq":"get"}}`, "allow")
	b := rowL("b", `{"action":{"eq":"list"},"kind":{"eq":"person"}}`, "allow")
	d := rowL("d", `{"amount":{"gt":100}}`, "deny")
	passes(t, docW(d, b, a), docW(a, b, d))
	fs := checkW(t, docW(d, b, a), docW(a, b, d))
	if len(fs) > 0 && wideningOf(fs, true) != "pass" {
		t.Fatalf("a reorder is a pass: %v", fs)
	}
}

func TestCheckWidenAnAddedRowWidensWithAWitness(t *testing.T) {
	f := widensWith(t, docW(rGet, rowL("b", `{"action":{"eq":"list"}}`, "allow")), docW(rGet))
	if f.Witness["action"] != "list" || f.New != "orders/b" {
		t.Fatalf("%+v", f)
	}
}

func TestCheckWidenADeadRowAddedIsNoWidening(t *testing.T) {
	// one field twice in one row, no value for both: the row admits nothing
	dead := rowL("x", `{"action":{"eq":"update"},"amount":{"gt":10},"amount2":{"lt":5}}`, "allow")
	fs := checkW(t, docW(rGet, dead), docW(rGet))
	oneFinding(t, fs, "dead_row") // refused: the version is never stored, and a row that admits nothing widens nothing
	noFinding(t, fs, "widens")
}

func TestCheckWidenWhoBroadened(t *testing.T) {
	person := rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")
	agents := rowL("a", `{"action":{"eq":"get"},"kind":{"in":["person","agent"]}}`, "allow")
	f := widensWith(t, docW(agents), docW(person))
	if f.Witness["kind"] != "agent" {
		t.Fatalf("%v", f.Witness)
	}
	passes(t, docW(person), docW(agents)) // the other way narrows
	// no kind at all: every kind
	f = widensWith(t, docW(rGet), docW(person))
	if f.Witness["kind"] == "person" {
		t.Fatalf("a person is admitted by both: %v", f.Witness)
	}
}

func TestCheckWidenADenyRowRemovedOrNarrowed(t *testing.T) {
	deny := rowL("d", `{"kind":{"eq":"agent"}}`, "deny")
	f := widensWith(t, docW(rGet), docW(rGet, deny))
	if f.Witness["kind"] != "agent" || f.Old != "orders/d" {
		t.Fatalf("%+v", f)
	}
	// narrowed: the new deny row fires on the agent only with a big amount
	narrow := rowL("d", `{"kind":{"eq":"agent"},"amount":{"gt":100}}`, "deny")
	f = widensWith(t, docW(rGet, narrow), docW(rGet, deny))
	if f.Witness["kind"] != "agent" {
		t.Fatalf("%v", f.Witness)
	}
	// widened: the new deny row refuses more; kept by inclusion, no search finds a widening
	wide := rowL("d", `{"kind":{"in":["agent","system"]}}`, "deny")
	passes(t, docW(rGet, wide), docW(rGet, deny))
	passes(t, docW(rGet, deny), docW(rGet, deny))
}

func TestCheckWidenANullAmountPath(t *testing.T) {
	// the deny row of the version in force fires on a NULL amount too: swapping it for one on a required column lets the NULL through
	old := docW(rGet, rowL("d", `{"amount":{"gt":100}}`, "deny"))
	swapped := docW(rGet, rowL("d", `{"status":{"eq":"paid"}}`, "deny"))
	f := widensWith(t, swapped, old)
	if rec, _ := f.Witness["record"].(map[string]any); rec["status"] == "paid" {
		t.Fatalf("a paid order is denied by both: %v", f.Witness)
	}
	// the same deny row twice on the same nullable column is kept, so no widening
	passes(t, docW(rGet, rowL("d2", `{"amount":{"gt":100}}`, "deny")), old)
	// a row that cannot fire on a value (two cells no value meets) still fires on a NULL, so it is no stand-in for a cell that takes values
	cannot := rowL("d", `{"amount":{"lt":10},"amount2":{"gt":20}}`, "deny")
	f = widensWith(t, docW(rGet, cannot), docW(rGet, rowL("d", `{"amount":{"lt":10}}`, "deny")))
	if rec, _ := f.Witness["record"].(map[string]any); rec["amount"] == nil {
		t.Fatalf("a value below 10: %v", f.Witness)
	}
}

func TestCheckWidenAnExistsTableIsNeverAPassWhenItWidens(t *testing.T) {
	cm := `[{"key":"member","title":"Member","source":"exists","field":"membership.order_id"},{"key":"action","title":"Action","source":"$request","field":"action"}]`
	of := func(when string) string {
		return lintDoc(tbl("orders", "order", cm, `[`+rowL("m", when, "allow")+`]`))
	}
	admin := of(`{"member":{"exists":[{"field":"role","eq":"admin"}]},"action":{"eq":"get"}}`)
	any := of(`{"member":{"exists":[{"field":"role","eq":"viewer"}]},"action":{"eq":"get"}}`)
	for name, tc := range map[string]struct{ draft, active string }{"another role": {any, admin}, "no exists": {of(`{"action":{"eq":"get"}}`), admin}} {
		fs := checkW(t, tc.draft, tc.active)
		if w := wideningOf(fs, true); w != "widens" && w != "may_widen" {
			t.Fatalf("%s: widening %s in %v", name, w, fs)
		}
	}
	passes(t, admin, admin)
}

func TestCheckWidenTheNewSources(t *testing.T) {
	cases := map[string]struct {
		draft, active string
		want          func(f finding) bool
	}{
		"via": {rowL("a", `{"action":{"eq":"get"}}`, "allow"), rowL("a", `{"action":{"eq":"get"},"via":{"lacks":"bot"}}`, "allow"),
			func(f finding) bool { return f.Witness["via"] == "bot" || f.Witness["actor"] == nil }},
		"scopes": {rowL("a", `{"action":{"eq":"get"}}`, "allow"), rowL("a", `{"action":{"eq":"get"},"scopes":{"has":"orders:read"}}`, "allow"),
			func(f finding) bool {
				s, _ := f.Witness["scopes"].([]string)
				return !slices.Contains(s, "orders:read")
			}},
		"token": {rowL("a", `{"action":{"eq":"get"},"token":{"in":["access","key"]}}`, "allow"), rowL("a", `{"action":{"eq":"get"},"token":{"eq":"access"}}`, "allow"),
			func(f finding) bool { return f.Witness["token"] == "key" }},
		"present": {rowL("a", `{"action":{"eq":"get"}}`, "allow"), rowL("a", `{"action":{"eq":"get"},"present":{"eq":true}}`, "allow"),
			func(f finding) bool { return f.Witness["actor"] == nil }},
		"kind": {rowL("a", `{"action":{"eq":"get"},"kind":{"ne":"system"}}`, "allow"), rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow"),
			func(f finding) bool { return f.Witness["kind"] != "person" }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			draft, active := docW(c.draft), docW(c.active)
			fs := checkW(t, draft, active)
			f := oneFinding(t, fs, "widens")
			if !c.want(f) {
				t.Fatalf("the witness: %v", f.Witness)
			}
			bearsOut(t, f, draft, active)
			passes(t, active, draft) // the other way only narrows
		})
	}
}

func TestCheckWidenAReportedWideningNeverComesFromAnExhaustedBudget(t *testing.T) {
	old := widenBudget
	t.Cleanup(func() { widenBudget = old })
	widenBudget = 0
	fs := checkW(t, docW(rGet, rowL("b", `{"action":{"eq":"list"}}`, "allow")), docW(rGet))
	f := oneFinding(t, fs, "incomplete")
	if f.Severity != "blocks" || wideningOf(fs, true) != "incomplete" {
		t.Fatalf("%+v %s", f, wideningOf(fs, true))
	}
	// a change every row of which is covered needs no search and is a pass whatever the budget
	passes(t, docW(rGet), docW(rGetList))
	if w := wideningOf(checkW(t, docW(rGetList), docW(rGetList)), true); w != "pass" {
		t.Fatalf("an equal document: %s", w)
	}
	// a deny row the new version drops is searched too
	fs = checkW(t, docW(rGet), docW(rGet, rowL("d", `{"kind":{"eq":"agent"}}`, "deny")))
	if w := wideningOf(fs, true); w != "incomplete" {
		t.Fatalf("a dropped deny row on an exhausted budget: %s", w)
	}
}

func TestCheckWidenAnActiveVersionTheCatalogueRefusesIsIncomplete(t *testing.T) {
	bad := strings.Replace(docW(rGet), `"field":"amount"`, `"field":"nosuch"`, 1)
	fs := checkW(t, docW(rGet), bad)
	f := oneFinding(t, fs, "incomplete")
	if f.Severity != "blocks" || wideningOf(fs, true) != "incomplete" {
		t.Fatalf("%+v", f)
	}
}

func TestCheckWidenNoVersionInForceHasNothingToWiden(t *testing.T) {
	fs := checkW(t, docW(rGet, rowL("b", `{"action":{"eq":"list"}}`, "allow")), "")
	for _, c := range []string{"widens", "may_widen", "incomplete"} {
		noFinding(t, fs, c)
	}
	if w := wideningOf(fs, false); w != "pass" {
		t.Fatal(w)
	}
}

func TestCheckWidenAClosedResourceStaysClosedAndAnOpenedOneWidens(t *testing.T) {
	// the version in force has no table for orders: closed, so any allow row opens it
	other := lintDoc(tbl("tags", "tag", `[{"key":"action","title":"A","source":"$request","field":"action"}]`, `[`+rowL("t", `{"action":{"eq":"get"}}`, "allow")+`]`))
	f := widensWith(t, docW(rGet), other)
	if f.Witness["action"] != "get" {
		t.Fatalf("%v", f.Witness)
	}
}

func TestCheckWidenMaskedByAUnion(t *testing.T) {
	both := rowL("a", `{"action":{"in":["get","list"]}}`, "allow")
	dg, dl := rowL("dg", `{"action":{"eq":"get"}}`, "deny"), rowL("dl", `{"action":{"eq":"list"}}`, "deny")
	fs := checkW(t, docW(both, dg, dl), "")
	f := oneFinding(t, fs, "masked_by_union")
	if f.Severity != "refuses" || f.Witness["action"] == "" {
		t.Fatalf("%+v", f)
	}
	noFinding(t, fs, "masked")
	// one value of the allow row left open: not masked
	noFinding(t, checkW(t, docW(both, dg), ""), "masked_by_union")
	// a deny row on another column does not hold the value
	noFinding(t, checkW(t, docW(both, dg, rowL("dk", `{"kind":{"eq":"agent"}}`, "deny")), ""), "masked_by_union")
}

func TestCheckWidenTheReportIsTheSameTwice(t *testing.T) {
	draft := docW(rGet, rowL("b", `{"action":{"eq":"list"},"kind":{"in":["person","agent"]}}`, "allow"), rowL("d", `{"amount":{"gt":100}}`, "deny"))
	active := docW(rGet, rowL("d", `{"amount":{"gt":10}}`, "deny"))
	first, _ := check(catW(t), []byte(draft), []byte(active))
	want, err := reportMap(report{Findings: first, Widening: wideningOf(first, true)})
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		again, _ := check(catW(t), []byte(draft), []byte(active))
		got, _ := reportMap(report{Findings: again, Widening: wideningOf(again, true)})
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("two checks of the same change differ:\n%v\n%v", want, got)
		}
	}
}

// The most rows the bounds let a resource hold (64 conditions, two to a row: 31 rows) each way, every row overlapping the next: the search is bounded in time and memory and says what it did not
// finish (never a pass).
func TestCheckWidenAnAdversarialDocumentIsBounded(t *testing.T) {
	pick := func(i, shift int, xs ...string) string {
		var out []string
		for j, x := range xs {
			if (i*7+j*3+shift)%3 != 0 {
				out = append(out, fmt.Sprintf("%q", x))
			}
		}
		if len(out) == 0 {
			out = append(out, fmt.Sprintf("%q", xs[0]))
		}
		return strings.Join(out, ",")
	}
	build := func(shift int) string {
		var rows []string
		for i := range 31 {
			effect := "allow"
			if i%4 == 3 {
				effect = "deny"
			}
			var when string // one cell a row: a resource holds at most 64 conditions
			switch i % 4 {
			case 0:
				when = `{"action":{"in":[` + pick(i, shift, "get", "list", "create", "update", "patch", "delete", "pay") + `]}}`
			case 1:
				when = `{"kind":{"in":[` + pick(i, shift, "person", "agent", "system") + `]}}`
			case 2:
				when = `{"token":{"in":[` + pick(i, shift, "session", "access", "key", "oauth", "delegation") + `]}}`
			default:
				when = fmt.Sprintf(`{"scopes":{"has":%q}}`, []string{"orders:pay", "orders:read"}[i/4%2])
			}
			rows = append(rows, rowL(fmt.Sprintf("r%d", i), when, effect))
		}
		return docW(rows...)
	}
	draft, active := build(1), build(0)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	fs, _ := check(catW(t), []byte(draft), []byte(active))
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	alloc := (after.TotalAlloc - before.TotalAlloc) >> 20
	if ofCode(fs, "invalid") != nil || ofCode(fs, "limit") != nil {
		b, _ := json.Marshal(fs)
		t.Fatalf("the document is valid: %s", b)
	}
	t.Logf("%d findings, widening %s, %v, %d MB", len(fs), wideningOf(fs, true), took, alloc)
	if took > 5*time.Second || alloc > 400 {
		t.Fatalf("took %v, allocated %d MB", took, alloc)
	}
	for _, f := range ofCode(fs, "widens") { // whatever the search says, a witness it gives is borne out
		bearsOut(t, f, draft, active)
	}
}

// ---- the class of a change is read from the report

func TestCheckWidenClassifyReadsTheReport(t *testing.T) {
	active := []byte(docW(rGet))
	narrower := mustJSON(t, docW(rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")))
	wider := mustJSON(t, docW(rGetList))
	rep := func(draft any) map[string]any {
		b, _ := json.Marshal(draft)
		fs, _ := check(catW(t), b, active)
		m, err := reportMap(report{Findings: fs, Widening: wideningOf(fs, true)})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if got := classify(active, narrower, rep(narrower)); got != "narrows" {
		t.Fatalf("a change the check proves no wider: %s", got)
	}
	if got := classify(active, wider, rep(wider)); got != "widens" {
		t.Fatalf("a widening: %s", got)
	}
	if got := classify(active, narrower, nil); got != "widens" {
		t.Fatalf("no report proves nothing: %s", got)
	}
	// a forged report that says pass but holds a finding that widens
	forged := rep(wider)
	forged["widening"] = "pass"
	if got := classify(active, wider, forged); got != "widens" {
		t.Fatalf("a finding that widens beats the field: %s", got)
	}
	// a report with no list of findings
	if got := classify(active, narrower, map[string]any{"widening": "pass"}); got != "widens" {
		t.Fatalf("a report with no findings list: %s", got)
	}
	// the equal document is ordinary, a changed meta row is meta, whatever the report
	if got := classify(active, mustJSON(t, docW(rGet)), nil); got != "ordinary" {
		t.Fatalf("an equal document: %s", got)
	}
	m2 := strings.Replace(docW(rGet), `"widens":{"need":1`, `"widens":{"need":2`, 1)
	if m2 == docW(rGet) {
		t.Fatal("the meta text changed")
	}
	if got := classify(active, mustJSON(t, m2), rep(mustJSON(t, m2))); got != "meta" {
		t.Fatalf("need 2 for 1 is a meta change: %s", got)
	}
}

// A report made against another version in force, or none, is not read: the activation of a narrowing fails closed to "widens".
func TestCheckWidenAStaleOrAbsentReportIsNotRead(t *testing.T) {
	active := []byte(docW(rGet))
	narrower := mustJSON(t, docW(rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")))
	good := map[string]any{"active": "v1", "widening": "pass", "findings": []any{}}
	st := &state{activeID: "v1"}
	if reportFor(map[string]any{"report": good}, st) == nil {
		t.Fatal("the report of this version in force was dropped")
	}
	for name, v := range map[string]map[string]any{
		"stale":   {"report": good},
		"absent":  {},
		"no list": {"report": map[string]any{"active": "v2", "widening": "pass"}},
	} {
		if got := classify(active, narrower, reportFor(v, &state{activeID: "v2"})); got != "widens" {
			t.Fatalf("%s report: %s", name, got)
		}
	}
}

// The budget measured on documents of 6 to 12 rows with cells on the request, the record, the token and the chain: the smallest widening
// budget at which the search of the change finishes (never "incomplete"). Logged, and held under the limit.
func TestCheckWidenTheBudgetSuffices(t *testing.T) {
	base := []string{
		rowL("own", `{"creator":{"eq":{"ref":"$actor.id"}}}`, "allow"),
		rowL("read", `{"action":{"in":["get","list"]},"kind":{"in":["person","agent"]}}`, "allow"),
		rowL("pay", `{"action":{"eq":"pay"},"kind":{"eq":"person"},"token":{"in":["session","access"]}}`, "allow"),
		rowL("small", `{"action":{"in":["update","patch"]},"amount":{"between":[0,500]}}`, "allow"),
		rowL("bots", `{"action":{"eq":"get"},"scopes":{"has":"orders:read"}}`, "allow"),
		rowL("no-agent-pay", `{"action":{"eq":"pay"},"via":{"has":"bot"}}`, "deny"),
		rowL("big", `{"amount":{"gt":10000}}`, "deny"),
		rowL("four-eyes", `{"action":{"eq":"pay"},"writers":{"includes_actor":true}}`, "deny"),
	}
	cases := map[string][]string{
		"one row added":    append(slices.Clone(base), rowL("x", `{"action":{"eq":"delete"},"kind":{"eq":"person"}}`, "allow")),
		"a deny narrowed":  append(slices.Clone(base[:6]), rowL("big", `{"amount":{"gt":20000}}`, "deny"), base[7]),
		"a deny dropped":   base[:7],
		"who broadened":    append(slices.Clone(base[:1]), append([]string{rowL("read", `{"action":{"in":["get","list"]},"kind":{"ne":"system"}}`, "allow")}, base[2:]...)...),
		"a reorder":        slices.Concat(base[5:], base[:5]),
		"12 rows, 4 added": append(slices.Clone(base), rowL("x1", `{"action":{"eq":"delete"}}`, "allow"), rowL("x2", `{"token":{"eq":"key"}}`, "allow"), rowL("x3", `{"via":{"lacks":"bot"},"action":{"eq":"create"}}`, "allow"), rowL("x4", `{"present":{"eq":false}}`, "deny")),
	}
	old := widenBudget
	t.Cleanup(func() { widenBudget = old })
	for name, rows := range cases {
		need := func(b int) bool {
			widenBudget = b
			fs, _ := check(catW(t), []byte(docW(rows...)), []byte(docW(base...)))
			noFinding(t, fs, "invalid")
			noFinding(t, fs, "limit")
			return len(ofCode(fs, "incomplete")) == 0
		}
		if !need(widenSteps) {
			t.Errorf("%s: incomplete at %d steps", name, widenSteps)
			continue
		}
		lo, hi := 0, widenSteps
		for hi-lo > 100 {
			if mid := (lo + hi) / 2; need(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		t.Logf("%s: finishes within %d steps", name, hi)
	}
}

// ---- what the search tries, and what it need not search

// colsS is the columns of the tests of what the search tries: the request, the actor, the token and two columns on the scopes.
const colsS = `[
 {"key":"action","title":"Action","source":"$request","field":"action"},
 {"key":"kind","title":"Kind","source":"$request","field":"kind"},
 {"key":"creator","title":"Created by","source":"record","field":"created_by"},
 {"key":"amount","title":"Amount","source":"record","field":"amount"},
 {"key":"scopes","title":"Scopes","source":"$request","field":"scopes"},
 {"key":"scopes2","title":"Scopes again","source":"$request","field":"scopes"},
 {"key":"anonymous","title":"Anonymous","source":"$request","field":"anonymous"},
 {"key":"present","title":"Present","source":"$actor","field":"present"}]`

func docS(rows ...string) string {
	return lintDoc(tbl("orders", "order", colsS, "["+strings.Join(rows, ",")+"]"))
}

// rowM is a row with more than a when and an effect, such as `"mode":"audit"` or `"disabled":true`.
func rowM(key, when, effect, more string) string {
	return fmt.Sprintf(`{"key":%q,"title":"R","when":%s,"effect":%q,%s}`, key, when, effect, more)
}

// docAuditTable is the document of one table whose mode is audit: its rows decide nothing.
func docAuditTable(rows ...string) string {
	return lintDoc(strings.Replace(tbl("orders", "order", colsW, "["+strings.Join(rows, ",")+"]"), `"title":"T"`, `"title":"T","mode":"audit"`, 1))
}

func TestCheckWidenMergingOrSplittingRowsOfPlainCellsIsNoWidening(t *testing.T) {
	person := rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")
	agent := rowL("b", `{"action":{"eq":"get"},"kind":{"eq":"agent"}}`, "allow")
	both := rowL("a", `{"action":{"eq":"get"},"kind":{"in":["person","agent"]}}`, "allow")
	passes(t, docS(both), docS(person, agent)) // two rows into one: the union of the rows covers it
	passes(t, docS(person, agent), docS(both)) // and the other way
	denyBoth := rowL("d", `{"kind":{"in":["agent","service"]}}`, "deny")
	passes(t, docS(rGet, rowL("d1", `{"kind":{"eq":"agent"}}`, "deny"), rowL("d2", `{"kind":{"eq":"service"}}`, "deny")), docS(rGet, denyBoth))
	passes(t, docS(rGet, denyBoth), docS(rGet, rowL("d1", `{"kind":{"eq":"agent"}}`, "deny"), rowL("d2", `{"kind":{"eq":"service"}}`, "deny")))
	// a genuine widening in the same shape still is one
	widensWith(t, docS(rowL("a", `{"action":{"eq":"get"},"kind":{"in":["person","agent","service"]}}`, "allow")), docS(person, agent))
	widensWith(t, docS(rGet, rowL("d1", `{"kind":{"eq":"agent"}}`, "deny")), docS(rGet, denyBoth))
}

func TestCheckWidenACellThatIsNotPlainKeepsTheMayWiden(t *testing.T) {
	// two rows with the creator compared with the actor: the grid does not hold every class of a reference, so a merge is not proved
	own := rowL("a", `{"action":{"eq":"get"},"creator":{"eq":{"ref":"$actor.id"}},"kind":{"eq":"person"}}`, "allow")
	own2 := rowL("b", `{"action":{"eq":"get"},"creator":{"eq":{"ref":"$actor.id"}},"kind":{"eq":"agent"}}`, "allow")
	merged := rowL("a", `{"action":{"eq":"get"},"creator":{"eq":{"ref":"$actor.id"}},"kind":{"in":["person","agent"]}}`, "allow")
	fs := checkW(t, docS(merged), docS(own, own2))
	oneFinding(t, fs, "may_widen")
	if wideningOf(fs, true) != "may_widen" {
		t.Fatalf("%s", wideningOf(fs, true))
	}
}

func TestCheckWidenARemovedDenyWithNoAllowRowLeftToOpenItSearchesNothing(t *testing.T) {
	active := docS(rGet, rowL("d1", `{"kind":{"eq":"agent"}}`, "deny"), rowL("d2", `{"amount":{"gt":100}}`, "deny"))
	draft := docS(rowM("d1", `{"kind":{"eq":"agent"}}`, "deny", `"mode":"audit"`)) // no allow row: this version admits nothing
	fs := checkW(t, draft, active)
	for _, c := range []string{"widens", "may_widen", "incomplete"} {
		noFinding(t, fs, c)
	}
	// an allow row that cannot fire together with the removed deny row opens nothing of it either
	passes(t, docS(rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")), docS(rGet, rowL("d1", `{"kind":{"eq":"agent"}}`, "deny")))
}

func TestCheckWidenTheScopesTriedAreEmptyEachCombinationAndAll(t *testing.T) {
	allow := rowL("a", `{"action":{"eq":"get"},"scopes":{"has":"orders:pay"}}`, "allow")
	old := docS(allow, rowL("d", `{"scopes":{"has":"orders:read"}}`, "deny"))
	// the new deny row needs a third scope as well: the request that holds pay and read, and not that one, is let in
	draft := docS(allow, rowL("d", `{"scopes":{"has":"orders:read"},"scopes2":{"has":"orders:create"}}`, "deny"))
	f := widensWith(t, draft, old)
	if got, _ := f.Witness["scopes"].([]string); !slices.Equal(got, []string{"orders:pay", "orders:read"}) {
		t.Fatalf("the witness holds %v", f.Witness)
	}
	// a set column also takes the empty set: a deny row on lacks that no scope-less request meets
	empty := docS(rowL("a", `{"action":{"eq":"get"},"scopes":{"lacks":"orders:read"}}`, "allow"))
	widensWith(t, empty, docS(rowL("a", `{"action":{"eq":"get"},"scopes":{"has":"orders:pay"}}`, "allow")))
}

func TestCheckWidenAWitnessCarriesAKindOfTheCatalogueAndTheNoSignInRequestIsACandidate(t *testing.T) {
	// no cell reads the kind: the witness still names a kind a caller can have
	f := widensWith(t, docS(rGetList), docS(rGet))
	if k, ok := f.Witness["kind"].(string); ok && !slices.Contains(Kinds, k) {
		t.Fatalf("the witness has the kind %q, which no request carries: %v", k, f.Witness)
	}
	// the one request this version admits and the version in force refuses is the one with no actor that is not the visitor
	old := docS(rowL("a", `{"action":{"eq":"get"},"present":{"eq":true}}`, "allow"))
	draft := docS(rowL("a", `{"action":{"eq":"get"},"anonymous":{"eq":false}}`, "allow"))
	f = widensWith(t, draft, old)
	if f.Witness["actor"] != nil || f.Witness["anonymous"] != nil {
		t.Fatalf("the witness is no request with no sign-in: %v", f.Witness)
	}
	passes(t, old, draft) // the other way only narrows
}

func TestCheckWidenEnforceToAuditWidens(t *testing.T) {
	deny := rowL("d", `{"kind":{"eq":"agent"}}`, "deny")
	active := docW(rGet, deny)
	for name, draft := range map[string]string{
		"the row is audit":   docW(rGet, rowM("d", `{"kind":{"eq":"agent"}}`, "deny", `"mode":"audit"`)),
		"the table is audit": docAuditTable(rGet, deny),
		"the deny is off":    docW(rGet, rowM("d", `{"kind":{"eq":"agent"}}`, "deny", `"disabled":true`)),
	} {
		t.Run(name, func(t *testing.T) {
			f := widensWith(t, draft, active)
			if f.Witness["kind"] != "agent" {
				t.Fatalf("%v", f.Witness)
			}
			passes(t, active, draft) // the reverse only narrows
		})
	}
}

// advDoc is a document whose search cannot finish: every allow row holds a list of n creators and a list of n updaters. The version in force
// says the same with the lists cut in halves (four rows for one), so no row of this version is covered by one row of it and no widening is
// there to find: the walk runs to the end of the budget.
func advDoc(split bool, n int) string {
	list := func(prefix string, block, from, to int) string {
		var out []string
		for i := from; i < to; i++ {
			out = append(out, fmt.Sprintf("%q", fmt.Sprintf("%s%d-%d", prefix, block, i)))
		}
		return strings.Join(out, ",")
	}
	var rows []string
	for i := range 6 {
		if !split {
			rows = append(rows, rowL(fmt.Sprintf("r%d", i), fmt.Sprintf(`{"creator":{"in":[%s]},"updater":{"in":[%s]}}`, list("u", i, 0, n), list("c", i, 0, n)), "allow"))
			continue
		}
		for h := range 4 {
			rows = append(rows, rowL(fmt.Sprintf("r%d-%d", i, h), fmt.Sprintf(`{"creator":{"in":[%s]},"updater":{"in":[%s]}}`, list("u", i, h/2*n/2, (h/2+1)*n/2), list("c", i, h%2*n/2, (h%2+1)*n/2)), "allow"))
		}
	}
	cols := `[{"key":"action","title":"Action","source":"$request","field":"action"},
 {"key":"creator","title":"Created by","source":"record","field":"created_by"},
 {"key":"updater","title":"Updated by","source":"record","field":"updated_by"}]`
	return lintDoc(tbl("orders", "order", cols, "["+strings.Join(rows, ",")+"]"))
}

// The search is driven to the end of its budget: it says it did not finish (never a pass), in bounded time and memory.
func TestCheckWidenAnAdversarialSearchRunsOutOfItsBudgetInBoundedTimeAndMemory(t *testing.T) {
	draft, active := advDoc(false, 200), advDoc(true, 200)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	fs, _ := check(catW(t), []byte(draft), []byte(active))
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	alloc := (after.TotalAlloc - before.TotalAlloc) >> 20
	noFinding(t, fs, "invalid")
	noFinding(t, fs, "limit")
	t.Logf("%d findings, widening %s, %v, %d MB", len(fs), wideningOf(fs, true), took, alloc)
	if w := wideningOf(fs, true); w != "incomplete" {
		t.Fatalf("a search that ran out of its budget says %s", w)
	}
	if took > 5*time.Second || alloc > 400 {
		t.Fatalf("took %v, allocated %d MB", took, alloc)
	}
}

// ---- $actor.direct and an exists that reads the record

// colsD is the golden columns with the ones the direct tests read: whether the actor acts through no agent, and whether one is present.
var colsD = strings.Replace(cols, `{"key":"writers"`, `{"key":"present","title":"Present","source":"$actor","field":"present"},
 {"key":"direct","title":"Direct","source":"$actor","field":"direct"},
 {"key":"writers"`, 1)

func docD(rows ...string) string {
	return lintDoc(tbl("orders", "order", colsD, "["+strings.Join(rows, ",")+"]"))
}

func TestCheckWidenAWideningVisibleOnlyThroughDirectIsFound(t *testing.T) {
	docW := docD
	direct := rowL("a", `{"action":{"eq":"get"},"present":{"eq":true},"direct":{"eq":true}}`, "allow")
	any := rowL("a", `{"action":{"eq":"get"},"present":{"eq":true}}`, "allow")
	f := widensWith(t, docW(any), docW(direct))
	if f.Witness["via"] == nil || f.Witness["actor"] == nil {
		t.Fatalf("only a request that acts through an agent is admitted by this version alone: %v", f.Witness)
	}
	passes(t, docW(direct), docW(any)) // the other way narrows
	passes(t, docW(direct), docW(direct))
	// a row of the agents only: a direct request is what it newly admits
	agents := rowL("a", `{"action":{"eq":"get"},"present":{"eq":true},"direct":{"eq":false}}`, "allow")
	f = widensWith(t, docW(any), docW(agents))
	if f.Witness["via"] != nil {
		t.Fatalf("a direct request is the widening: %v", f.Witness)
	}
	// a deny of the agents removed
	deny := rowL("d", `{"direct":{"eq":false}}`, "deny")
	f = widensWith(t, docW(any), docW(any, deny))
	if f.Witness["via"] == nil {
		t.Fatalf("the removed deny refused the agents: %v", f.Witness)
	}
}

func TestCheckWidenTheGridTriesDirectTrueFalseAndNull(t *testing.T) {
	d := docD(rowL("a", `{"action":{"eq":"get"},"direct":{"eq":false}}`, "allow"))
	doc, err := ParseDocument([]byte(d))
	if err != nil {
		t.Fatal(err)
	}
	s := newRuleSet(catW(t), doc, "order")
	b := newBase([]*ruleSet{s}, nil, func(int) {})
	i, ok := b.index["$actor|direct"]
	if !ok {
		t.Fatal("no column for $actor.direct")
	}
	var null, yes, no bool
	for _, v := range b.keys[i].base {
		switch v {
		case nil:
			null = true
		case true:
			yes = true
		case false:
			no = true
		}
	}
	if !null || !yes || !no {
		t.Fatalf("the values tried: %v", b.keys[i].base)
	}
}

// colsX reads the membership of the record asked with no join: its conditions name the record by a reference.
const colsX = `[{"key":"member","title":"Member","source":"exists","field":"membership"},{"key":"action","title":"Action","source":"$request","field":"action"}]`

func TestCheckWidenAnExistsThatReadsTheRecordIsNeverAPassOrANarrowing(t *testing.T) {
	of := func(when string) string {
		return lintDoc(tbl("orders", "order", colsX, `[`+rowL("m", when, "allow")+`]`))
	}
	byRef := of(`{"member":{"exists":[{"field":"role","eq":{"ref":"$record.note"}}]},"action":{"eq":"get"}}`)
	byConst := of(`{"member":{"exists":[{"field":"role","eq":"admin"}]},"action":{"eq":"get"}}`)
	other := of(`{"member":{"exists":[{"field":"role","eq":{"ref":"$record.note"}},{"field":"role","eq":"admin"}]},"action":{"eq":"get"}}`)
	none := of(`{"action":{"eq":"get"}}`)
	for name, tc := range map[string]struct{ draft, active string }{
		"const to ref": {byRef, byConst}, "ref to const": {byConst, byRef}, "one more condition": {other, byRef}, "fewer conditions": {byRef, other},
		"the exists removed": {none, byRef},
	} {
		fs := checkW(t, tc.draft, tc.active)
		if w := wideningOf(fs, true); w != "widens" && w != "may_widen" {
			t.Errorf("%s: widening %s, never pass or narrows: %v", name, w, fs)
		}
	}
	passes(t, byRef, byRef)
}
