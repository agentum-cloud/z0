// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// txReader is the Reader of a hook's transaction: records by id, the rows a list answers (the filters are the database's, not read here: waits for
// a list of flow_waits, rows for any other), and the database's clock.
type txReader struct {
	recs  map[string]map[string]any
	rows  []map[string]any
	waits []map[string]any
	now   time.Time
}

func (r *txReader) Get(_, id string) (map[string]any, bool, error) {
	m, ok := r.recs[id]
	return m, ok, nil
}
func (r *txReader) List(res string, _ int, _ ...model.Cond) ([]map[string]any, error) {
	if res == model.ResFlowWait {
		return r.waits, nil
	}
	return r.rows, nil
}
func (r *txReader) Now() (time.Time, error) { return r.now, nil }

// codeOf is the code of the field fault err is, "" for none.
func codeOf(err error) string {
	var f model.FieldError
	if errors.As(err, &f) {
		return f.Code
	}
	return ""
}

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

// unknownRow is the row of node a at try 1 whose outcome is unknown, sent once at t0.
func unknownRow() map[string]any {
	return map[string]any{"id": "s1", "flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepFailed,
		"outcome": map[string]any{"no": map[string]any{"code": IncidentOutcomeUnknown}}, FieldSends: json.Number("1"), FieldSentAt: t0, FieldLastSentAt: t0}
}

// sentActive is unknownRow still active: sent at t0, its answer lost, no window passed (the run an incident for another reason).
func sentActive() map[string]any {
	r := unknownRow()
	r["status"], r["outcome"] = StepActive, nil
	return r
}

// undoSent is sentActive of the undo of a.
func undoSent() map[string]any {
	r := sentActive()
	r["id"], r["node"] = "u1", UndoPrefix+"a"
	return r
}

// retriedRow is the row of a at try 2, answered.
func retriedRow() map[string]any {
	return map[string]any{"id": "s2", "flow_run_id": "r", "node": "a", "try": json.Number("2"), "status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{}}}
}

// TestCompensateRefusedOverAnOpenRow (FlowSettle): compensate is refused (outcome_unknown) while the latest row of a node, a step or an
// undo, of any try, was sent and has no stored outcome; first, before the targets are read and before any wait is cancelled.
// Law: FlowSettle.compensate_unknown_pays_twice
func TestCompensateRefusedOverAnOpenRow(t *testing.T) {
	t.Parallel()
	for _, rows := range [][]map[string]any{{unknownRow()}, {sentActive()}, {undoSent()}} {
		queued := 0
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{rows: rows}, Step: func(string, string, map[string]any) error { queued++; return nil }})
		req := model.Request{Op: model.OpPatch, Action: ActionCompensate, Old: map[string]any{"id": "r", "status": RunIncident, "try": json.Number("2")}}
		rec := map[string]any{"status": RunCompensating, "try": json.Number("2")}
		if err := actionRun(ctx, req, rec, func() Sending { return Sending{} }, Ops{}, nil); codeOf(err) != IncidentOutcomeUnknown || queued != 0 || rec["try"] != json.Number("2") {
			t.Errorf("compensate over %v: %v, %d writes, try %v", rows[0]["node"], err, queued, rec["try"])
		}
	}
}

// settleDef has one call step a on the payout its run started from, whose output is rid, undone by a patch of it.
var settleDef = map[string]any{"steps": []any{map[string]any{"stepId": "a", "operationId": "patch_payout", "parameters": map[string]any{"id": "$input.pid"},
	"outputs": map[string]any{"rid": "$response.body#/id"}, "compensate": map[string]any{"operationId": "patch_payout", "parameters": map[string]any{"id": "$steps.a.rid"}}}}}

// settleOps is the catalogue of the settle tests: the payouts, with an amount and the account that made each.
var settleOps = NewOps([]model.Resource{{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "amount", Type: model.Int}}}})

// payouts reads the payouts p1 and p2 as the run's account reads them; any other id is not there.
func payouts(_ context.Context, resource, id string, run map[string]any) (map[string]any, bool, error) {
	if resource != "payout" || run == nil || id != "p1" && id != "p2" {
		return nil, false, nil
	}
	return map[string]any{"id": id, "amount": int64(40)}, true, nil
}

// settleCtx is a hook's context over the rows and the version def, the database's clock at now, and the writes it queues.
func settleCtx(def any, rows []map[string]any, now time.Time) (context.Context, *[]any) {
	var queued []any
	rd := &txReader{recs: map[string]map[string]any{"v": {"definition": def}}, rows: rows, now: now}
	return model.WithHooked(context.Background(), &model.Hooked{Reader: rd, FlowAnswer: func(id string, rec map[string]any) error {
		queued = append(queued, model.ResFlowStep, id, rec)
		return nil
	}, Step: func(res, id string, patch map[string]any) error {
		queued = append(queued, res, id, patch)
		return nil
	}}), &queued
}

// TestSettleRun (FlowSettle): a settle is taken for the latest row of the node, once, when it is open (failed unknown, or active
// with a send) and from its LAST send + L on, by the database's clock; landed carries every declared output and no other, or none at all. Each refusal queues
// nothing.
// Law: FlowSettle.settle_before_landing_pays_twice
func TestSettleRun(t *testing.T) {
	t.Parallel()
	const landing = time.Minute
	completed := func(try string) map[string]any {
		return map[string]any{"id": "s" + try, "node": "a", "try": json.Number(try), "status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{}}}
	}
	unsent := unknownRow()
	delete(unsent, FieldSentAt)
	delete(unsent, FieldLastSentAt)
	second := unknownRow()
	second["id"], second["try"] = "s2", json.Number("2")
	active := unknownRow() // sent, its answer lost, the run an incident for another reason: no window has passed
	active["status"], active["outcome"] = StepActive, nil
	resent := unknownRow() // sent again 30 seconds after its first send
	resent["status"], resent["outcome"], resent[FieldSends], resent[FieldLastSentAt] = StepActive, nil, json.Number("2"), t0.Add(30*time.Second)
	activeUnsent := row("a", StepActive)
	for _, c := range []struct {
		name   string
		status string
		claim  any
		rows   []map[string]any
		now    time.Time
		code   string         // "" taken
		patch  map[string]any // what a taken settle writes
		row    string         // the id of the row it writes
	}{
		{"not landed", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{unknownRow()}, t0.Add(landing), "",
			map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": IncidentNotLanded}}}, "s1"},
		{"landed", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": map[string]any{"rid": "p1"}}, []map[string]any{unknownRow()}, t0.Add(landing), "",
			map[string]any{"flow_run_id": "r", "node": "a", "try": 1, FieldSends: 1, "status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{"rid": "p1"}}}, "s1"},
		{"an active row sent", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{active}, t0.Add(landing), "",
			map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": IncidentNotLanded}}}, "s1"},
		{"sent again, past the first send + L", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{resent}, t0.Add(landing + time.Second), "in_flight", nil, ""},
		{"sent again, past its last send + L", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{resent}, t0.Add(30*time.Second + landing), "",
			map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": IncidentNotLanded}}}, "s1"},
		{"an active row never sent", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{activeUnsent}, t0.Add(landing), "never_sent", nil, ""},
		{"the latest try", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{completed("1"), second}, t0.Add(landing), "",
			map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": IncidentNotLanded}}}, "s2"},
		{"a run that runs", RunRunning, map[string]any{"node": "a", "landed": false}, []map[string]any{unknownRow()}, t0.Add(landing), "not_incident", nil, ""},
		{"no claim", RunIncident, nil, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no node", RunIncident, map[string]any{"landed": false}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no landed", RunIncident, map[string]any{"node": "a"}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"landed as text", RunIncident, map[string]any{"node": "a", "landed": "yes"}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"a member more", RunIncident, map[string]any{"node": "a", "landed": false, "x": 1}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"outputs of no landing", RunIncident, map[string]any{"node": "a", "landed": false, "outputs": map[string]any{}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"an output missing", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": map[string]any{}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no outputs", RunIncident, map[string]any{"node": "a", "landed": true}, []map[string]any{unknownRow()}, t0.Add(landing), "",
			map[string]any{"flow_run_id": "r", "node": "a", "try": 1, FieldSends: 1, "status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{"rid": "p1"}}}, "s1"},
		{"an output more", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": map[string]any{"rid": "x", "amount": 1}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"outputs no object", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": []any{"x"}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no row", RunIncident, map[string]any{"node": "a", "landed": false}, nil, t0.Add(landing), "not_unknown", nil, ""},
		{"answered", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{completed("1")}, t0.Add(landing), "not_unknown", nil, ""},
		{"a known refusal", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{row("a", StepFailed, IncidentNotLanded)}, t0.Add(landing), "not_unknown", nil, ""},
		{"an older try unknown", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{unknownRow(), completed("2")}, t0.Add(landing), "not_unknown", nil, ""},
		{"never sent", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{unsent}, t0.Add(landing), "never_sent", nil, ""},
		{"in flight", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{unknownRow()}, t0.Add(landing - time.Nanosecond), "in_flight", nil, ""},
	} {
		ctx, q := settleCtx(settleDef, c.rows, c.now)
		req := model.Request{Action: ActionSettle, Old: map[string]any{"id": "r", "status": c.status, "flow_version_id": "v", "try": json.Number("2"), "input": map[string]any{"pid": "p1"}}}
		rec := map[string]any{FieldSettlement: c.claim}
		err := settleRun(ctx, req, rec, landing, settleOps, payouts)
		if got := codeOf(err); got != c.code || c.code == "" && err != nil {
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
			continue
		}
		switch queued := *q; {
		case c.code != "" && queued != nil:
			t.Errorf("%s: refused, and queued %v", c.name, queued)
		case c.code == "" && (len(queued) != 3 || queued[0] != model.ResFlowStep || queued[1] != c.row || !jsonEq(queued[2], c.patch)):
			t.Errorf("%s: queued %v, want %s %v", c.name, queued, c.row, c.patch)
		}
	}
}

// outputsDef is a run whose steps settle each way: a acts on the payout the run started from (read by nothing later), u on a payout the run's account
// cannot read; c makes a payout that d reads, e one that nothing reads; x runs over the payouts, its item step m acts on the item's payout, n makes
// one that the item's own k reads.
const outputsDef = `{"steps":[
 {"stepId":"a","operationId":"patch_payout","parameters":{"id":"$input.pid"},"outputs":{"rid":"$response.body#/id","amt":"$response.body#/amount"},
  "compensate":{"operationId":"patch_payout","parameters":{"id":"$input.pid"}}},
 {"stepId":"u","operationId":"patch_payout","parameters":{"id":"p3"},"outputs":{"uid":"$response.body#/id"}},
 {"stepId":"c","operationId":"create_payout","requestBody":{"amount":1},"outputs":{"cid":"$response.body#/id"}},
 {"stepId":"d","operationId":"patch_payout","parameters":{"id":"$steps.c.cid"}},
 {"stepId":"e","operationId":"create_payout","requestBody":{"amount":2},"outputs":{"eid":"$response.body#/id"}},
 {"stepId":"x","each":{"operationId":"list_payouts"},"steps":[
  {"stepId":"m","operationId":"patch_payout","parameters":{"id":"$item.id"},"outputs":{"mid":"$response.body#/id"}},
  {"stepId":"n","operationId":"create_payout","requestBody":{"amount":3},"outputs":{"nid":"$response.body#/id"}},
  {"stepId":"k","operationId":"patch_payout","parameters":{"id":"$steps.n.nid"}}]}]}`

// TestSettledOutputs (FlowSettle): a landed settle stores z0's own read, never the claim. On a record the request names, the claim's
// id must be that record's and every output is read again from it as the run's account (a record it cannot read refuses); a create, which z0 cannot
// read back, and an undo land with no outputs, and are refused when any reference of the version reads one, an item's own steps included.
// Law: FlowSettle.settle_outputs_observed
func TestSettledOutputs(t *testing.T) {
	t.Parallel()
	var def any
	if err := json.Unmarshal([]byte(outputsDef), &def); err != nil {
		t.Fatal(err)
	}
	snap := map[string]any{"id": "snap", "node": SnapshotNode("x"), "try": json.Number("1"), "status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{"items": []any{map[string]any{"id": "p2"}}}}}
	run := map[string]any{"id": "r", "flow_version_id": "v", "input": map[string]any{"pid": "p1"}}
	for _, c := range []struct {
		name, node string
		claim      any
		code       string         // "" taken
		want       map[string]any // the outputs stored
	}{
		{"read again", "a", map[string]any{"rid": "p1", "amt": 999}, "", map[string]any{"rid": "p1", "amt": int64(40)}},
		{"another record's id", "a", map[string]any{"rid": "p2", "amt": 40}, "bad_claim", nil},
		{"an output missing", "a", map[string]any{"rid": "p1"}, "bad_claim", nil},
		{"a record the account cannot read", "u", map[string]any{"uid": "p3"}, "bad_claim", nil},
		{"a create read later", "c", nil, "bad_claim", nil},
		{"a create with outputs", "c", map[string]any{"cid": "p1"}, "bad_claim", nil},
		{"a create nothing reads", "e", nil, "", map[string]any{}},
		{"a create nothing reads, with outputs", "e", map[string]any{"eid": "p1"}, "bad_claim", nil},
		{"outputs that are no object", "e", []any{"p1"}, "bad_claim", nil},
		{"an undo", UndoPrefix + "a", map[string]any{}, "", map[string]any{}},
		{"an undo with outputs", UndoPrefix + "a", map[string]any{"rid": "p1"}, "bad_claim", nil},
		{"an item on its record", ItemNode("x", 0, "m"), map[string]any{"mid": "p2"}, "", map[string]any{"mid": "p2"}},
		{"an item on another record", ItemNode("x", 0, "m"), map[string]any{"mid": "p1"}, "bad_claim", nil},
		{"an item's create its own step reads", ItemNode("x", 0, "n"), nil, "bad_claim", nil},
		{"no step", "zz", nil, "bad_claim", nil},
	} {
		ctx, _ := settleCtx(def, []map[string]any{snap}, t0)
		got, err := settledOutputs(ctx, run, c.node, c.claim, settleOps, payouts)
		if codeOf(err) != c.code || c.code == "" && (err != nil || !jsonEq(got, c.want)) {
			t.Errorf("%s: %v %v, want %q %v", c.name, got, err, c.code, c.want)
		}
		if err != nil && slices.ContainsFunc([]string{"p1", "p2", "p3"}, func(id string) bool { return strings.Contains(err.Error(), id) }) {
			t.Errorf("%s: the refusal %q names a record id, which the settler may not read", c.name, err)
		}
	}
}

// TestNoNextTryOverAnOpenRow (FlowSettle): the step Hook refuses the row of a node's next try while the node's latest row is open (sent, no
// stored outcome: active with a send, or failed outcome_unknown), of any try; a refusal, a not_landed, an answer or a row never sent lets it be made,
// and a row of the same try is another runner's (the unique key's), never this refusal.
// Law: FlowSettle.move_needs_nothing_landed
func TestNoNextTryOverAnOpenRow(t *testing.T) {
	t.Parallel()
	h := stepHook(func(context.Context, model.Request, map[string]any) error { return nil }, func() Sending { return Sending{Window: time.Hour, Deadline: time.Minute} })
	at := func(try string, status string, code ...string) map[string]any {
		r := row("a", status, code...)
		r["id"], r["try"] = "a"+try+status, json.Number(try)
		if status != StepSkipped {
			r[FieldSentAt] = t0
		}
		return r
	}
	unsentActive := at("1", StepActive)
	delete(unsentActive, FieldSentAt)
	for _, c := range []struct {
		name string
		rows []map[string]any
		try  string
		code string
	}{
		{"active, sent", []map[string]any{at("1", StepActive)}, "2", IncidentOutcomeUnknown},
		{"unknown", []map[string]any{at("1", StepFailed, IncidentOutcomeUnknown)}, "2", IncidentOutcomeUnknown},
		{"unknown, two tries down", []map[string]any{at("1", StepFailed, IncidentNotLanded), at("2", StepFailed, IncidentOutcomeUnknown)}, "4", IncidentOutcomeUnknown},
		{"not landed", []map[string]any{at("1", StepFailed, IncidentNotLanded)}, "2", ""},
		{"refused", []map[string]any{at("1", StepFailed, IncidentNotAllowed)}, "2", ""},
		{"an older try unknown, settled since", []map[string]any{at("1", StepFailed, IncidentNotLanded), at("2", StepFailed, IncidentNotAllowed)}, "3", ""},
		{"never sent", []map[string]any{unsentActive}, "2", ""},
		{"the same try", []map[string]any{at("2", StepActive)}, "2", ""},
		{"no row", nil, "1", ""},
	} {
		rd := &txReader{recs: map[string]map[string]any{"r": {"status": RunRunning}}, rows: c.rows, now: t0}
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: rd})
		rec := map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number(c.try), "status": StepActive, FieldSends: json.Number("0")}
		if err := h(ctx, model.Request{Op: model.OpCreate, Handler: HandlerName}, rec); codeOf(err) != c.code || c.code == "" && err != nil {
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
		}
	}
}

// TestASettleThatLandedNeedsNoOutputs: a claim that leaves the outputs out is answered as the one that names the right record: z0 stores its own read. What
// cannot be read back stays refused (a record the account cannot read, a create a later step reads), an empty object is a claim that lacks the outputs, and
// a step that declares none lands with no read, also when its record is gone.
// Law: FlowSettle.absent_is_the_right_claim
func TestASettleThatLandedNeedsNoOutputs(t *testing.T) {
	t.Parallel()
	var def any
	if err := json.Unmarshal([]byte(outputsDef), &def); err != nil {
		t.Fatal(err)
	}
	steps := def.(map[string]any)["steps"].([]any)
	def.(map[string]any)["steps"] = append(steps, map[string]any{"stepId": "gone", "operationId": "patch_payout", "parameters": map[string]any{"id": "p3"}})
	snap := map[string]any{"id": "snap", "node": SnapshotNode("x"), "try": json.Number("1"), "status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{"items": []any{map[string]any{"id": "p2"}}}}}
	run := map[string]any{"id": "r", "flow_version_id": "v", "input": map[string]any{"pid": "p1"}}
	for _, c := range []struct {
		name, node string
		claim      any
		want       map[string]any // the outputs stored, nil for a refusal
	}{
		{"on a record", "a", nil, map[string]any{"rid": "p1", "amt": int64(40)}},
		{"an item on its record", ItemNode("x", 0, "m"), nil, map[string]any{"mid": "p2"}},
		{"none declared, its record gone", "gone", nil, map[string]any{}},
		{"an empty object", "a", map[string]any{}, nil},
		{"a record the account cannot read", "u", nil, nil},
		{"a create read later", "c", nil, nil},
		{"an item's create its own step reads", ItemNode("x", 0, "n"), nil, nil},
	} {
		ctx, _ := settleCtx(def, []map[string]any{snap}, t0)
		got, err := settledOutputs(ctx, run, c.node, c.claim, settleOps, payouts)
		if c.want == nil && codeOf(err) != "bad_claim" || c.want != nil && (err != nil || !jsonEq(got, c.want)) {
			t.Errorf("%s: %v %v, want %v", c.name, got, err, c.want)
		}
	}
}

func jsonEq(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// TestSettledStep (FlowSettle.second_settle_loses): the write a settle queues takes a row of its run whose outcome is unknown, to completed with outputs
// or failed not_landed, changes nothing else, and records who settled and when; any other is refused.
func TestSettledStep(t *testing.T) {
	t.Parallel()
	now := t0.Add(time.Hour)
	outer := &model.Request{Action: ActionSettle, Actor: "ann", Kind: model.KindPerson, Via: "bot", Old: map[string]any{"id": "r"}}
	landed := func(m map[string]any) map[string]any {
		r := unknownRow()
		r["status"], r["outcome"] = StepCompleted, map[string]any{"ok": map[string]any{}}
		for k, v := range m {
			r[k] = v
		}
		return r
	}
	notLanded := unknownRow()
	notLanded["outcome"] = map[string]any{"no": map[string]any{"code": IncidentNotLanded}}
	other := unknownRow()
	other["outcome"] = map[string]any{"no": map[string]any{"code": IncidentNotAllowed}}
	noOK := unknownRow()
	noOK["status"] = StepCompleted
	known := unknownRow()
	known["outcome"] = map[string]any{"no": map[string]any{"code": IncidentNotLanded}}
	active := row("a", StepActive)
	active["flow_run_id"] = "r"
	sentActive := unknownRow()
	sentActive["status"], sentActive["outcome"] = StepActive, nil
	for _, c := range []struct {
		name  string
		op    model.Op
		outer *model.Request
		old   map[string]any
		rec   map[string]any
		code  string // "" taken; "-" an error with no code
	}{
		{"landed", model.OpPatch, outer, unknownRow(), landed(nil), ""},
		{"an active row sent", model.OpPatch, outer, sentActive, notLanded, ""},
		{"not landed", model.OpUpdate, outer, unknownRow(), notLanded, ""},
		{"another move", model.OpPatch, &model.Request{Action: ActionRetry, Old: map[string]any{"id": "r"}}, unknownRow(), landed(nil), "not_settle"},
		{"another run", model.OpPatch, &model.Request{Action: ActionSettle, Old: map[string]any{"id": "q"}}, unknownRow(), landed(nil), "not_settle"},
		{"a create", model.OpCreate, outer, unknownRow(), landed(nil), "not_settle"},
		{"settled already", model.OpPatch, outer, known, landed(nil), "not_unknown"},
		{"active", model.OpPatch, outer, active, landed(nil), "not_unknown"},
		{"another code", model.OpPatch, outer, unknownRow(), other, "bad_claim"},
		{"completed with no outputs", model.OpPatch, outer, unknownRow(), noOK, "bad_claim"},
		{"the sends", model.OpPatch, outer, unknownRow(), landed(map[string]any{FieldSends: json.Number("2")}), "-"},
		{"the try", model.OpPatch, outer, unknownRow(), landed(map[string]any{"try": json.Number("3")}), "-"},
		{"the last send", model.OpPatch, outer, unknownRow(), landed(map[string]any{FieldLastSentAt: now}), "-"},
	} {
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{now: now}})
		req := model.Request{Op: c.op, Outer: c.outer, Old: c.old}
		err := settledStep(ctx, req, c.rec)
		switch got := codeOf(err); {
		case c.code == "" && err != nil, c.code == "-" && (err == nil || got != ""), c.code != "" && c.code != "-" && got != c.code:
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
		case c.code == "" && (c.rec[FieldSettledBy] != "ann" || c.rec[FieldSettledKind] != "person" || c.rec[FieldSettledVia] != "bot" || c.rec[FieldSettledAt] != model.TimeText(now)):
			t.Errorf("%s: the row records %v %v %v %v", c.name, c.rec[FieldSettledBy], c.rec[FieldSettledKind], c.rec[FieldSettledVia], c.rec[FieldSettledAt])
		}
	}
	rec := landed(nil) // a principal with no agent: no via
	if err := settledStep(model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{now: now}}),
		model.Request{Op: model.OpPatch, Outer: &model.Request{Action: ActionSettle, Actor: "ann", Old: map[string]any{"id": "r"}}, Old: unknownRow()}, rec); err != nil || rec[FieldSettledVia] != nil || rec[FieldSettledKind] != nil {
		t.Errorf("no via, no kind: %v %v %v", err, rec[FieldSettledVia], rec[FieldSettledKind])
	}
}

// TestSent (FlowSettle.unsent_has_no_effect, FlowTry.resend_near_window_end_pays_twice): a send is recorded by the database's clock before it
// leaves; the first is sent whatever the clock, a later one only while now + L < sent_at + W, and past that the same write makes the step unknown.
func TestSent(t *testing.T) {
	t.Parallel()
	s := Sending{Window: time.Hour, Deadline: time.Minute} // L = 2 minutes
	active := func(sends string, first time.Time) map[string]any {
		r := map[string]any{"id": "s1", "node": "a", "try": json.Number("1"), "status": StepActive, FieldSends: json.Number(sends)}
		if !first.IsZero() {
			r[FieldSentAt], r[FieldLastSentAt] = first, first
		}
		return r
	}
	next := func(old map[string]any, sends string) map[string]any {
		r := map[string]any{}
		for k, v := range old {
			r[k] = v
		}
		r[FieldSends] = json.Number(sends)
		return r
	}
	edge := t0.Add(s.Window - s.Landing()) // now + L == sent_at + W: the key may be gone when a request of now lands
	for _, c := range []struct {
		name    string
		old     map[string]any
		sends   string
		now     time.Time
		code    string // "" taken
		unknown bool
	}{
		{"the first send, however late", active("0", time.Time{}), "1", t0.Add(100 * time.Hour), "", false},
		{"inside the window", active("1", t0), "2", edge.Add(-time.Nanosecond), "", false},
		{"at its end", active("1", t0), "2", edge, "", true},
		{"past it", active("1", t0), "2", t0.Add(s.Window), "", true},
		{"two sends at once", active("1", t0), "3", t0, "bad_send", false},
		{"no send", active("1", t0), "1", t0, "bad_send", false},
		{"of an answered step", map[string]any{"status": StepFailed, FieldSends: json.Number("1")}, "2", t0, "bad_send", false},
	} {
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{now: c.now}})
		rec := next(c.old, c.sends)
		err := sent(ctx, model.Request{Old: c.old}, rec, s)
		if got := codeOf(err); got != c.code || c.code == "" && err != nil {
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
			continue
		}
		if c.code != "" {
			continue
		}
		switch {
		case c.unknown && (rec["status"] != StepFailed || !unknownOutcome(rec) || rec[FieldSends] != c.old[FieldSends] || rec[FieldLastSentAt] != c.old[FieldLastSentAt]):
			t.Errorf("%s: %v, want the step unknown and no send recorded", c.name, rec)
		case !c.unknown && (rec["status"] != StepActive || rec["outcome"] != nil || rec[FieldLastSentAt] != model.TimeText(c.now)):
			t.Errorf("%s: %v, want the send recorded at %s", c.name, rec, c.now)
		case !c.unknown && c.old[FieldSentAt] == nil && rec[FieldSentAt] != model.TimeText(c.now):
			t.Errorf("%s: the first send is at %v", c.name, rec[FieldSentAt])
		case !c.unknown && c.old[FieldSentAt] != nil && rec[FieldSentAt] != c.old[FieldSentAt]:
			t.Errorf("%s: the first send moved to %v", c.name, rec[FieldSentAt])
		}
	}
}

// TestStepHookUnknownIsTheClocks: the engine's write never says an outcome is unknown, nor makes a step already sent: only sent does, by the
// database's clock; a change of sends is a send.
func TestStepHookUnknownIsTheClocks(t *testing.T) {
	t.Parallel()
	h := stepHook(func(context.Context, model.Request, map[string]any) error { return nil }, func() Sending { return Sending{Window: time.Hour, Deadline: time.Minute} })
	rd := &txReader{recs: map[string]map[string]any{"r": {"status": RunRunning}}, now: t0}
	ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: rd})
	unknown := map[string]any{"no": map[string]any{"code": IncidentOutcomeUnknown}}
	old := map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, FieldSends: json.Number("0")}
	for _, c := range []struct {
		name string
		req  model.Request
		rec  map[string]any
		code string
	}{
		{"an answer unknown", model.Request{Op: model.OpPatch, Old: old}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepFailed, "outcome": unknown}, "generated"},
		{"a row made unknown", model.Request{Op: model.OpCreate}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepFailed, "outcome": unknown}, "generated"},
		{"a row made sent", model.Request{Op: model.OpCreate}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, FieldSends: json.Number("1")}, "generated"},
		{"a row made", model.Request{Op: model.OpCreate}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, FieldSends: json.Number("0")}, ""},
		{"a send", model.Request{Op: model.OpPatch, Old: old}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, FieldSends: json.Number("1")}, ""},
		{"two sends", model.Request{Op: model.OpPatch, Old: old}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, FieldSends: json.Number("2")}, "bad_send"},
	} {
		c.req.Handler = HandlerName
		if err := h(ctx, c.req, c.rec); codeOf(err) != c.code || c.code == "" && err != nil {
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
		}
	}
	if rec := map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, FieldSends: json.Number("1")}; h(ctx, model.Request{Op: model.OpPatch, Old: old, Handler: HandlerName}, rec) != nil || rec[FieldSentAt] != model.TimeText(t0) {
		t.Errorf("the send is not recorded: %v", rec)
	}
}

// TestLandingIsTwiceTheDeadline: L is the deadline of a send and as long again for a request that left to be accepted (docs/flow.md).
func TestLandingIsTwiceTheDeadline(t *testing.T) {
	t.Parallel()
	if got := (Sending{Window: time.Hour, Deadline: 30 * time.Second}).Landing(); got != time.Minute {
		t.Errorf("L is %v, want a minute", got)
	}
}

// TestTheHooksOfTheFlowResources: Hooks gives each of the seven flow resources its hook (the step's takes the settle of a run as a step of the move)
// and leaves every other resource as it is.
func TestTheHooksOfTheFlowResources(t *testing.T) {
	t.Parallel()
	var rs []model.Resource
	for _, n := range []string{model.ResFlow, model.ResFlowVersion, model.ResFlowRun, model.ResFlowStep, model.ResFlowWait, model.ResFlowScan, model.ResFlowTask, "other"} {
		rs = append(rs, model.Resource{Name: n})
	}
	out := Hooks(rs, func(context.Context, model.Request) error { return nil }, nil, nil, func() Sending { return Sending{} }, nil)
	if len(out) != len(rs) || out[len(out)-1].Hook != nil {
		t.Fatalf("%d resources, the other's hook set: %v", len(out), out[len(out)-1].Hook != nil)
	}
	for _, r := range out[:len(out)-1] {
		if r.Hook == nil {
			t.Errorf("%s has no hook", r.Name)
		}
	}
	step := out[3].Hook
	ctx := model.WithStep(model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{now: t0}}), true)
	req := model.MarkStep(ctx, model.Request{Op: model.OpPatch, Outer: &model.Request{Action: ActionSettle, Old: map[string]any{"id": "r"}}, Old: map[string]any{"flow_run_id": "r", "status": StepCompleted}})
	if err := step(ctx, req, map[string]any{"flow_run_id": "r", "status": StepCompleted}); codeOf(err) != "not_unknown" {
		t.Errorf("a settle's write of a step that is not unknown: %v, want not_unknown", err)
	}
}

// TestEndedAtCreate: a row made already over is the end of a wait or an each (one member, its code), or a call refused before it was sent
// (its status and one of the refusals that were never sent: not_landed is a settle's, never a create's).
func TestEndedAtCreate(t *testing.T) {
	t.Parallel()
	failed := func(no map[string]any) map[string]any {
		return map[string]any{"status": StepFailed, "outcome": map[string]any{"no": no}}
	}
	listed := func(ok map[string]any) map[string]any {
		return map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": ok}}
	}
	for _, c := range []struct {
		name string
		rec  map[string]any
		want bool
	}{
		{"a wait timed out", failed(map[string]any{"code": IncidentWaitTimeout}), true},
		{"a wait with more", failed(map[string]any{"code": IncidentWaitTimeout, "status": 1}), false},
		{"an each too long", failed(map[string]any{"code": IncidentEachTooMany}), true},
		{"a call refused", failed(map[string]any{"code": IncidentNotAllowed, "status": 403}), true},
		{"a call with no status", failed(map[string]any{"code": IncidentNotAllowed}), false},
		{"not landed", failed(map[string]any{"code": IncidentNotLanded, "status": 422}), false},
		{"unknown", failed(map[string]any{"code": IncidentOutcomeUnknown, "status": 422}), false},
		{"an each's snapshot", listed(map[string]any{"items": []any{}}), true},
		{"a snapshot with more", listed(map[string]any{"items": []any{}, "first": nil}), false},
		// a list step, completed with its ids and its first in one write
		{"a list", listed(map[string]any{"ids": []any{"a", "b"}, "first": "a"}), true},
		{"an empty list", listed(map[string]any{"ids": []any{}, "first": nil}), true},
		{"a list with no first", listed(map[string]any{"ids": []any{}}), false},
		{"a list with a field", listed(map[string]any{"ids": []any{"a"}, "rank": json.Number("1")}), false},
		{"a list whose first is no id", listed(map[string]any{"ids": []any{"a"}, "first": json.Number("1")}), false},
		{"a list whose ids are no list", listed(map[string]any{"ids": "a", "first": "a"}), false},
	} {
		if got := endedAtCreate(c.rec); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestScheduleStart (Schedule.handover_runs_missed_once): an activation keeps the start of the flow's schedule across a handover to a version that
// carries one, starts it at its own instant over a version with none, and ends it with a version that carries none.
func TestScheduleStart(t *testing.T) {
	t.Parallel()
	sched := map[string]any{"definition": map[string]any{"trigger": map[string]any{"schedule": map[string]any{"every": "1h"}}}}
	none := map[string]any{"definition": map[string]any{"steps": []any{}}}
	rd := &txReader{recs: map[string]map[string]any{"s1": sched, "s2": sched, "n": none}}
	ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: rd, StepCreate: func(string, map[string]any) error { return nil }}) // the task of an end: TestEndTask
	const act, began = "2026-12-15T10:30:00Z", "2026-12-15T08:00:00Z"
	for _, c := range []struct {
		name, action, from, to string
		stamp                  any // the flow's start before
		want                   any
	}{
		{"a handover", "activate", "s1", "s2", began, began},
		{"from none", "activate", "n", "s2", nil, act},
		{"from no version", "activate", "", "s1", nil, act},
		{"a start lost", "activate", "s1", "s2", nil, act},
		{"to none", "activate", "s1", "n", began, nil},
		{"no activation", "", "s1", "s1", began, began},
	} {
		req := model.Request{Action: c.action, Old: map[string]any{"id": "f", "active_version_id": c.from, FieldScheduleStartedAt: c.stamp}}
		rec := map[string]any{"id": "f", "active_version_id": c.to, FieldActivatedAt: act, FieldScheduleStartedAt: c.stamp}
		if err := scheduleStart(ctx, req, rec); err != nil || rec[FieldScheduleStartedAt] != c.want {
			t.Errorf("%s: %v, the start %v, want %v", c.name, err, rec[FieldScheduleStartedAt], c.want)
		}
	}
	rec := map[string]any{"active_version_id": "s1", FieldActivatedAt: act} // a create that names a version is an activation
	if err := scheduleStart(ctx, model.Request{}, rec); err != nil || rec[FieldScheduleStartedAt] != act {
		t.Errorf("an activation at create: %v %v", err, rec[FieldScheduleStartedAt])
	}
}

// TestTheBoundsOfADue: a schedule's due instant runs only after the start of the flow's schedule, never at it and never with none; a date only after
// the activation, and with no stamp nothing bounds it.
func TestTheBoundsOfADue(t *testing.T) {
	t.Parallel()
	const fid = "f"
	start := t0
	f := map[string]any{FieldScheduleStartedAt: model.TimeText(start), FieldActivatedAt: model.TimeText(start)}
	for _, c := range []struct {
		name string
		err  error
		code string
	}{
		{"the start", afterStart(TriggerPrefixSchedule+fid+":"+model.TimeText(start), f), "before_start"},
		{"after it", afterStart(TriggerPrefixSchedule+fid+":"+model.TimeText(start.Add(time.Microsecond)), f), ""},
		{"no start", afterStart(TriggerPrefixSchedule+fid+":"+model.TimeText(start.Add(time.Hour)), map[string]any{}), "before_start"},
		{"no instant", afterStart(TriggerPrefixSchedule+fid+":soon", f), "before_start"},
		{"a date at the activation", afterActivation(AtKey(fid, "rec", start), f), "before_activation"},
		{"a date after it", afterActivation(AtKey(fid, "rec", start.Add(time.Microsecond)), f), ""},
		{"a date with no stamp", afterActivation(AtKey(fid, "rec", start), map[string]any{}), ""},
	} {
		if got := codeOf(c.err); got != c.code || c.code == "" && c.err != nil {
			t.Errorf("%s: %v, want %q", c.name, c.err, c.code)
		}
	}
}

// TestARefusedCallIsNeverKept: a row of a call the rules refused before it was sent is never kept, whatever `expect` lists, so neither a flow nor a
// settle's reading walks past it; an expected refusal of a sent call is kept as its code.
func TestARefusedCallIsNeverKept(t *testing.T) {
	t.Parallel()
	row := map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"status": 403, "code": IncidentNotAllowed}}}
	if out, kept := Kept(Step{Expect: []string{IncidentNotAllowed}}, row); kept {
		t.Errorf("a refused call is kept: %v", out)
	}
	row["outcome"] = map[string]any{"no": map[string]any{"status": 409, "code": "unique_conflict"}}
	if out, kept := Kept(Step{Expect: []string{"unique_conflict"}}, row); !kept || out["code"] != "unique_conflict" {
		t.Errorf("an expected refusal of a sent call: %v %v", out, kept)
	}
	if out, kept := Kept(Step{Expect: []string{"other"}}, row); kept {
		t.Errorf("a refusal the step does not expect is kept: %v", out)
	}
}
