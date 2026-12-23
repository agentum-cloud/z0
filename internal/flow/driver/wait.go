// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The wait step of the driver (docs/flow.md, "Waiting"). A wait has no row in flow_steps while it waits: its row in
// flow_waits is its state, made and ended by the Hook of flow_waits (internal/flow/wait.go), which reads the record and the database's clock.
// The row of the step is made once, when the wait has ended: completed as matched, or failed with the code of the incident.

// ChainOf is the chain of the run (its record, or what a start knows of it), the Via of its account (the root's principalOf): the accounts its starter acted
// through, then the starter.
func ChainOf(run map[string]any) string {
	var chain []string
	ids, _ := run["started_via"].([]any)
	for _, x := range ids {
		id, _ := x.(string)
		chain = append(chain, id)
	}
	return model.Chain(append(chain, Str(run, "started_by"))...)
}

// pollEvery is P: the setting's, or a test's (Tuning.FlowWaitPoll).
func (r *Runner) pollEvery() time.Duration {
	if d := r.Engine.Tune.WaitPoll(); d > 0 {
		return d
	}
	return r.Engine.Host.WaitPoll(r.Ctx)
}

// nextLook is when the wait's own row looks at the wait w again: min(deadline, t0 + k·P), the first such instant after now, where t0 is the
// instant the wait was made. Every due is an instant of the clock the Hook wrote the wait by (its created_at plus whole periods, or its
// deadline); this instance's clock only picks k. A deadline this clock has passed while the Hook's had not (it said not yet) is looked at a
// second later, never now.
// Law: FlowWait.own_row_due
func (r *Runner) nextLook(w map[string]any) time.Time {
	now, p := wall(), r.pollEvery()
	t0, err := time.Parse(time.RFC3339Nano, Str(w, "created_at"))
	if err != nil || t0.After(now) {
		t0 = now
	}
	at := t0.Add(p * (now.Sub(t0)/p + 1))
	if d, err := time.Parse(time.RFC3339Nano, Str(w, "deadline")); err == nil && d.Before(at) {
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
		out = append(out, Str(e, "code"))
	}
	return out
}

// waitRow is the latest try of the wait of a node and its version; none (nil, ok) when the run has not registered it.
func (r *Runner) waitRow(node string) (w map[string]any, tag string, ok bool) {
	page, _, ok := r.Get("/flow_waits?limit=200&flow_run_id=" + url.QueryEscape(r.ID))
	if !ok {
		return nil, "", false
	}
	items, _ := page["items"].([]any)
	var last map[string]any
	for _, x := range items {
		if m, _ := x.(map[string]any); m != nil && Str(m, "node") == node && (last == nil || tryOf(m) > tryOf(last)) {
			last = m
		}
	}
	if last == nil {
		return nil, "", true
	}
	return r.Get("/flow_waits/" + Str(last, "id"))
}

// wait does a wait step: registers the wait, asks the Hook to end it, or, once it has ended, makes the row of the step in the end it came to. Its
// `when` is judged when it registers, at the instant the wait row keeps, and never again while that row stands: a `when` that reads now and turns
// FALSE in the middle of the wait never skips it (retried says the step's failed row of a lower try was made again: it is not judged then either).
// Law: FlowSteps.when_kept_at_stored_instant
func (r *Runner) wait(tag string, def any, steps []fl.Step, s fl.Step, rd fl.Reading, runTry int, retried bool) (bool, error) {
	w, wtag, ok := r.waitRow(s.ID)
	if !ok {
		return false, r.later()
	}
	// none, or a wait that ended badly and the operator retried: it waits again, decided now
	if w == nil || tryOf(w) < runTry && Str(w, "status") != fl.WaitWaiting && Str(w, "status") != fl.WaitMatched {
		at := StepInstant()
		if s.When != nil && !retried {
			switch t, err := fl.Judge(s.When, at, r.Engine.Ops.FoldOf(def), r.Engine.Ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.IncidentWhen, s.ID) //mutant:equivalent negate-bool the run is an incident: a drive again reads it and stops
			case t == model.TriFalse:
				return r.Skip(s, runTry, at)
			}
		}
		return r.Register(tag, def, steps, s, rd, runTry, at)
	}
	if Str(w, "status") == fl.WaitWaiting {
		// One look, for a drive that comes while the wait waits (a resume after its deadline): never a RetryAt, since only the wait's own row
		// looks at it again, and its end leaves the row that drives the run on.
		switch res, err := r.tryEndWait(w, wtag, ""); {
		case err != nil:
			return false, err
		case res == reread:
			return true, nil
		}
		return false, nil // ended (its row drives on), not yet (its own row looks), or the run is not running (a move of a person drives it)
	}
	if status, outcome, ok := fl.WaitEnd(w); ok { // the one end the Hook of the step takes over this wait
		return r.EndStep(s, tryOf(w), status, outcome, fl.DecidedAt(w))
	}
	return false, nil // cancelled: a move of a person ends the run
}

func NoCode(code string) map[string]any { return map[string]any{"no": map[string]any{"code": code}} }

// EndStep makes the row of the wait step decided at at, over, in one write (a second runner meets 409 and reads the rows again): its `end` reads
// the instant its `when` was judged at.
func (r *Runner) EndStep(s fl.Step, try int, status string, outcome map[string]any, at time.Time) (bool, error) {
	b := stepBody(r.ID, s, try, "", at)
	b["status"], b["outcome"] = status, outcome
	return r.MakeRow(b)
}

// Register makes the wait of the step decided at at, which the wait row keeps: the Hook binds nothing, reads the record as the run's account and
// judges `until` in the same transaction as the create, so what was written before the run got here is seen at once. A record that is gone or
// unreadable, or a run that is no longer running, is a refused create: the first ends the step in an incident, the second ends the delivery. A
// wait registered by another drive (409) or a try another drive decided (decided) is read again.
func (r *Runner) Register(tag string, def any, steps []fl.Step, s fl.Step, rd fl.Reading, try int, at time.Time) (bool, error) {
	v, ok := fl.Value(s.Wait.ID, false, r.Engine.Ops.Env(def, steps, rd, at)) //mutant:equivalent negate-bool an id is a reference, read as stored: no number in it
	target, _ := v.(string)
	if !ok || target == "" { // a reference to a step that did not complete, or to a NULL: nothing to wait for
		return false, r.incident(tag, fl.IncidentValue, s.ID)
	}
	body := map[string]any{
		"flow_run_id": r.ID, "node": s.ID, "try": try, "resource": s.Wait.Resource, "record_id": target, "until": s.Wait.UntilRaw,
		"deadline": wall().UTC().Format(time.RFC3339), "deadline_kind": fl.DeadlineDuration, // the Hook writes both from its own clock and the definition
		fl.FieldDecidedAt: model.TimeText(at), // the instant the `when` was judged at, never the Hook's clock
	}
	code, m, _ := r.Do(r.Ctx, "POST", "/flow_waits", body)
	switch code {
	case http.StatusCreated:
		return Str(m, "status") != fl.WaitWaiting, nil // waiting: the create left the wait's own row, which looks at it; this drive ends
	case http.StatusConflict:
		return true, nil
	case http.StatusUnprocessableEntity:
		if overtaken(code, m) { // another drive decided the try (a step row of it is there): the rows changed
			return true, nil
		}
		codes := faultCodes(m)
		for _, c := range fl.WaitIncidents {
			if slices.Contains(codes, c) {
				return r.EndStep(s, try, fl.StepFailed, NoCode(c), at)
			}
		}
		if slices.Contains(codes, fl.FaultRunNotRunning) {
			return false, nil
		}
	}
	return r.bookkeeping(code)
}

type waitResult int

const (
	waitEnded waitResult = iota // the Hook ended the wait
	notYet                      // the record does not meet `until` and the deadline has not come: nothing was written
	reread                      // another runner was first
	halted                      // the run is not running
)

// tryEndWait asks the Hook of the wait to end it, with the version of the row read; by is the id of the event that woke the run, empty for the poll.
func (r *Runner) tryEndWait(w map[string]any, tag, by string) (waitResult, error) {
	body := map[string]any{fl.FieldWakeEventID: nil}
	if by != "" {
		body[fl.FieldWakeEventID] = by
	}
	code, m, _ := r.Do(r.Ctx, "PATCH", "/flow_waits/"+Str(w, "id"), body, "If-Match", tag)
	codes := faultCodes(m)
	switch {
	case code == 200:
		return waitEnded, nil
	case code == 412 || code == 409 || code == 422 && slices.Contains(codes, fl.FaultNotWaiting):
		return reread, nil
	case code == 422 && slices.Contains(codes, fl.FaultNotDue):
		return notYet, nil
	case code == 422 && slices.Contains(codes, fl.FaultRunNotRunning):
		return halted, nil
	case code >= 400 && code < 500 && code != 408 && code != 429:
		return halted, fmt.Errorf("flow: the wait %s was refused: %d", Str(w, "id"), code)
	}
	return halted, r.later()
}

// Wake is the delivery of a write of a record some run waits for: it asks the Hook to end each wait on the record, and nothing else. It never
// asks to be delivered again and moves no row: a wait it does not end is its own row's to look at, and an end leaves the row that drives the run.
// Law: FlowWait.polled_by_own_registration
func (r *Runner) Wake(ev model.Event) error {
	page, _, ok := r.Get("/flow_waits?limit=200&status=" + fl.WaitWaiting + "&record_id=" + url.QueryEscape(ev.RecordID)) // an id is of one resource
	if !ok {
		return errors.New("flow: the waits for a record could not be read")
	}
	var first error
	items, _ := page["items"].([]any)
	for _, x := range items {
		item, _ := x.(map[string]any)
		if Str(item, "resource") != ev.Resource {
			continue
		}
		w, tag, ok := r.Get("/flow_waits/" + Str(item, "id"))
		if !ok {
			first = firstErr(first, errors.New("flow: a wait could not be read"))
			continue
		}
		if _, err := r.tryEndWait(w, tag, ev.ID); err != nil {
			first = firstErr(first, err)
		}
	}
	return first
}

// Poll is the delivery of the wait's own row (flowPollTag), which its create left when it ended waiting (ev.RecordID is the wait): it ends
// that wait alone and answers that wait's RetryAt or none, never a drive's. Not yet, it answers min(deadline, t0 + k·P); a wait no longer waiting
// ends its row. A run that is not running (paused) is looked at as a waiting run is until the deadline, then once more, at deadline + P (this
// clock's), and the row ends at that look if the run is still not running: a resume that lands while this clock is past the deadline and the
// database's is not (its drive finds the wait not due, and leaves it to this row) is met by that one look, at most P late. A resume after
// the row ended reads the database's clock at or past the deadline, and its drive ends the wait. That rests on one assumption about the
// world: this instance's clock and the database's are less than P apart. An end refused for a reason no waiting mends (the run or its version gone, the node no wait) makes the run an incident, as
// its own drive did before the wait had a row. An end it makes leaves the row that drives the run (Match): this delivery drives nothing.
// Law: FlowWait.row_ends
func (r *Runner) Poll(ev model.Event) error {
	code, w, tag := r.Do(r.Ctx, "GET", "/flow_waits/"+url.PathEscape(ev.RecordID), nil)
	switch {
	case code == http.StatusOK:
	case readRefused(code):
		return nil
	default:
		return r.later()
	}
	if Str(w, "status") != fl.WaitWaiting {
		return nil
	}
	res, err := r.tryEndWait(w, tag, "")
	var wait *outbox.WaitError
	switch {
	case errors.As(err, &wait):
		return err
	case err != nil:
		slog.Warn("flow: the end of a wait was refused", "wait", ev.RecordID, "error", err.Error())
		return (&Runner{Engine: r.Engine, Ctx: r.Ctx, API: r.API, ID: Str(w, "flow_run_id")}).stuck(fl.IncidentDriver, Str(w, "node"))
	case res == reread: // another end was first, or this one could not be serialized: read again
		return r.later()
	case res == halted: // the run is not running
		d, err := time.Parse(time.RFC3339Nano, Str(w, "deadline"))
		last := d.Add(r.pollEvery())
		switch {
		case err != nil || !last.After(wall()): // the look at deadline + P, or later
			return nil
		case !d.After(wall()): // past the deadline: the one look left
			return &outbox.WaitError{At: last}
		}
		return &outbox.WaitError{At: r.nextLook(w)}
	case res == notYet:
		return &outbox.WaitError{At: r.nextLook(w)}
	}
	return nil
}

func firstErr(first, err error) error {
	if first != nil {
		return first
	}
	return err
}
