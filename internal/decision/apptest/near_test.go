// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/model"
)

// Bin holds stock, Sale is a sale that needs some (18.41: say which condition refused).
type Bin struct{ z0.Schema }

func (Bin) Fields() []z0.Field { return []z0.Field{z0.Int("onhand")} }

type Sale struct{ z0.Schema }

func (Sale) Fields() []z0.Field {
	return []z0.Field{z0.Int("qty"), z0.Int("price"), z0.String("note").Optional()}
}

// The table of Sale: row 0 shows qty and note, row 1 lets a sale be made when a bin has stock, the price is low and the quantity is
// positive (the conjuncts 1 to 3 of its all), row 2 refuses a price past 1000.
const saleRows = `{"key":"read","when":` + `{"field":"$request.action","in":["get","list"]}` + `,"then":{"effect":"allow","fields":["qty","note"]}},` +
	`{"key":"sell","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$input.stock","gte":1},{"field":"price","lte":100},{"field":"qty","gte":1}]},"then":{"effect":"allow"}},` +
	`{"key":"no-big","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"price","gt":1000}]},"then":{"effect":"deny"}}`

const saleInputs = `[{"name":"stock","value":{"count":{"resource":"bin","where":{"field":"onhand","gt":0}}}}]`

// Bins are listed whole by ann; bob and cal list only the bins with a count (a scope).
var binRows = row("ann-lists", "allow", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"$actor.id","eq":"ann"}]}`) + "," +
	row("others-scoped", "allow", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"$actor.id","ne":"ann"},{"field":"onhand","gte":0}]}`)

// everyone but cal may get a version of a table.
var versionRows = row("not-cal", "allow", `{"all":[`+actionIn(versionActions)+`,{"field":"$actor.id","ne":"cal"}]}`)

// whySpy keeps the reasons the table of Sale gave, and how many reads it made for each caller to judge them.
type whySpy struct {
	mu    sync.Mutex
	whys  []*model.Why
	reads map[string]int
}

func (s *whySpy) last() *model.Why {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.whys) == 0 {
		return nil
	}
	return s.whys[len(s.whys)-1]
}

// nearWorld is an app of Refund (the engine's tables), Bin and Sale under the judge, with the tables of those two in force.
type nearWorld struct {
	ruledApp
	spy *whySpy
}

func newNear(t *testing.T) nearWorld { t.Helper(); return newNearOf(t, saleInputs, saleRows) }

// newNearOf is newNear with the inputs and the rows of the table of Sale given.
func newNearOf(t *testing.T, inputs, rows string) nearWorld {
	t.Helper()
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}, Bin{}, Sale{}, Pinbox{}})
	if err != nil {
		t.Fatal(err)
	}
	open, ask, spy := &atomic.Bool{}, &atomic.Pointer[func(context.Context)]{}, &whySpy{reads: map[string]int{}}
	around := func(resource string, rule model.JudgeFunc) model.JudgeFunc {
		return func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
			if open.Load() {
				return model.Allow(), nil
			}
			d, err := rule(ctx, rd, req)
			if resource != "sale" || err != nil {
				return d, err
			}
			who := model.ActorFrom(ctx).ID
			if w := d.Why; w != nil {
				spy.mu.Lock()
				spy.whys = append(spy.whys, w)
				spy.mu.Unlock()
			}
			if told := d.Told; told != nil {
				d.Told = func(holds func(model.Cond) (bool, error)) (model.Verdict, error) {
					counted := func(c model.Cond) (bool, error) {
						spy.mu.Lock()
						spy.reads[who]++
						spy.mu.Unlock()
						return holds(c)
					}
					w, err := told(counted)
					if wy := w.Why; err == nil && wy != nil {
						spy.mu.Lock()
						spy.whys = append(spy.whys, wy)
						spy.mu.Unlock()
					}
					return w, err
				}
			}
			return d, err
		}
	}
	opts = append(opts, z0.WithAuth(aud, verify, "https://idp.test"))
	app, j, err := assembleAround(around, schemas, append(opts, pgFor(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	a := ruledApp{decisionsAPI{t, ts.URL}, j, open, ask}
	a.govern(permTable("", versionRows))
	open.Store(true)
	for _, r := range []struct{ resource, inputs, rows string }{{"bin", "", binRows}, {"sale", inputs, rows}} {
		d := a.decision(r.resource+"-access", r.resource)
		a.activate(200, a.draft(d, "seed", permTable(r.inputs, r.rows)))
	}
	open.Store(false)
	return nearWorld{a, spy}
}

// sell asks tok to create a sale and returns the reason the table of Sale gave (nil when none): the fields are the sale's.
func (w nearWorld) sell(tok string, qty, price int) *model.Why {
	w.t.Helper()
	body := `{"qty":` + strconv.Itoa(qty) + `,"price":` + strconv.Itoa(price) + `,"note":"x"}`
	w.spy.mu.Lock()
	w.spy.whys = nil
	w.spy.mu.Unlock()
	if code, got, _ := send(w.t, tok, http.MethodPost, w.url+"/sales", body); code != http.StatusForbidden {
		w.t.Fatalf("%s sells: %d, want 403: %s", tok, code, got)
	}
	return w.spy.last()
}

func pointers(n *model.Near) []string {
	var out []string
	for _, f := range n.Failed {
		out = append(out, f.Pointer)
	}
	return out
}

// near_names_what_the_caller_can_compute: R1 (stock named for a caller who lists all of it), R2 (not for one whose list is a scope), R3 (a
// field the get mask hides is not named), R4 (a caller who may not get the version is told nothing and no read is made for it), R6 (a deny row
// that fires is named alone), R9 (row and code stay).
func TestNearNamesWhatTheCallerCanCompute(t *testing.T) {
	t.Parallel()
	w := newNear(t)
	// ann: the stock count (conjunct 1) is not met and she lists every bin; the price (2) is a field the get mask hides from her (it lists
	// qty and note); the quantity (3) is shown. The version of the table is hers to get.
	why := w.sell("ann", 0, 500)
	if why == nil || why.Near == nil {
		t.Fatalf("ann: a refusal by the allow rows names the row nearest: %+v", why)
	}
	if why.Row != "default" || why.Code != model.CodeForbidden { // R9: row and code are what they were
		t.Errorf("ann: the row stays default and the code forbidden: %+v", why)
	}
	if want := []string{"/rows/1/when/all/1", "/rows/1/when/all/3"}; why.Near.Row != "sell" || !slices.Equal(pointers(why.Near), want) || why.Near.Version == "" {
		t.Errorf("ann: near %+v, want the row sell at %v (R1: the stock, R3: not the price)", why.Near, want)
	}
	// bob: his list of bins is a scope, so the stock conjunct is left out (R2); the rest as for ann
	why = w.sell("bob", 0, 500)
	if want := []string{"/rows/1/when/all/3"}; why == nil || why.Near == nil || why.Near.Row != "sell" || !slices.Equal(pointers(why.Near), want) {
		t.Errorf("bob: want the row sell at %v only (R2: a filtered list says nothing of the stock), got %+v", want, why)
	}
	// cal may not get the version of the table: nothing is named (R4), and nothing is read to find out
	why = w.sell("cal", 0, 500)
	if why == nil || why.Near != nil || why.Row != "default" {
		t.Errorf("cal: want today's answer with no near, got %+v", why)
	}
	w.spy.mu.Lock()
	cal, ann := w.spy.reads["cal"], w.spy.reads["ann"]
	w.spy.mu.Unlock()
	// the refusal alone judges the deny row no-big and the allow row sell, two reads each (a row is true, else its negation); naming
	// the conjuncts is more, and only for the caller who may be told
	if cal != 4 || ann <= cal {
		t.Errorf("reads of the record: cal %d, ann %d: a caller who is told nothing makes the 4 reads of the refusal, ann those and the conjuncts", cal, ann)
	}
	// R6: a deny row that fires names itself and no near
	if why = w.sell("ann", 1, 5000); why == nil || why.Row != "no-big" || why.Near != nil {
		t.Errorf("a deny row names itself alone, got %+v", why)
	}
}

// 18.41 L2: the direct path (a patch of a stored record, judged on the stored row) names the nearest row for a caller who may get the
// version of the table, and for nobody else: gate 1 comes before the naming there too. The reads count holds the order: a caller who may not
// get the version makes only the reads of the refusal itself, so cal's count is red when nearest runs before gate 1 (it would read the conjuncts).
func TestNearOnAPatchOfAStoredRecord(t *testing.T) {
	t.Parallel()
	edit := `{"key":"edit","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"qty","gte":5}]},"then":{"effect":"allow"}}`
	w := newNearOf(t, "", readRow+","+edit)
	id, etag := w.sale(1, 500)
	refused := func(who string) (map[string]any, int) { // the reason's body and the reads of the record this one patch made
		t.Helper()
		w.spy.mu.Lock()
		before := w.spy.reads[who]
		w.spy.mu.Unlock()
		code, got, _ := send(t, who, http.MethodPatch, w.url+"/sales/"+id, `{"qty":2}`, "If-Match", etag)
		var p map[string]any
		if code != http.StatusForbidden || json.Unmarshal([]byte(got), &p) != nil {
			t.Fatalf("%s patches: %d %s, want a 403", who, code, got)
		}
		w.spy.mu.Lock()
		defer w.spy.mu.Unlock()
		return p, w.spy.reads[who] - before
	}
	p, annReads := refused("ann")
	near, _ := p["near"].(map[string]any)
	if failed, _ := near["failed"].([]any); near == nil || near["row"] != "edit" || !slices.Equal(failed, []any{"/rows/1/when/all/1"}) {
		t.Errorf("ann: near %v, want the row edit at /rows/1/when/all/1", near)
	}
	p, calReads := refused("cal")
	if p["near"] != nil || p["row"] != "default" {
		t.Errorf("cal may not get the version: want today's answer with no near, got %v", p)
	}
	// the refusal alone judges the allow row edit, two reads (a row is true, else its negation); naming its conjuncts is more, and only for the caller who may be told
	if calReads != 2 || annReads <= calReads {
		t.Errorf("reads of the record: cal %d, ann %d: cal makes the 2 reads of the refusal, ann those and the conjuncts", calReads, annReads)
	}
}

// problemOf posts body to path as tok and returns the status, the problem it answers with and its text.
func (w nearWorld) problemOf(tok, path, body string) (int, map[string]any, string) {
	w.t.Helper()
	code, got, _ := send(w.t, tok, http.MethodPost, w.url+path, body)
	var p map[string]any
	_ = json.Unmarshal([]byte(got), &p)
	return code, p, got
}

const saleBody = `{"qty":0,"price":500,"note":"x"}`

// priceValue is the price of saleBody as a JSON value (a number or a string), not as digits inside an id.
var priceValue = regexp.MustCompile(`[:\[,]\s*"?500"?\s*[,}\]]`)

// TestNearIsOnTheWire: R9 (the code and the row are what they were), R5 (a visitor is told nothing), R8 (the 403 of a batch and the
// answer of /mcp carry it, at the top level of the problem).
func TestNearIsOnTheWire(t *testing.T) {
	t.Parallel()
	w := newNear(t)
	want := []any{"/rows/1/when/all/1", "/rows/1/when/all/3"}
	check := func(who string, status int, p map[string]any, body string) {
		t.Helper()
		near, _ := p["near"].(map[string]any)
		if status != http.StatusForbidden || p["code"] != model.CodeForbidden || p["row"] != "default" || p["decision"] != "sale-access" || near == nil {
			t.Fatalf("%s: %d %s, want a 403 forbidden of the row default with a near", who, status, body)
		}
		if near["row"] != "sell" || near["version_id"] == "" || !slices.Equal(near["failed"].([]any), want) {
			t.Errorf("%s: near %v, want the row sell at %v", who, near, want)
		}
		if strings.Contains(body, "onhand") || priceValue.MatchString(body) { // no value is ever sent (a UUID of the body may hold the digits 500)
			t.Errorf("%s: the answer holds a value or a field of the data: %s", who, body)
		}
	}
	status, p, body := w.problemOf("ann", "/sales", saleBody)
	check("create", status, p, body)

	// R5: a visitor has no token: 401, no near
	if status, p, body = w.problemOf("", "/sales", saleBody); status != http.StatusUnauthorized || p["near"] != nil || strings.Contains(body, "near") {
		t.Errorf("a visitor: %d %s, want 401 with no near", status, body)
	}

	// R8: the batch, and /mcp (which returns the same body as text)
	batch := `{"operations":[{"resource":"sales","op":"create","body":` + saleBody + `}]}`
	status, p, body = w.problemOf("ann", "/batch", batch)
	check("batch", status, p, body)
	args := `{"href":"","control":"batch","input":{"dry_run":true,"operations":[{"resource":"sales","op":"create","body":` + saleBody + `}]}}`
	out := mcpCall(t, w.url, "ann", "run", args)
	if !strings.Contains(out, `\"near\":{`) || !strings.Contains(out, `\"/rows/1/when/all/1\"`) || !strings.Contains(out, `\"row\":\"default\"`) {
		t.Errorf("/mcp: the refusal the AI reads has no near: %s", out)
	}
}

// readRow shows ann qty and note of a sale, never its price.
const readRow = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["qty","note"]}}`

// sale makes a sale while the app is open and returns its id and ETag.
func (w nearWorld) sale(qty, price int) (string, string) {
	w.t.Helper()
	w.open.Store(true)
	defer w.open.Store(false)
	code, got, h := send(w.t, "ann", http.MethodPost, w.url+"/sales", `{"qty":`+strconv.Itoa(qty)+`,"price":`+strconv.Itoa(price)+`,"note":"x"}`)
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil || code != http.StatusCreated && code != http.StatusOK {
		w.t.Fatalf("create %d %s", code, got)
	}
	return m["id"].(string), h.Get("ETag")
}

// tableOf puts rows in force as the permission table of resource, while the app is open.
func (w nearWorld) tableOf(resource, rows string) {
	w.t.Helper()
	w.open.Store(true)
	defer w.open.Store(false)
	w.activate(200, w.draft(w.decision(resource+"-access", resource), "seed", permTable("", rows)))
}

// Pinbox keeps a pin no answer holds (a Secret is cut by z0 from every answer, not by the table's mask).
type Pinbox struct{ z0.Schema }

func (Pinbox) Fields() []z0.Field {
	return []z0.Field{z0.String("pin").Secret(), z0.Int("qty"), z0.String("note").Optional()}
}

const (
	patchIs    = `{"field":"$request.action","eq":"patch"}`
	readAll    = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`
	qtyAtLeast = `{"field":"qty","gte":100}`
)

// TestNearIsNoOracle is the rule of near (docs/policy-reference.md): near is a function of what the 403 says without it (code, decision, row,
// step-up) and of the told facts. Each case is a table, a caller (ann) and a write, with two stored records that differ only in a value ann
// cannot see (a masked field or a Secret); the whole 403 must be byte-identical for both, near included. H1 to H5 are the reviewer's cases
// of 18.41.
func TestNearIsNoOracle(t *testing.T) {
	t.Parallel()
	sale := func(price int) string { return `{"qty":1,"price":` + strconv.Itoa(price) + `,"note":"x"}` }
	pin := func(pin string) string { return `{"pin":"` + pin + `","qty":1,"note":"x"}` }
	for _, c := range []struct {
		name, resource, path, rows string
		records                    [2]string
		patch                      string
		has                        string // a text the body holds, when the case also pins what near says
	}{
		{"H1 presence by a hidden $old field", "sale", "/sales",
			readRow + `,{"key":"edit","when":{"all":[` + patchIs + `,{"field":"$old.price","lte":100},` + qtyAtLeast + `]},"then":{"effect":"allow"}}`,
			[2]string{sale(500), sale(50)}, `{"note":"y"}`, `"row":"edit"`},
		{"H2 row chosen by a hidden field", "sale", "/sales",
			readRow + `,{"key":"row-a","when":{"all":[` + patchIs + `,{"field":"price","lte":100},` + qtyAtLeast + `,{"field":"note","eq":"zz"}]},"then":{"effect":"allow"}}` +
				`,{"key":"row-b","when":{"all":[` + patchIs + `,` + qtyAtLeast + `,{"field":"note","eq":"zz"}]},"then":{"effect":"allow"}}`,
			[2]string{sale(500), sale(50)}, `{"note":"y"}`, `"row":"row-a"`},
		{"H3 candidates by whether a hidden field changed", "sale", "/sales",
			readRow + `,{"key":"row-c","when":{"all":[` + patchIs + `,` + qtyAtLeast + `]},"then":{"effect":"allow","fields":["note"]}}`,
			[2]string{sale(100), sale(500)}, `{"price":100}`, ""},
		{"H4 a Secret field", "pinbox", "/pinboxes",
			readAll + `,{"key":"edit","when":{"all":[` + patchIs + `,` + qtyAtLeast + `]},"then":{"effect":"allow","fields":["note"]}}`,
			[2]string{pin("1234"), pin("9999")}, `{"pin":"1234"}`, ""},
		{"H5 whether an allow row is true on a hidden field", "sale", "/sales",
			readRow + `,{"key":"row-p","when":{"all":[` + patchIs + `,{"field":"price","lte":100}]},"then":{"effect":"allow","fields":["note"]}}` +
				`,{"key":"row-q","when":{"all":[` + patchIs + `,` + qtyAtLeast + `]},"then":{"effect":"allow"}}`,
			[2]string{sale(500), sale(50)}, `{"qty":5}`, `"row":"row-q"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNearOf(t, "", c.rows) // the table of Sale; Pinbox has none yet
			if c.resource != "sale" {
				w.tableOf(c.resource, c.rows)
			}
			var got []string
			for _, rec := range c.records {
				w.open.Store(true)
				code, out, h := send(t, "ann", http.MethodPost, w.url+c.path, rec)
				w.open.Store(false)
				var m map[string]any
				if err := json.Unmarshal([]byte(out), &m); err != nil || m["id"] == nil {
					t.Fatalf("create %d %s", code, out)
				}
				code, out, _ = send(t, "ann", http.MethodPatch, w.url+c.path+"/"+m["id"].(string), c.patch, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
				if code != http.StatusForbidden {
					t.Fatalf("patch %d %s, want 403", code, out)
				}
				got = append(got, out)
			}
			if got[0] != got[1] {
				t.Errorf("the 403 depends on a value the caller cannot see:\n%s\n%s", got[0], got[1])
			}
			if !strings.Contains(got[0], c.has) {
				t.Errorf("the 403 lacks %s: %s", c.has, got[0])
			}
		})
	}
}

// 18.41 M1: the probe of a control names nothing; its refusal is sent to no one.
func TestRevProbeNames(t *testing.T) {
	t.Parallel()
	w := newNearOf(t, "", readRow+`,{"key":"edit","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"qty","gte":100}]},"then":{"effect":"allow"}}`)
	id, _ := w.sale(1, 50)
	w.spy.mu.Lock()
	w.spy.whys = nil
	w.spy.mu.Unlock()
	if code, doc, _ := send(t, "ann", http.MethodGet, w.url+"/sales/"+id, "", "Accept", "application/vnd.z0+json"); code != http.StatusOK {
		t.Fatalf("get %d %s", code, doc)
	}
	w.spy.mu.Lock()
	defer w.spy.mu.Unlock()
	refused := 0
	for _, y := range w.spy.whys {
		if y.Near != nil {
			t.Errorf("the probe of a control computed a near: %+v", y.Near)
		}
		if y.Nearable {
			refused++
		}
	}
	if refused == 0 {
		t.Errorf("no control was refused by the allow rows: the test proves nothing (%d reasons)", len(w.spy.whys))
	}
}

// mcpCall calls the tool of /mcp as tok and returns the raw answer.
func mcpCall(t *testing.T, url, tok, tool, args string) string {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
	code, out, _ := send(t, tok, http.MethodPost, url+"/mcp", body, "Accept", "application/json, text/event-stream")
	if code != http.StatusOK {
		t.Fatalf("mcp %s: %d %s", tool, code, out)
	}
	return out
}
