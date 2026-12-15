// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// txReader is the Reader of a hook's transaction: records by id, the rows a list answers (the filters are the database's, not read here), and the
// database's clock.
type txReader struct {
	recs map[string]map[string]any
	rows []map[string]any
	now  time.Time
}

func (r *txReader) Get(_, id string) (map[string]any, bool, error) {
	m, ok := r.recs[id]
	return m, ok, nil
}
func (r *txReader) List(string, int, ...model.Cond) ([]map[string]any, error) {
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
		"outcome": map[string]any{"no": map[string]any{"code": OutcomeUnknown}}, SendsKey: json.Number("1"), SentAtKey: t0, LastSentAtKey: t0}
}

// settleDef has one call step a, whose output is rid, undone by u.
var settleDef = map[string]any{"steps": []any{map[string]any{"stepId": "a", "operationId": "op", "outputs": map[string]any{"rid": "$response.body#/id"},
	"compensate": map[string]any{"operationId": "u", "parameters": map[string]any{"id": "$steps.a.rid"}}}}}

// TestSettleRun (FlowSettle, Go-musts 2 and 4): a settle is taken for the latest row of the node, once, when it is unknown and was sent, and from its
// last send + L on, by the database's clock; landed carries every declared output and no other. Each refusal queues nothing.
func TestSettleRun(t *testing.T) {
	t.Parallel()
	const landing = time.Minute
	completed := func(try string) map[string]any {
		return map[string]any{"id": "s" + try, "node": "a", "try": json.Number(try), "status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{}}}
	}
	unsent := unknownRow()
	delete(unsent, SentAtKey)
	delete(unsent, LastSentAtKey)
	second := unknownRow()
	second["id"], second["try"] = "s2", json.Number("2")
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
			map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": NotLanded}}}, "s1"},
		{"landed", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": map[string]any{"rid": "x"}}, []map[string]any{unknownRow()}, t0.Add(landing), "",
			map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{"rid": "x"}, "no": nil}}, "s1"},
		{"the latest try", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{completed("1"), second}, t0.Add(landing), "",
			map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": NotLanded}}}, "s2"},
		{"a run that runs", RunRunning, map[string]any{"node": "a", "landed": false}, []map[string]any{unknownRow()}, t0.Add(landing), "not_incident", nil, ""},
		{"no claim", RunIncident, nil, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no node", RunIncident, map[string]any{"landed": false}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no landed", RunIncident, map[string]any{"node": "a"}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"landed as text", RunIncident, map[string]any{"node": "a", "landed": "yes"}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"a member more", RunIncident, map[string]any{"node": "a", "landed": false, "x": 1}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"outputs of no landing", RunIncident, map[string]any{"node": "a", "landed": false, "outputs": map[string]any{}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"an output missing", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": map[string]any{}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no outputs", RunIncident, map[string]any{"node": "a", "landed": true}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"an output more", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": map[string]any{"rid": "x", "amount": 1}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"outputs no object", RunIncident, map[string]any{"node": "a", "landed": true, "outputs": []any{"x"}}, []map[string]any{unknownRow()}, t0.Add(landing), "bad_claim", nil, ""},
		{"no row", RunIncident, map[string]any{"node": "a", "landed": false}, nil, t0.Add(landing), "not_unknown", nil, ""},
		{"answered", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{completed("1")}, t0.Add(landing), "not_unknown", nil, ""},
		{"a known refusal", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{row("a", StepFailed, NotLanded)}, t0.Add(landing), "not_unknown", nil, ""},
		{"an older try unknown", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{unknownRow(), completed("2")}, t0.Add(landing), "not_unknown", nil, ""},
		{"never sent", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{unsent}, t0.Add(landing), "never_sent", nil, ""},
		{"in flight", RunIncident, map[string]any{"node": "a", "landed": false}, []map[string]any{unknownRow()}, t0.Add(landing - time.Nanosecond), "in_flight", nil, ""},
	} {
		var queued []any
		rd := &txReader{recs: map[string]map[string]any{"v": {"definition": settleDef}}, rows: c.rows, now: c.now}
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: rd, Step: func(res, id string, patch map[string]any) error {
			queued = append(queued, res, id, patch)
			return nil
		}})
		req := model.Request{Action: MoveSettle, Old: map[string]any{"id": "r", "status": c.status, "flow_version_id": "v", "try": json.Number("2")}}
		rec := map[string]any{SettledKey: c.claim}
		err := settleRun(ctx, req, rec, landing)
		if got := codeOf(err); got != c.code || c.code == "" && err != nil {
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
			continue
		}
		switch {
		case c.code != "" && queued != nil:
			t.Errorf("%s: refused, and queued %v", c.name, queued)
		case c.code == "" && (len(queued) != 3 || queued[0] != ResStep || queued[1] != c.row || !jsonEq(queued[2], c.patch)):
			t.Errorf("%s: queued %v, want %s %v", c.name, queued, c.row, c.patch)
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
	outer := &model.Request{Action: MoveSettle, Actor: "ann", Kind: model.KindPerson, Via: "bot", Old: map[string]any{"id": "r"}}
	landed := func(m map[string]any) map[string]any {
		r := unknownRow()
		r["status"], r["outcome"] = StepCompleted, map[string]any{"ok": map[string]any{}}
		for k, v := range m {
			r[k] = v
		}
		return r
	}
	notLanded := unknownRow()
	notLanded["outcome"] = map[string]any{"no": map[string]any{"code": NotLanded}}
	other := unknownRow()
	other["outcome"] = map[string]any{"no": map[string]any{"code": CallNotAllowed}}
	noOK := unknownRow()
	noOK["status"] = StepCompleted
	known := unknownRow()
	known["outcome"] = map[string]any{"no": map[string]any{"code": NotLanded}}
	active := row("a", StepActive)
	active["flow_run_id"] = "r"
	for _, c := range []struct {
		name  string
		op    model.Op
		outer *model.Request
		old   map[string]any
		rec   map[string]any
		code  string // "" taken; "-" an error with no code
	}{
		{"landed", model.OpPatch, outer, unknownRow(), landed(nil), ""},
		{"not landed", model.OpUpdate, outer, unknownRow(), notLanded, ""},
		{"another move", model.OpPatch, &model.Request{Action: MoveRetry, Old: map[string]any{"id": "r"}}, unknownRow(), landed(nil), "not_settle"},
		{"another run", model.OpPatch, &model.Request{Action: MoveSettle, Old: map[string]any{"id": "q"}}, unknownRow(), landed(nil), "not_settle"},
		{"a create", model.OpCreate, outer, unknownRow(), landed(nil), "not_settle"},
		{"settled already", model.OpPatch, outer, known, landed(nil), "not_unknown"},
		{"active", model.OpPatch, outer, active, landed(nil), "not_unknown"},
		{"another code", model.OpPatch, outer, unknownRow(), other, "bad_claim"},
		{"completed with no outputs", model.OpPatch, outer, unknownRow(), noOK, "bad_claim"},
		{"the sends", model.OpPatch, outer, unknownRow(), landed(map[string]any{SendsKey: json.Number("2")}), "-"},
		{"the try", model.OpPatch, outer, unknownRow(), landed(map[string]any{"try": json.Number("3")}), "-"},
		{"the last send", model.OpPatch, outer, unknownRow(), landed(map[string]any{LastSentAtKey: now}), "-"},
	} {
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{now: now}})
		req := model.Request{Op: c.op, Outer: c.outer, Old: c.old}
		err := settledStep(ctx, req, c.rec)
		switch got := codeOf(err); {
		case c.code == "" && err != nil, c.code == "-" && (err == nil || got != ""), c.code != "" && c.code != "-" && got != c.code:
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
		case c.code == "" && (c.rec[SettledByKey] != "ann" || c.rec[SettledKindKey] != "person" || c.rec[SettledViaKey] != "bot" || c.rec[SettledAtKey] != model.TimeText(now)):
			t.Errorf("%s: the row records %v %v %v %v", c.name, c.rec[SettledByKey], c.rec[SettledKindKey], c.rec[SettledViaKey], c.rec[SettledAtKey])
		}
	}
	rec := landed(nil) // a principal with no agent: no via
	if err := settledStep(model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{now: now}}),
		model.Request{Op: model.OpPatch, Outer: &model.Request{Action: MoveSettle, Actor: "ann", Old: map[string]any{"id": "r"}}, Old: unknownRow()}, rec); err != nil || rec[SettledViaKey] != nil || rec[SettledKindKey] != nil {
		t.Errorf("no via, no kind: %v %v %v", err, rec[SettledViaKey], rec[SettledKindKey])
	}
}

// TestSent (FlowSettle.unsent_has_no_effect, FlowTry.resend_near_window_end_pays_twice): a send is recorded by the database's clock before it
// leaves; the first is sent whatever the clock, a later one only while now + L < sent_at + W, and past that the same write makes the step unknown.
func TestSent(t *testing.T) {
	t.Parallel()
	s := Sending{Window: time.Hour, Deadline: time.Minute} // L = 2 minutes
	active := func(sends string, first time.Time) map[string]any {
		r := map[string]any{"id": "s1", "node": "a", "try": json.Number("1"), "status": StepActive, SendsKey: json.Number(sends)}
		if !first.IsZero() {
			r[SentAtKey], r[LastSentAtKey] = first, first
		}
		return r
	}
	next := func(old map[string]any, sends string) map[string]any {
		r := map[string]any{}
		for k, v := range old {
			r[k] = v
		}
		r[SendsKey] = json.Number(sends)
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
		{"of an answered step", map[string]any{"status": StepFailed, SendsKey: json.Number("1")}, "2", t0, "bad_send", false},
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
		case c.unknown && (rec["status"] != StepFailed || !unknownOutcome(rec) || rec[SendsKey] != c.old[SendsKey] || rec[LastSentAtKey] != c.old[LastSentAtKey]):
			t.Errorf("%s: %v, want the step unknown and no send recorded", c.name, rec)
		case !c.unknown && (rec["status"] != StepActive || rec["outcome"] != nil || rec[LastSentAtKey] != model.TimeText(c.now)):
			t.Errorf("%s: %v, want the send recorded at %s", c.name, rec, c.now)
		case !c.unknown && c.old[SentAtKey] == nil && rec[SentAtKey] != model.TimeText(c.now):
			t.Errorf("%s: the first send is at %v", c.name, rec[SentAtKey])
		case !c.unknown && c.old[SentAtKey] != nil && rec[SentAtKey] != c.old[SentAtKey]:
			t.Errorf("%s: the first send moved to %v", c.name, rec[SentAtKey])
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
	unknown := map[string]any{"no": map[string]any{"code": OutcomeUnknown}}
	old := map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, SendsKey: json.Number("0")}
	for _, c := range []struct {
		name string
		req  model.Request
		rec  map[string]any
		code string
	}{
		{"an answer unknown", model.Request{Op: model.OpPatch, Old: old}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepFailed, "outcome": unknown}, "server_field"},
		{"a row made unknown", model.Request{Op: model.OpCreate}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepFailed, "outcome": unknown}, "server_field"},
		{"a row made sent", model.Request{Op: model.OpCreate}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, SendsKey: json.Number("1")}, "server_field"},
		{"a row made", model.Request{Op: model.OpCreate}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, SendsKey: json.Number("0")}, ""},
		{"a send", model.Request{Op: model.OpPatch, Old: old}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, SendsKey: json.Number("1")}, ""},
		{"two sends", model.Request{Op: model.OpPatch, Old: old}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, SendsKey: json.Number("2")}, "bad_send"},
	} {
		c.req.Handler = HandlerName
		if err := h(ctx, c.req, c.rec); codeOf(err) != c.code || c.code == "" && err != nil {
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
		}
	}
	if rec := map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": StepActive, SendsKey: json.Number("1")}; h(ctx, model.Request{Op: model.OpPatch, Old: old, Handler: HandlerName}, rec) != nil || rec[SentAtKey] != model.TimeText(t0) {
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
	for _, n := range []string{ResFlow, ResVersion, ResRun, ResStep, ResWait, ResScan, ResTask, "other"} {
		rs = append(rs, model.Resource{Name: n})
	}
	out := Hooks(rs, func(context.Context, model.Request) error { return nil }, nil, nil, func() Sending { return Sending{} })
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
	req := model.MarkStep(ctx, model.Request{Op: model.OpPatch, Outer: &model.Request{Action: MoveSettle, Old: map[string]any{"id": "r"}}, Old: map[string]any{"flow_run_id": "r", "status": StepCompleted}})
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
	for _, c := range []struct {
		name string
		rec  map[string]any
		want bool
	}{
		{"a wait timed out", failed(map[string]any{"code": IncidentWaitTimeout}), true},
		{"a wait with more", failed(map[string]any{"code": IncidentWaitTimeout, "status": 1}), false},
		{"an each too long", failed(map[string]any{"code": IncidentEachTooMany}), true},
		{"a call refused", failed(map[string]any{"code": CallNotAllowed, "status": 403}), true},
		{"a call with no status", failed(map[string]any{"code": CallNotAllowed}), false},
		{"not landed", failed(map[string]any{"code": NotLanded, "status": 422}), false},
		{"unknown", failed(map[string]any{"code": OutcomeUnknown, "status": 422}), false},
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
		req := model.Request{Action: c.action, Old: map[string]any{"id": "f", "active_version_id": c.from, ScheduleStartKey: c.stamp}}
		rec := map[string]any{"id": "f", "active_version_id": c.to, ActivatedKey: act, ScheduleStartKey: c.stamp}
		if err := scheduleStart(ctx, req, rec); err != nil || rec[ScheduleStartKey] != c.want {
			t.Errorf("%s: %v, the start %v, want %v", c.name, err, rec[ScheduleStartKey], c.want)
		}
	}
	rec := map[string]any{"active_version_id": "s1", ActivatedKey: act} // a create that names a version is an activation
	if err := scheduleStart(ctx, model.Request{}, rec); err != nil || rec[ScheduleStartKey] != act {
		t.Errorf("an activation at create: %v %v", err, rec[ScheduleStartKey])
	}
}

// TestTheBoundsOfADue: a schedule's due instant runs only after the start of the flow's schedule, never at it and never with none; a date only after
// the activation, and with no stamp nothing bounds it.
func TestTheBoundsOfADue(t *testing.T) {
	t.Parallel()
	const fid = "f"
	start := t0
	f := map[string]any{ScheduleStartKey: model.TimeText(start), ActivatedKey: model.TimeText(start)}
	for _, c := range []struct {
		name string
		err  error
		code string
	}{
		{"the start", afterStart(KeySchedule+fid+":"+model.TimeText(start), f), "before_start"},
		{"after it", afterStart(KeySchedule+fid+":"+model.TimeText(start.Add(time.Microsecond)), f), ""},
		{"no start", afterStart(KeySchedule+fid+":"+model.TimeText(start.Add(time.Hour)), map[string]any{}), "before_start"},
		{"no instant", afterStart(KeySchedule+fid+":soon", f), "before_start"},
		{"a date at the activation", afterActivation(AtKey(fid, "rec", start), f), "before_activation"},
		{"a date after it", afterActivation(AtKey(fid, "rec", start.Add(time.Microsecond)), f), ""},
		{"a date with no stamp", afterActivation(AtKey(fid, "rec", start), map[string]any{}), ""},
	} {
		if got := codeOf(c.err); got != c.code || c.code == "" && c.err != nil {
			t.Errorf("%s: %v, want %q", c.name, c.err, c.code)
		}
	}
}
