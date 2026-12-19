// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The wait step of the driver (docs/flow.md, "Waiting"). A wait has no row in flow_steps while it waits: its row in
// flow_waits is its state, made and settled by the Hook of flow_waits (internal/flow/wait.go), which reads the record and the database's clock.
// The row of the step is made once, when the wait has ended: completed as matched, or failed with the code of the incident.

// principalOf is the account the run (its record, or what a start knows of it) acts as: its Via is the whole chain, the accounts its starter acted
// through and the starter.
func principalOf(run map[string]any) Principal {
	var chain []string
	ids, _ := run["started_via"].([]any)
	for _, x := range ids {
		id, _ := x.(string)
		chain = append(chain, id)
	}
	return runPrincipal(flowStr(run, "flow_id"), flowStr(run, "id"), model.Chain(append(chain, flowStr(run, "started_by"))...))
}

// readAsRun reads a record as a client's get shows it to the caller of the hook it is called in (run is nil), or to the account the run acts as:
// masked by the `fields` of the rows, and not found when the rows refuse it. The context is the one z0.Allowed asks in.
// Law: FlowMask.hidden_never_steers_start
func readAsRun(ctx context.Context, resource, id string, run map[string]any) (map[string]any, bool, error) {
	get := model.GetterFrom(ctx)
	if get == nil {
		return nil, false, errors.New("flow: a masked read is asked outside a hook")
	}
	var p Principal
	switch a := model.ActorFrom(ctx); {
	case run != nil:
		p = principalOf(run)
	case a.Anonymous: // a visitor keeps its mark (the zero Principal)
	case a.ID == "": // an actor that is none and no visitor reads nothing
		return nil, false, nil
	default:
		p = principal(a)
	}
	qctx, ok := questionAs(ctx, p) // as z0.Allowed asks, so a question inside a question reads nothing
	if !ok {
		return nil, false, nil
	}
	return get(qctx, resource, id)
}

// pollEvery is P: the setting's, or a test's (tuning.flowWaitPollTest).
func (r *flowRunner) pollEvery() time.Duration {
	if d := r.e.tune.waitPoll(); d > 0 {
		return d
	}
	return flowWaitPoll.Get(r.ctx)
}

// nextLook is when the run's own row looks at a wait again: min(deadline, now + P), never now (the database's clock may be behind this one).
func (r *flowRunner) nextLook(w map[string]any) time.Time {
	now := wall()
	at := now.Add(r.pollEvery())
	if d, err := time.Parse(time.RFC3339Nano, flowStr(w, "deadline")); err == nil && d.Before(at) {
		at = d
	}
	if !at.After(now) {
		at = now.Add(time.Second)
	}
	return at
}

// faultCodes are the codes of the faults of a refused write.
func faultCodes(m map[string]any) []string {
	var out []string
	list, _ := m["errors"].([]any)
	for _, x := range list {
		e, _ := x.(map[string]any)
		out = append(out, flowStr(e, "code"))
	}
	return out
}

// waitRow is the latest try of the wait of a node and its version; none (nil, ok) when the run has not registered it.
func (r *flowRunner) waitRow(node string) (w map[string]any, tag string, ok bool) {
	page, _, ok := r.get("/flow_waits?limit=200&flow_run_id=" + url.QueryEscape(r.id))
	if !ok {
		return nil, "", false
	}
	items, _ := page["items"].([]any)
	var last map[string]any
	for _, x := range items {
		if m, _ := x.(map[string]any); m != nil && flowStr(m, "node") == node && (last == nil || tryOf(m) > tryOf(last)) {
			last = m
		}
	}
	if last == nil {
		return nil, "", true
	}
	return r.get("/flow_waits/" + flowStr(last, "id"))
}

// wait does a wait step: registers the wait, asks the Hook to settle it, or, once it has ended, makes the row of the step in the end it came to. Its
// `when` is judged when it registers, at the instant the wait row keeps, and never again while that row stands: a `when` that reads now and turns
// FALSE in the middle of the wait never skips it (retried says the step's failed row of a lower try was made again: it is not judged then either).
// Law: FlowSteps.when_kept_at_stored_instant
func (r *flowRunner) wait(tag string, def any, steps []fl.Step, s fl.Step, rd fl.Reading, runTry int, retried bool) (bool, error) {
	w, wtag, ok := r.waitRow(s.ID)
	if !ok {
		return false, r.later()
	}
	// none, or a wait that ended badly and the operator retried: it waits again, decided now
	if w == nil || tryOf(w) < runTry && flowStr(w, "status") != fl.WaitWaiting && flowStr(w, "status") != fl.WaitMatched {
		at := stepInstant()
		if s.When != nil && !retried {
			switch t, err := fl.Judge(s.When, at, r.e.ops.FoldOf(def), r.e.ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.WhyWhen, s.ID) //mutant:equivalent negate-bool the run is an incident: a drive again reads it and stops
			case t == model.TriFalse:
				return r.skip(s, runTry, at)
			}
		}
		return r.register(tag, def, steps, s, rd, runTry, at)
	}
	try, at := tryOf(w), fl.DecidedAt(w)
	switch flowStr(w, "status") {
	case fl.WaitWaiting:
		switch res, err := r.trySettle(w, wtag, ""); {
		case err != nil:
			return false, err
		case res == settled || res == reread:
			return true, nil
		case res == notYet:
			return false, RetryAt(r.nextLook(w))
		}
		return false, nil // the run is not running: a move of a person wakes it again
	case fl.WaitMatched:
		return r.endStep(s, try, fl.StepCompleted, map[string]any{"ok": map[string]any{"outcome": fl.WaitMatched}}, at)
	case fl.WaitTimeout:
		return r.endStep(s, try, fl.StepFailed, noCode(fl.IncidentWaitTimeout), at)
	case fl.WaitGone:
		return r.endStep(s, try, fl.StepFailed, noCode(cmp.Or(flowStr(w, "ended_code"), fl.IncidentWaitRecordGone)), at)
	}
	return false, nil // cancelled: a move of a person ends the run
}

func noCode(code string) map[string]any { return map[string]any{"no": map[string]any{"code": code}} }

// endStep makes the row of the wait step decided at at, over, in one write (a second runner meets 409 and reads the rows again): its `end` reads
// the instant its `when` was judged at.
func (r *flowRunner) endStep(s fl.Step, try int, status string, outcome map[string]any, at time.Time) (bool, error) {
	b := stepBody(r.id, s, try, "", at)
	b["status"], b["outcome"] = status, outcome
	return r.makeRow(b)
}

// register makes the wait of the step decided at at, which the wait row keeps: the Hook binds nothing, reads the record as the run's account and
// judges `until` in the same transaction as the create, so what was written before the run got here is seen at once. A record that is gone or
// unreadable, or a run that is no longer running, is a refused create: the first ends the step in an incident, the second ends the delivery.
func (r *flowRunner) register(tag string, def any, steps []fl.Step, s fl.Step, rd fl.Reading, try int, at time.Time) (bool, error) {
	v, ok := fl.Value(s.Wait.ID, false, r.e.ops.Env(def, steps, rd, at)) //mutant:equivalent negate-bool an id is a reference, read as stored: no number in it
	target, _ := v.(string)
	if !ok || target == "" { // a reference to a step that did not complete, or to a NULL: nothing to wait for
		return false, r.incident(tag, fl.WhyValue, s.ID)
	}
	body := map[string]any{
		"flow_run_id": r.id, "node": s.ID, "try": try, "resource": s.Wait.Resource, "target_id": target, "until": s.Wait.UntilRaw,
		"deadline": wall().UTC().Format(time.RFC3339), "deadline_kind": fl.DeadlineDuration, // the Hook writes both from its own clock and the definition
		fl.DecidedAtKey: model.TimeText(at), // the instant the `when` was judged at, never the Hook's clock
	}
	code, m, _ := r.do(r.ctx, "POST", "/flow_waits", body)
	switch code {
	case http.StatusCreated:
		if flowStr(m, "status") == fl.WaitWaiting {
			return false, RetryAt(r.nextLook(m))
		}
		return true, nil
	case http.StatusConflict:
		return true, nil
	case http.StatusUnprocessableEntity:
		codes := faultCodes(m)
		for _, c := range fl.WaitIncidents {
			if slices.Contains(codes, c) {
				return r.endStep(s, try, fl.StepFailed, noCode(c), at)
			}
		}
		if slices.Contains(codes, "not_running") {
			return false, nil
		}
	}
	return r.bookkeeping(code)
}

type settleResult int

const (
	settled settleResult = iota // the Hook ended the wait
	notYet                      // the record does not meet `until` and the deadline has not come: nothing was written
	reread                      // another runner was first
	halted                      // the run is not running
)

// trySettle asks the Hook of the wait to end it, with the version of the row read; by is the id of the event that woke the run, empty for the poll.
func (r *flowRunner) trySettle(w map[string]any, tag, by string) (settleResult, error) {
	body := map[string]any{"woken_by": nil}
	if by != "" {
		body["woken_by"] = by
	}
	code, m, _ := r.do(r.ctx, "PATCH", "/flow_waits/"+flowStr(w, "id"), body, "If-Match", tag)
	codes := faultCodes(m)
	switch {
	case code == 200:
		return settled, nil
	case code == 412 || code == 409 || code == 422 && slices.Contains(codes, "not_waiting"):
		return reread, nil
	case code == 422 && slices.Contains(codes, fl.WaitNotDue):
		return notYet, nil
	case code == 422 && slices.Contains(codes, "not_running"):
		return halted, nil
	case code >= 400 && code < 500 && code != 408 && code != 429:
		return halted, fmt.Errorf("flow: the wait %s was refused: %d", flowStr(w, "id"), code)
	}
	return halted, r.later()
}

// wake is the delivery of a write of a record some run waits for: it asks the Hook to settle each wait on the record, and drives the run whose
// wait ended. It never asks to be delivered again: a wait it does not end is the poll's (the run's own row), and a settle it did not see through
// is finished by the poll within P. The runs are driven here only to be quick.
func (r *flowRunner) wake(ev Event) error {
	page, _, ok := r.get("/flow_waits?limit=200&status=" + fl.WaitWaiting + "&target_id=" + url.QueryEscape(ev.RecordID)) // an id is of one resource
	if !ok {
		return errors.New("flow: the waits for a record could not be read")
	}
	var first error
	items, _ := page["items"].([]any)
	for _, x := range items {
		item, _ := x.(map[string]any)
		if flowStr(item, "resource") != ev.Resource {
			continue
		}
		w, tag, ok := r.get("/flow_waits/" + flowStr(item, "id"))
		if !ok {
			first = firstErr(first, errors.New("flow: a wait could not be read"))
			continue
		}
		res, err := r.trySettle(w, tag, ev.ID)
		if err != nil || res != settled {
			first = firstErr(first, err)
			continue
		}
		run := &flowRunner{e: r.e, ctx: r.ctx, api: r.api, id: flowStr(w, "flow_run_id")}
		var wait *outbox.WaitError
		if err := run.driveSafe(); err != nil && !errors.As(err, &wait) {
			first = firstErr(first, err)
		}
	}
	return first
}

func firstErr(first, err error) error {
	if first != nil {
		return first
	}
	return err
}
