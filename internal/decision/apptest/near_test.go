// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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

func newNear(t *testing.T) nearWorld {
	t.Helper()
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}, Bin{}, Sale{}})
	if err != nil {
		t.Fatal(err)
	}
	open, ask, spy := &atomic.Bool{}, &atomic.Pointer[func(context.Context)]{}, &whySpy{reads: map[string]int{}}
	around := func(resource string, rule model.Rule) model.Rule {
		return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			if open.Load() {
				return model.Allow(), nil
			}
			d, err := rule(ctx, rd, req)
			if resource != "sale" || err != nil {
				return d, err
			}
			who := model.ActorFrom(ctx).ID
			if w := model.WhyOf(d); w != nil {
				spy.mu.Lock()
				spy.whys = append(spy.whys, w)
				spy.mu.Unlock()
			}
			if told := model.ExplainerOf(d); told != nil {
				d = model.Explain(d, func(holds func(model.Cond) (bool, error)) (model.Decision, error) {
					counted := func(c model.Cond) (bool, error) {
						spy.mu.Lock()
						spy.reads[who]++
						spy.mu.Unlock()
						return holds(c)
					}
					w, err := told(counted)
					if wy := model.WhyOf(w); err == nil && wy != nil {
						spy.mu.Lock()
						spy.whys = append(spy.whys, wy)
						spy.mu.Unlock()
					}
					return w, err
				})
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
	for _, r := range []struct{ resource, inputs, rows string }{{"bin", "", binRows}, {"sale", saleInputs, saleRows}} {
		d := a.decision(r.resource+"-access", r.resource)
		a.want(200, "POST", a.draft(d, "seed", permTable(r.inputs, r.rows))+"/activate", "")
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
	w := newNear(t)
	// ann: the stock count (conjunct 1) is not met and she lists every bin; the price (2) is a field the get mask hides from her (it lists
	// qty and note); the quantity (3) is shown. The version of the table is hers to get.
	why := w.sell("ann", 0, 500)
	if why == nil || why.Near == nil {
		t.Fatalf("ann: a refusal by the allow rows names the row nearest: %+v", why)
	}
	if why.Row != "default" || why.Code != model.CodeRefused { // R9: row and code are what they were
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
