// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestKeptReadsTheStoredVerdict (FlowExpect R5, R3): a step that lists {"row": k} is kept from the verdict its match stored when it judged (the mark
// ExpectedKey, with not_allowed and the row) and from nothing else: a row stored with no mark (a refusal the match did not keep: another table's,
// a nested one's, an unlisted row) is never matched again, whatever the step lists, and a kept row reads code not_allowed and the row, which two
// entries tell apart. The control (rematch_stored_row_keeps): matching the stored row again would keep the nested refusal.
func TestKeptReadsTheStoredVerdict(t *testing.T) {
	t.Parallel()
	s := Step{Operation: "pay_refund", ExpectRows: []string{"locked", "frozen"}}
	failed := func(no map[string]any) map[string]any {
		return map[string]any{"status": StepFailed, "outcome": map[string]any{"no": no}}
	}
	for _, c := range []struct {
		name string
		no   map[string]any
		want map[string]any
	}{
		{"kept, before the send", map[string]any{"status": 403, "code": IncidentNotAllowed, "row": "locked", ExpectedKey: true}, map[string]any{"code": IncidentNotAllowed, "row": "locked"}},
		{"kept, the other row", map[string]any{"status": 403, "code": IncidentNotAllowed, "row": "frozen", ExpectedKey: true}, map[string]any{"code": IncidentNotAllowed, "row": "frozen"}},
		{"stored with no mark (nested, other table)", map[string]any{"status": 403, "code": IncidentNotAllowed, "row": "locked"}, nil},
		{"the wire's code with the row, no mark", map[string]any{"status": 403, "code": "forbidden", "row": "locked"}, nil},
		{"a mark on a row not listed", map[string]any{"status": 403, "code": IncidentNotAllowed, "row": "other", ExpectedKey: true}, nil},
		{"a mark with another code", map[string]any{"status": 403, "code": IncidentReadRefused, "row": "locked", ExpectedKey: true}, nil},
		{"a mark that is not true", map[string]any{"status": 403, "code": IncidentNotAllowed, "row": "locked", ExpectedKey: "yes"}, nil},
		{"no row", map[string]any{"status": 403, "code": IncidentNotAllowed, ExpectedKey: true}, nil},
	} {
		out, kept := Kept(s, failed(c.no))
		if kept != (c.want != nil) || c.want != nil && (out["code"] != c.want["code"] || out["row"] != c.want["row"] || len(out) != 2) {
			t.Errorf("%s: %v %v, want %v", c.name, out, kept, c.want)
		}
	}
	// a code entry keeps its code and no row; a row entry of another step's list is not this one's
	if out, kept := Kept(Step{Expect: []string{"unique_conflict"}}, failed(map[string]any{"status": 409, "code": "unique_conflict"})); !kept || out["code"] != "unique_conflict" || out["row"] != nil {
		t.Errorf("a code entry: %v %v", out, kept)
	}
	if out, kept := Kept(Step{Expect: []string{IncidentNotAllowed}}, failed(map[string]any{"status": 403, "code": IncidentNotAllowed, "row": "locked", ExpectedKey: true})); kept {
		t.Errorf("a step that lists no row keeps a marked row: %v", out)
	}
	// the control: a re-drive that matched the stored row again (no resource, no mark to read) would keep a refusal the match did not
	rematch := func(s Step, row map[string]any) bool {
		no, _ := row["outcome"].(map[string]any)["no"].(map[string]any)
		r, _ := no["row"].(string)
		for _, k := range s.ExpectRows {
			if k == r {
				return true
			}
		}
		return false
	}
	if nested := failed(map[string]any{"status": 403, "code": IncidentNotAllowed, "row": "locked"}); !rematch(s, nested) {
		t.Errorf("the control keeps nothing: the test shows no hazard")
	}
}

// TestAnOkAnswerReadsNoCodeOrRow (FlowExpect `lift`: an ok answer's code and row are empty): a step that expects reads code and row from a
// refusal only, whatever the step kind; an evaluate's answering row and a field of the answer named code stay in the stored row, unread.
func TestAnOkAnswerReadsNoCodeOrRow(t *testing.T) {
	t.Parallel()
	completed := func(ok map[string]any) map[string]any {
		return map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": ok}}
	}
	for _, c := range []struct {
		name string
		s    Step
		ok   map[string]any
	}{
		{"an evaluate, a row entry", Step{Operation: EvaluateID, ExpectRows: []string{"short"}}, map[string]any{"effect": "deny", "row": "short", "version_id": "v"}},
		{"an evaluate, a code entry", Step{Operation: EvaluateID, Expect: []string{"precondition_failed"}}, map[string]any{"effect": "deny", "row": "short", "version_id": "v"}},
		{"a call", Step{Operation: "x", ExpectRows: []string{"locked"}}, map[string]any{"code": "locked", "row": "locked", "id": "r"}},
		{"a wait", Step{Wait: &WaitFor{}, Expect: []string{IncidentWaitTimeout}}, map[string]any{"outcome": WaitMatched, "code": IncidentWaitTimeout}},
	} {
		stored := maps.Clone(c.ok)
		want := maps.Clone(c.ok)
		delete(want, "code")
		delete(want, "row")
		if c.s.Operation == EvaluateID {
			delete(want, "version_id")
		}
		if out, kept := Kept(c.s, completed(c.ok)); !kept || !maps.Equal(out, want) || !maps.Equal(c.ok, stored) {
			t.Errorf("%s: %v %v, want %v; stored %v", c.name, out, kept, want, c.ok)
		}
	}
	// Only the trace owns the answering row, even without an expected refusal.
	if out, _ := Kept(Step{Operation: EvaluateID}, completed(map[string]any{"effect": "deny", "row": "short"})); out["row"] != nil || out["effect"] != "deny" {
		t.Errorf("no expect: %v", out)
	}
}

// TestTheSaveOfARowEntry (FlowExpect.saved_no_bare, item 6): a call lists {"row": k} beside its codes and a later step reads its row; the save
// refuses the default, a key not of a row's form, a bare not_allowed, and an output of the step's own named code or row.
func TestTheSaveOfARowEntry(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ step, at, code string }{
		"a row and a code":    {`"expect":[{"row":"locked"},"unique_conflict"]`, "", ""},
		"the default":         {`"expect":[{"row":"default"}]`, "/expect/0/row", "bad_code"},
		"a key of no form":    {`"expect":[{"row":"Locked"}]`, "/expect/0/row", "bad_code"},
		"bare not_allowed":    {`"expect":["not_allowed"]`, "/expect/0", "bad_code"},
		"an output named row": {`"outputs":{"row":"$response.body#/amount"},"expect":["unique_conflict"]`, "/outputs/row", "bad_name"},
	} {
		def := `{"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":1},` + c.step + `},` +
			`{"stepId":"q","when":{"field":"$steps.p.row","eq":"locked"},"delay":"1h"}]}`
		_, _, errs := validate([]byte(def), testCatalogue(), time.Now(), none)
		if c.code == "" && len(errs) > 0 || c.code != "" && (len(errs) == 0 || errs[0].Field != base+"/steps/0"+c.at || errs[0].Code != c.code) {
			t.Errorf("%s: %+v, want %s at %s", name, errs, c.code, c.at)
		}
	}
}

// expect_unreachable: a call of an action past its From is judged as a patch, so under a table where no
// allow row may judge a patch by a run of the flow, expect: ["action_refused"] is never met. A flow gl-lock expects it of lock_fiscal_period,
// a flow people-offboard of revoke_invitation in an each's body: the save warns at the step's expect and keeps the definition, the table asked
// for the flow of the version saved. A table with such a row, no table in force, a row entry, another code, a call of no action and a save with no table reader warn
// nothing; nor does a table the caller may not get (its decision row, as a step's decision is found), unless the save is the seed's own; nor
// a resource no decision names. The real table read through the judge is the root's TestAnUnreachableExpectWarnsOnlyToItsReader.
func TestAnUnreachableExpectWarns(t *testing.T) {
	t.Parallel()
	status := func(values ...string) model.Field {
		return model.Field{Name: "status", Type: model.String, Enum: values}
	}
	rs := []model.Resource{
		{Name: "fiscal_period", Plural: "fiscal_periods", Fields: []model.Field{status("open", "closing", "locked")}, Actions: []model.Action{
			{Name: "close", Field: "status", From: []string{"open"}, To: "closing"}, {Name: "lock", Field: "status", From: []string{"closing"}, To: "locked"}}},
		{Name: "invitation", Plural: "invitations", Fields: []model.Field{status("pending", "accepted", "revoked")}, Actions: []model.Action{
			{Name: "revoke", Field: "status", From: []string{"pending"}, To: "revoked"}}},
	}
	tables := map[string]bool{"fiscal_period": false, "invitation": false} // in force, by resource: whether a row may judge a run's patch
	var asked []string
	patchable := func(_ context.Context, r, flowID string) (patch, inForce bool, err error) {
		asked = append(asked, r+"."+flowID)
		patch, inForce = tables[r]
		return patch, inForce, nil
	}
	named := decisionRows{"fiscal_period": {"id": "d-fp", "resource": "fiscal_period"}, "invitation": {"id": "d-inv", "resource": "invitation"}}
	gl := `{"stepId":"lock","operationId":"lock_fiscal_period","parameters":{"id":"$input.id"},"expect":%s}`
	offboard := `{"stepId":"off","each":{"operationId":"list_invitations"},"steps":[{"stepId":"uninvite","operationId":"revoke_invitation","parameters":{"id":"$item.id"},"expect":%s}]}`
	for name, c := range map[string]struct {
		step, expect string
		tables       map[string]bool
		reader       bool
		decisions    decisionRows
		hidden, own  bool   // the caller's get of the decision is refused; the save is the seed's own
		want         string // the pointer warned, "" for none
	}{
		"gl-lock":                         {gl, `["action_refused"]`, tables, true, named, false, false, "/definition/steps/0/expect"},
		"offboard's uninvite":             {offboard, `["unique_conflict","action_refused"]`, tables, true, named, false, false, "/definition/steps/0/steps/0/expect"},
		"a row may judge a patch":         {gl, `["action_refused"]`, map[string]bool{"fiscal_period": true}, true, named, false, false, ""},
		"no table in force":               {gl, `["action_refused"]`, map[string]bool{}, true, named, false, false, ""},
		"a row entry":                     {gl, `[{"row":"not-closing"}]`, tables, true, named, false, false, ""},
		"another code":                    {gl, `["precondition_failed"]`, tables, true, named, false, false, ""},
		"a patch is no action":            {`{"stepId":"p","operationId":"patch_fiscal_period","parameters":{"id":"$input.id"},"requestBody":{"status":"locked"},"expect":%s}`, `["action_refused"]`, tables, true, named, false, false, ""},
		"a save with no reader of tables": {gl, `["action_refused"]`, tables, false, named, false, false, ""},
		"a table the caller may not get":  {gl, `["action_refused"]`, tables, true, named, true, false, ""},
		"the seed's own save reads it":    {gl, `["action_refused"]`, tables, true, named, true, true, "/definition/steps/0/expect"},
		"no decision names the resource":  {gl, `["action_refused"]`, tables, true, decisionRows{}, false, false, ""},
	} {
		allowed := func(_ context.Context, req model.Request) error {
			if req.Resource != model.ResDecision || req.Op != model.OpGet || req.ID != c.decisions[fmt.Sprint(req.Old["resource"])]["id"] {
				return fmt.Errorf("asked %+v", req)
			}
			if c.hidden {
				return errors.New("refused")
			}
			return nil
		}
		cat := newCatalogue(rs, allowed)
		tables, asked = c.tables, nil
		if c.reader {
			cat.patchable = patchable
		}
		var def any
		if err := json.Unmarshal([]byte(`{"trigger":{"type":"fiscal_period.create"},"steps":[`+fmt.Sprintf(c.step, c.expect)+`]}`), &def); err != nil { // $input.id is the period's
			t.Fatal(err)
		}
		ctx, req := model.WithHooked(context.Background(), &model.Hooked{Reader: c.decisions}), model.Request{At: time.Now()}
		if c.own {
			step := model.WithStep(ctx, true)
			req = model.MarkStep(step, model.Request{At: req.At, Outer: &model.Request{Resource: model.ResDecision, Op: model.OpCreate}})
		}
		set, err := cat.check(ctx, req, nil, map[string]any{"flow_id": "f-1", "definition": def})
		if c.want != "" && !slices.Contains(asked, "fiscal_period.f-1") && !slices.Contains(asked, "invitation.f-1") {
			t.Errorf("%s: asked %v, not the resource of the step for the run of the flow", name, asked)
		}
		if c.hidden && !c.own && asked != nil {
			t.Errorf("%s: a table the caller may not get was read: %v", name, asked)
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ws, _ := set["warnings"].([]any)
		switch w, _ := slices.Concat(ws, []any{nil})[0].(map[string]any); {
		case c.want == "" && set["warnings"] != nil:
			t.Errorf("%s: warns %v", name, set["warnings"])
		case c.want != "" && (len(ws) != 1 || w["code"] != WarnExpectUnreachable || w["field"] != c.want ||
			!strings.Contains(fmt.Sprint(w["detail"]), "judged as a patch")):
			t.Errorf("%s: warns %v, want one expect_unreachable at %s", name, ws, c.want)
		}
	}
}

// decisionRows is a Reader of the decision rows, by the resource each names: a list by resource finds its row, every other read none.
type decisionRows map[string]map[string]any

func (decisionRows) Get(string, string) (map[string]any, bool, error) { return nil, false, nil }
func (d decisionRows) List(resource string, _ int, conds ...model.Cond) ([]map[string]any, error) {
	for r, row := range d {
		if resource == model.ResDecision && len(conds) == 1 && reflect.DeepEqual(conds[0], model.CondEq("resource", r)) {
			return []map[string]any{row}, nil
		}
	}
	return nil, nil
}

// TestADecisionTheCallerMayRead: a step names a decision table by its name or by its id, and the save finds the table's id when the caller
// may get its row; the same table refused to the caller, or a name no table has, answers as none.
func TestADecisionTheCallerMayRead(t *testing.T) {
	t.Parallel()
	const id = "0b6c2f4e-8d1a-4c3b-9e2f-5a7d1c0e9b48"
	row := map[string]any{"id": id, "name": "refund_limits", "resource": "refund"}
	refused := false
	cat := newCatalogue(nil, func(_ context.Context, req model.Request) error {
		if refused || req.Resource != model.ResDecision || req.Op != model.OpGet || req.ID != id {
			return errors.New("refused")
		}
		return nil
	})
	ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: oneDecision{row}})
	for _, name := range []string{"refund_limits", id} {
		if got, ok := cat.decision(ctx, name, false); got != id || !ok {
			t.Errorf("%s: %q %v, want %s", name, got, ok, id)
		}
	}
	if _, ok := cat.decision(ctx, "other", false); ok {
		t.Error("a name no table has is found")
	}
	refused = true
	if _, ok := cat.decision(ctx, "refund_limits", false); ok {
		t.Error("a table the caller may not get is found")
	}
}

// oneDecision is a Reader of one decision row, found by its id or by its name.
type oneDecision struct{ row map[string]any }

func (d oneDecision) Get(resource, id string) (map[string]any, bool, error) {
	return d.row, resource == model.ResDecision && id == d.row["id"], nil
}

func (d oneDecision) List(resource string, _ int, conds ...model.Cond) ([]map[string]any, error) {
	if resource == model.ResDecision && len(conds) == 1 && reflect.DeepEqual(conds[0], model.CondEq("name", d.row["name"])) {
		return []map[string]any{d.row}, nil
	}
	return nil, nil
}

// TestOutputsOfAStepThatExpects (FlowExpect item 6): a call with expect declares the outputs code and row, a wait with expect code alone, a step
// with none neither.
func TestOutputsOfAStepThatExpects(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		s    Step
		want []string
	}{
		{"a call, a row", Step{Operation: "x", ExpectRows: []string{"locked"}}, []string{"code", "row"}},
		{"a call, a code", Step{Operation: "x", Expect: []string{"unique_conflict"}}, []string{"code", "row"}},
		{"a wait", Step{Wait: &WaitFor{}, Expect: []string{IncidentWaitTimeout}}, []string{"code"}},
		{"no expect", Step{Operation: "x"}, nil},
	} {
		var got []string
		for _, f := range NewOps(nil).outputsOf(c.s) {
			got = append(got, f.Name)
		}
		if len(got) != len(c.want) || len(got) > 0 && (got[0] != c.want[0] || got[len(got)-1] != c.want[len(c.want)-1]) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A refusal is kept with the title of its row where the row has one: a title that is empty, that is no text or that stands with no row is none that was stored.
func TestARefusalIsKeptWithTheTitleOfItsRow(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		more map[string]any
		want bool
	}{
		"no row":              {nil, true},
		"a row with no title": {map[string]any{"row": "locked"}, true},
		"a row and its title": {map[string]any{"row": "locked", RowTitleKey: "Đã khóa"}, true},
		"an empty title":      {map[string]any{"row": "locked", RowTitleKey: ""}, false},
		"a title of no text":  {map[string]any{"row": "locked", RowTitleKey: 7}, false},
		"a title with no row": {map[string]any{RowTitleKey: "Đã khóa"}, false},
	} {
		no := map[string]any{"status": 403, "code": IncidentNotAllowed}
		maps.Copy(no, c.more)
		if got := endedAtCreate(map[string]any{"status": StepFailed, "outcome": map[string]any{"no": no}}); got != c.want {
			t.Errorf("%s: %t, want %t", name, got, c.want)
		}
	}
}
