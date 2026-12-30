// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The settle of a step whose outcome is unknown (docs/flow.md, "Settle"): a person who looked at the target says the call landed or did not. z0
// cannot read what the person read, so it takes the claim only where nothing it knows says otherwise: a row that was sent and has no stored outcome,
// once, and only after the last send + L, when no request of the step can still land. Of a claim z0 takes the landed bit alone: the outputs it
// stores are its own read, never the settler's.

// settleRun is the action settle of a run that is an incident: the claim (the run's Input `settlement`) names the node of the step (an item's node
// for a step of an each, undo:<step> for an undo), and the latest row of that node must be open (sent, no stored outcome: active with a send, or
// failed outcome_unknown), and the database's clock at or after its last send + landing. Landed stores the outputs settledOutputs computes. The row
// is written by a step of this action (settledStep), in its transaction; the run stays an incident, from which `retry` goes on (a step that landed is
// not sent again; one that did not is sent under the next try's key) and `compensate` undoes what landed.
// Law: FlowSettle.settle_is_read_reopen
func settleRun(ctx context.Context, req model.Request, rec map[string]any, landing time.Duration, ops Ops, read ReadAs) error {
	if versionlife.Str(req.Old, "status") != RunIncident {
		return model.FieldError{Field: "/status", Code: "not_incident", Detail: "a step is settled while its run is an incident"}
	}
	c, _ := rec[FieldSettlement].(map[string]any)
	node, _ := c["node"].(string)
	landed, isBool := c["landed"].(bool)
	outs, hasOuts := c["outputs"]
	for k := range c {
		if k != "node" && k != "landed" && k != "outputs" {
			return badClaim("a claim has no member " + k)
		}
	}
	switch {
	case node == "" || !isBool:
		return badClaim(`a claim is {"node": the step's node, "landed": true or false, "outputs": the step's outputs, when it landed, or left out}`)
	case !landed && hasOuts:
		return badClaim("a step that did not land has no outputs")
	}
	run := versionlife.Str(req.Old, "id")
	rows, err := allSteps(model.ReaderFrom(ctx), run, model.CondEq("node", node))
	if err != nil {
		return err
	}
	row := latestRows(slices.DeleteFunc(rows, func(r map[string]any) bool { return versionlife.Str(r, "node") != node }))[node]
	switch status := versionlife.Str(row, "status"); {
	case status != StepActive && (status != StepFailed || !unknownOutcome(row)):
		return model.FieldError{Field: "/" + FieldSettlement, Code: "not_unknown", Detail: "the step has no unknown outcome: it was answered, settled already, or is no step of the run"}
	case instant(row[FieldSentAt]).IsZero() || instant(row[FieldLastSentAt]).IsZero():
		return model.FieldError{Field: "/" + FieldSettlement, Code: "never_sent", Detail: "the step was never sent: nothing of it can have landed"}
	}
	now, err := model.NowFrom(ctx)
	if err != nil {
		return err
	}
	if until := instant(row[FieldLastSentAt]).Add(landing); now.Before(until) { // the LAST send: a request sent again may land until then
		return model.FieldError{Field: "/" + FieldSettlement, Code: "in_flight", Detail: "a request of the step may still land until " + model.TimeText(until) + ": look at the target after it, then settle"}
	}
	patch := map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": IncidentNotLanded}}}
	if landed {
		m, err := settledOutputs(ctx, req.Old, node, outs, ops, read)
		if err != nil {
			return err
		}
		return model.QueueFlowAnswer(ctx, versionlife.Str(row, "id"), AnswerSnapshot(row, map[string]any{"ok": m}))
	}
	return model.QueueStep(ctx, model.ResFlowStep, versionlife.Str(row, "id"), patch)
}

// AnswerSnapshot is the writable state of a completed step. Its outputs are
// whole JSON values. A merge patch would delete their explicit null members.
// Keep the identity, send count and precondition. The engine keeps its stamps.
func AnswerSnapshot(row, outcome map[string]any) map[string]any {
	body := map[string]any{"status": StepCompleted, "outcome": outcome}
	for _, key := range []string{"flow_run_id", "node", "try", "if_match", FieldDecidedAt, FieldSends} {
		if value, present := row[key]; present {
			body[key] = value
		}
	}
	return body
}

// badClaim is the refusal of a claim z0 does not take.
func badClaim(detail string) error {
	return model.FieldError{Field: "/" + FieldSettlement, Code: "bad_claim", Detail: detail}
}

// settledOutputs are the outputs a landed settle of node stores, given the claimed ones: z0's own read, never the claim's (FlowSettle).
//   - A call on the record its request names, whose answer is that record (a get, an update, a patch, an action): the claim carries each output the
//     step declares, or leaves them out whole; one that keeps the answer's id must be that record's id; every output is then read from the record as
//     the run's account reads it now (a record it may not read, or that is gone, refuses the claim). Left out is the claim that names the right
//     record, so nothing is lost but the word of the settler on which record they looked at: a page names it before it asks.
//   - Any other call (a create: no record of z0 keeps the Idempotency-Key or the request id it was made under, so z0 cannot tell which record it made;
//     an evaluate; a call whose answer is no record) and an undo: the claim carries no outputs, and is refused when any reference of the version
//     reads one of the step (readsStep).
//
// Law: FlowSettle.settle_outputs_observed
func settledOutputs(ctx context.Context, run map[string]any, node string, claim any, ops Ops, read ReadAs) (map[string]any, error) {
	m, isMap := claim.(map[string]any)
	if claim == nil {
		m, isMap = map[string]any{}, true
	}
	if !isMap {
		return nil, badClaim("outputs is an object")
	}
	if strings.HasPrefix(node, UndoPrefix) { // an undo declares no outputs, and no reference names its node
		if len(m) > 0 {
			return nil, badClaim("an undo has no outputs")
		}
		return map[string]any{}, nil
	}
	def, steps, rows, err := stepsAndRows(ctx, run)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(steps, func(s Step) bool { return s.ID == node })
	if i < 0 || steps[i].Operation == "" {
		return nil, badClaim("the node is no call step of the version of the run")
	}
	s := steps[i]
	op, res, found := ops.Find(s.Operation)
	if !found || s.Operation == EvaluateID || op.Op == model.OpCreate || op.Result != model.ResultRecord || !strings.Contains(op.Path, "{id}") {
		if err := blindOutputs(ctx, run, s, m); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	}
	names := make([]string, 0, len(s.Outputs))
	for n := range s.Outputs {
		names = append(names, n)
	}
	slices.Sort(names)
	// left out, it is the claim that names the record the call named; what cannot be read is refused below as ever (FlowSettle.absent_refused_unreadable)
	// Law: FlowSettle.absent_is_the_right_claim
	if claim != nil && (len(m) != len(names) || slices.ContainsFunc(names, func(n string) bool { _, has := m[n]; return !has })) {
		return nil, badClaim("a step that landed carries each output it declares and no other, or no outputs at all: " + strings.Join(names, ", "))
	}
	latest := latestRows(rows)
	in, _ := run["input"].(map[string]any)
	rd := Reading{Input: in, Done: map[string]map[string]any{}}
	historical := func(id string) (versionlife.Evaluation, error) {
		v, found, err := model.ReaderFrom(ctx).Get(model.ResDecisionVersion, id)
		if !found || err != nil {
			return versionlife.Evaluation{}, err
		}
		return AnswerSource(v), nil
	}
	for _, x := range steps {
		if valid, err := x.Restored(def, latest[x.ID], historical); err != nil {
			return nil, err
		} else if !valid {
			return nil, badClaim("the run has an unverified decision answer")
		}
		if out, ok := Kept(x, latest[x.ID]); ok {
			rd.Done[x.ID] = out
		}
	}
	// as its row sent it
	v, ok := Value(s.Parameters["id"], false, ops.Env(def, steps, ItemReading(s, steps, latest, rd), DecidedAt(latest[node]))) //mutant:equivalent negate-bool an id is no number: a decimal field changes nothing of it
	id, _ := v.(string)
	if !ok || id == "" {
		return nil, errors.New("flow: the record a settled step acts on cannot be read from its run") // it was sent with it: a fault, not a claim
	}
	for _, n := range names {
		if claim != nil && s.Outputs[n] == "id" && fmt.Sprint(m[n]) != id {
			return nil, badClaim("the output " + n + " is the id of the record the step acts on") // never that id: the settler may not read the record
		}
	}
	if len(names) == 0 {
		return map[string]any{}, nil
	}
	got, found, err := read(ctx, res.Name, id, run)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, badClaim("the account of the flow cannot read the record the step acts on: its outputs cannot be read")
	}
	out := make(map[string]any, len(names))
	for _, n := range names {
		if value, present := got[s.Outputs[n]]; present {
			out[n] = value
		}
	}
	return out, nil
}

// blindOutputs is the settle of a step whose outputs z0 cannot read back: landed with none, and only when nothing of the run's version reads one.
// Law: FlowSettle.blind_step_no_outputs
func blindOutputs(ctx context.Context, run map[string]any, s Step, claim map[string]any) error {
	if len(claim) > 0 {
		return badClaim("z0 cannot read back what this call made: a step of it that landed carries no outputs")
	}
	ver, _, err := model.ReaderFrom(ctx).Get(model.ResFlowVersion, versionlife.Str(run, "flow_version_id"))
	if err != nil {
		return err
	}
	id := s.ID
	if s.Sub != "" { // a step of an item is read by the steps of its body under its own id
		id = s.Sub
	}
	if readsStep(ver["definition"], id) {
		return badClaim("an output of the step is read later (a step, a condition or an undo), and z0 cannot read back what the call made: settle it not landed, or terminate the run")
	}
	return nil
}

// A settlement without outputs requires positive evidence that no step reads one.
// An unreadable term or definition cannot provide that evidence.
// Law: FlowSettle.blind_step_no_outputs
func readsStep(def any, id string) bool {
	found := false
	prefix := "$steps." + id + "."
	err := walkSteps(def, func(s Step) {
		if found {
			return
		}
		if err := s.reads(func(site condition.ReadSite) {
			if strings.HasPrefix(site.Name, prefix) {
				found = true
			}
		}); err != nil {
			found = true
		}
	})
	return err != nil || found
}

// settledStep is the write of a step row that the settle of its run queues (settleRun): the row of that run that is open (sent, no stored outcome)
// becomes completed with the outputs z0 computed, or failed not_landed, and records who settled (the principal of the action, its kind and the accounts
// it acted through) and when (the database's clock). It keeps everything else; a row that is no longer open (a second settle) is refused.
// Law: FlowSettle.second_settle_loses
func settledStep(ctx context.Context, req model.Request, rec map[string]any) error {
	outer := req.Outer
	o, _ := rec["outcome"].(map[string]any)
	ok, isOK := o["ok"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	landed := rec["status"] == StepCompleted && len(o) == 1 && isOK && ok != nil
	notLanded := rec["status"] == StepFailed && len(o) == 1 && len(no) == 1 && no["code"] == IncidentNotLanded
	switch {
	case outer.Action != ActionSettle || req.Op != model.OpPatch && req.Op != model.OpUpdate || versionlife.Str(req.Old, "flow_run_id") != versionlife.Str(outer.Old, "id"):
		return model.FieldError{Field: "/status", Code: "not_settle", Detail: "a client writes a step only by the settle of its run"}
	case !openRow(req.Old):
		return model.FieldError{Field: "/status", Code: "not_unknown", Detail: "a step is settled once, from an unknown outcome"}
	case !landed && !notLanded:
		return model.FieldError{Field: "/outcome", Code: "bad_claim", Detail: "a settle makes the step completed with its outputs, or failed not_landed"}
	}
	for _, k := range []string{"flow_run_id", "node", "try", "if_match", FieldSends, FieldSentAt, FieldLastSentAt} {
		if !versionlife.SameJSON(req.Old[k], rec[k]) {
			return errors.New(k + ": a settle writes the outcome of a step and nothing else")
		}
	}
	now, err := model.NowFrom(ctx)
	if err != nil {
		return err
	}
	rec[FieldSettledBy], rec[FieldSettledKind], rec[FieldSettledVia], rec[FieldSettledAt] = orNil(outer.Actor), orNil(string(outer.Kind)), orNil(outer.Via), model.TimeText(now)
	return nil
}

// orNil is s, or nil for "": a field with nothing to say is empty.
func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// FaultBadSend is the code of a write that records a send other than the next one of an active step with no answer: for the driver, another drive
// recorded a send since its read, and it reads the rows again.
const FaultBadSend = "bad_send"

// sent records one send of a step row before its request leaves, in a write the engine commits first, by the database's clock: sends goes up by
// one, sent_at is the first send of the try and last_sent_at this one. A row sent before is sent again under its key only while now + L < sent_at +
// W: past that the app it calls may have forgotten the key, so the same write makes the step failed outcome_unknown and nothing is sent (a person
// settles it). A row never sent is sent whatever the clock: nothing of it can have landed.
// Law: FlowSettle.unsent_has_no_effect
func sent(ctx context.Context, req model.Request, rec map[string]any, s Sending) error {
	if intOf(rec[FieldSends]) != intOf(req.Old[FieldSends])+1 || req.Old["status"] != StepActive || rec["status"] != StepActive || rec["outcome"] != nil {
		return model.FieldError{Field: "/" + FieldSends, Code: FaultBadSend, Detail: "a send is recorded one at a time, of an active step with no answer"}
	}
	now, err := model.NowFrom(ctx)
	if err != nil {
		return err
	}
	switch first := instant(req.Old[FieldSentAt]); {
	case first.IsZero():
		rec[FieldSentAt] = model.TimeText(now)
	case !now.Add(s.Landing()).Before(first.Add(s.Window)):
		rec[FieldSends], rec["status"], rec["outcome"] = req.Old[FieldSends], StepFailed, map[string]any{"no": map[string]any{"code": IncidentOutcomeUnknown}}
		return nil
	}
	rec[FieldLastSentAt] = model.TimeText(now)
	return nil
}
