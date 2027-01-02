// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// rowsAPI is the api of a test runner: it keeps the rows the driver writes (POST and PATCH of /flow_steps), answers a GET of the step s1 with no
// outcome, and hands any other request to call.
type rowsAPI struct {
	mu    sync.Mutex
	wrote []map[string]any
	call  func(w http.ResponseWriter, r *http.Request)
}

func (a *rowsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/flow_steps" || r.URL.Path == "/flow_steps/s1" && r.Method == http.MethodPatch:
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		a.mu.Lock()
		a.wrote = append(a.wrote, b)
		a.mu.Unlock()
		w.WriteHeader(map[string]int{http.MethodPost: http.StatusCreated, http.MethodPatch: http.StatusOK}[r.Method])
		_, _ = w.Write([]byte(`{"id":"s1"}`))
	case r.URL.Path == "/flow_steps/s1":
		w.Header().Set("ETag", `"1"`)
		_, _ = w.Write([]byte(`{"id":"s1"}`))
	default:
		a.call(w, r)
	}
}

// no is the outcome.no of the last row written.
func (a *rowsAPI) no(t *testing.T) map[string]any {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.wrote) == 0 {
		t.Fatal("no row was written")
	}
	o, _ := a.wrote[len(a.wrote)-1]["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	return no
}

// own is a refusal of the step's own call by the row locked of the refunds.
func own() *model.Refusal {
	return &model.Refusal{Resource: "refund", Top: true, Why: &model.Why{Table: "refund", Row: "locked", Code: model.CodeForbidden}}
}

// TestTheMatchReadsTheJudgementNotTheWire (FlowExpect rule 1): the driver keeps the row of the refusal the engine hands it for the step's own
// judgement, before the send (model.WithAsked: the row is made refused, with the row and the mark) and in the send (model.WithAnswered: a 403 is
// kept as not_allowed with the row and the mark); a problem on the wire that names the row, with nothing handed over, keeps no row; a judgement
// handed over with an answer that is not a 403 keeps none. An each whose list is gone makes its refused row too.
func TestTheMatchReadsTheJudgementNotTheWire(t *testing.T) {
	t.Parallel()
	pay := fl.Step{ID: "pay", Operation: "pay_refund", ExpectRows: []string{"locked"}}
	runner := func(api *rowsAPI, host Host) *Runner {
		return &Runner{Engine: &Engine{Tune: new(Tuning), Host: host, Ops: fl.NewOps([]model.Resource{{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "amount", Type: model.Int}}}})},
			Ctx: t.Context(), API: api, ID: "run"}
	}
	// before the send: the question's refusal, as made, through the context
	asked := &rowsAPI{}
	host := Host{
		AsCall: func(ctx context.Context, _ map[string]any, _, _, _ string) context.Context { return ctx },
		MayCall: func(ctx context.Context, _ model.Request, _ map[string]any, _, _ string) error {
			if _, j := model.Asked(ctx); j != nil {
				j.Refusal = &model.Refusal{Resource: "payout", Top: true, Why: &model.Why{Row: "locked", Code: model.CodeForbidden}}
			}
			return model.ErrForbidden
		},
	}
	mk := fl.Step{ID: "mk", Operation: "create_payout", Body: map[string]any{"amount": 1}, ExpectRows: []string{"locked"}}
	if _, err := runner(asked, host).call(map[string]any{}, "", nil, []fl.Step{mk}, mk, nil, fl.Reading{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if no := asked.no(t); no["code"] != fl.IncidentNotAllowed || no["row"] != "locked" || no[fl.ExpectedKey] != true {
		t.Errorf("refused before the send: %v", no)
	}
	// the send: the answer's refusal, as made, through the context; the wire's row alone is never read
	for name, c := range map[string]struct {
		status int
		hand   *model.Refusal
		want   map[string]any
	}{
		"handed, a 403":      {http.StatusForbidden, own(), map[string]any{"code": fl.IncidentNotAllowed, "row": "locked", fl.ExpectedKey: true}},
		"the wire alone":     {http.StatusForbidden, nil, map[string]any{"code": "forbidden"}},
		"handed, not a 403":  {http.StatusNotFound, own(), map[string]any{"code": "forbidden"}},
		"handed, not listed": {http.StatusForbidden, &model.Refusal{Resource: "refund", Top: true, Why: &model.Why{Row: "frozen", Code: model.CodeForbidden}}, map[string]any{"code": "forbidden", "row": "frozen"}},
	} {
		api := &rowsAPI{call: func(w http.ResponseWriter, r *http.Request) {
			if j := model.AnsweredFrom(r.Context()); j != nil {
				j.Refusal = c.hand
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(`{"code":"forbidden","decision":"refund","row":"locked"}`))
		}}
		row := map[string]any{"id": "s1", fl.FieldLastSentAt: time.Now().UTC().Format(time.RFC3339Nano)}
		op := model.Operation{Method: http.MethodPost, Path: "/{id}/pay", Body: model.BodyNone}
		if _, err := runner(api, Host{}).send(t.Context(), op, model.Resource{Name: "refund", Plural: "refunds"}, pay, row, "r1", "", 1, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		no := api.no(t)
		if no["code"] != c.want["code"] || no["row"] != c.want["row"] || no[fl.ExpectedKey] != c.want[fl.ExpectedKey] {
			t.Errorf("%s: the step keeps %v, want %v", name, no, c.want)
		}
	}
	// an each whose list operation is gone: its snapshot row is refused
	gone := &rowsAPI{}
	e := fl.Step{ID: "e", Each: &fl.EachOf{Operation: "nope"}}
	if _, err := runner(gone, Host{}).snapshot(map[string]any{}, "", nil, e, fl.Reading{}, []fl.Step{e}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if no := gone.no(t); no["code"] != fl.IncidentOperationGone || no["row"] != nil {
		t.Errorf("an each over no list: %v", no)
	}
}

// TestRowOfKeepsOnlyTheStepsOwnRow (FlowExpect rules 1 and 2, R4): the match keeps a refusal of the step's own call's top-level judgement, of the
// step's target, not_allowed by a row it lists, and stores the row of such a refusal it does not list; it keeps and stores nothing of any other: a
// nested one (no Top: a Hook's queued write, the target's own table included), another table's naming the key, the default, undetermined, a
// step-up, a scope, a rule's error, and none handed over. The control (deep_match_branches): a match that ignored Top would keep the nested one.
func TestRowOfKeepsOnlyTheStepsOwnRow(t *testing.T) {
	t.Parallel()
	s := fl.Step{Operation: "pay_refund", ExpectRows: []string{"locked"}}
	ref := func(f func(*model.Refusal)) *model.Refusal {
		r := &model.Refusal{Resource: "refund", Top: true, Why: &model.Why{Table: "refund", Row: "locked", Code: model.CodeForbidden}}
		f(r)
		return r
	}
	same := func(*model.Refusal) {}
	for _, c := range []struct {
		name string
		ref  *model.Refusal
		want map[string]any
	}{
		{"the step's own, listed", ref(same), map[string]any{"row": "locked", fl.ExpectedKey: true}},
		{"the step's own, another row", ref(func(r *model.Refusal) { r.Why.Row = "frozen" }), map[string]any{"row": "frozen"}},
		{"with a title", ref(func(r *model.Refusal) { r.Why.RowTitle = "Đã khóa" }), map[string]any{"row": "locked", fl.RowTitleKey: "Đã khóa", fl.ExpectedKey: true}},
		{"nested, the same table and row", ref(func(r *model.Refusal) { r.Top = false }), nil},
		{"another table, the same key", ref(func(r *model.Refusal) { r.Resource = "payout" }), nil},
		{"the default", ref(func(r *model.Refusal) { r.Why.Row = model.RowDefault; r.Why.Undecided = true }), nil},
		{"a row keyed default that refused", ref(func(r *model.Refusal) { r.Why.Row = model.RowDefault }), nil},
		{"undetermined by the listed row", ref(func(r *model.Refusal) { r.Why.Code = model.CodeUndetermined; r.Why.Undecided = true }), nil},
		{"a step-up by the listed row", ref(func(r *model.Refusal) { r.Why.StepUp = true }), nil},
		{"a scope", ref(func(r *model.Refusal) { r.Scopes = []string{"refunds:pay"} }), nil},
		{"a rule's error", ref(func(r *model.Refusal) { r.Cause = errors.New("x") }), nil},
		{"no why", ref(func(r *model.Refusal) { r.Why = nil }), nil},
		{"none handed over", nil, nil},
	} {
		got := rowOf(s, "refund", c.ref)
		if len(got) != len(c.want) || got["row"] != c.want["row"] || got[fl.RowTitleKey] != c.want[fl.RowTitleKey] || got[fl.ExpectedKey] != c.want[fl.ExpectedKey] {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if got := rowOf(fl.Step{Operation: "pay_refund"}, "refund", ref(same)); got[fl.ExpectedKey] != nil || got["row"] != "locked" {
		t.Errorf("a step with no expect keeps %v", got)
	}
	// the control: without the mark the nested refusal is the same answer as the step's own
	deep := ref(func(r *model.Refusal) { r.Top = false })
	if deep.Resource != "refund" || deep.Why.Row != "locked" || deep.Why.Code != model.CodeForbidden {
		t.Errorf("the control shows no hazard")
	}
}

func TestComputeTooLargeOutcome(t *testing.T) {
	t.Parallel()
	api := &rowsAPI{}
	r := Runner{Ctx: t.Context(), ID: "run", API: api}
	big := strings.Repeat("x", 40000)
	s := fl.Step{ID: "c", Compute: map[string]any{"a": big, "b": big}}
	if _, err := r.compute(s, 1, fl.NewOps(nil).Env(nil, nil, fl.Reading{}, time.Now())); err != nil {
		t.Fatal(err)
	}
	if no := api.no(t); len(no) != 1 || no["code"] != "too_large" {
		t.Fatal(no)
	}
}
