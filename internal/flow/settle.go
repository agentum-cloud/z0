// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The settle of a step whose outcome is unknown (docs/flow.md, "Settle"): a person who looked at the target says the call landed, with what it
// answered, or did not. z0 cannot read what the person read, so it takes the claim only where nothing it knows says otherwise: a row that was
// sent, whose outcome is unknown, once, and only after the last send + L, when no request of the step can still land.

// settleRun is the move settle of a run that is an incident: the claim (the run's Input `settled`) names the node of the step (an item's node
// for a step of an each, undo:<step> for an undo), and the latest row of that node must be failed outcome_unknown and sent, and the database's
// clock at or after its last send + landing. Landed carries every output the step declares and no other. The row is written by a step of this
// move (settledStep), in its transaction; the run stays an incident, from which `retry` goes on (a step that landed is not sent again; one that
// did not is sent under the next try's key) and `compensate` undoes what landed.
// Law: FlowSettle.settle_is_read_reopen
func settleRun(ctx context.Context, req model.Request, rec map[string]any, landing time.Duration) error {
	if versionlife.Str(req.Old, "status") != RunIncident {
		return model.FieldError{Field: "/status", Code: "not_incident", Detail: "a step is settled while its run is an incident"}
	}
	bad := func(detail string) error {
		return model.FieldError{Field: "/" + SettledKey, Code: "bad_claim", Detail: detail}
	}
	c, _ := rec[SettledKey].(map[string]any)
	node, _ := c["node"].(string)
	landed, isBool := c["landed"].(bool)
	outs, hasOuts := c["outputs"]
	for k := range c {
		if k != "node" && k != "landed" && k != "outputs" {
			return bad("a claim has no member " + k)
		}
	}
	switch {
	case node == "" || !isBool:
		return bad(`a claim is {"node": the step's node, "landed": true or false, "outputs": the step's outputs, when it landed}`)
	case !landed && hasOuts:
		return bad("a step that did not land has no outputs")
	}
	run := versionlife.Str(req.Old, "id")
	rows, err := model.ReaderFrom(ctx).List(ResStep, model.MaxLimit, model.CondEq("flow_run_id", run), model.CondEq("node", node))
	if err != nil {
		return err
	}
	var row map[string]any // the latest try of the node
	for _, r := range rows {
		if row == nil || intOf(r["try"]) > intOf(row["try"]) {
			row = r
		}
	}
	if row == nil || versionlife.Str(row, "status") != StepFailed || !unknownOutcome(row) {
		return model.FieldError{Field: "/" + SettledKey, Code: "not_unknown", Detail: "the step has no unknown outcome: it was answered, settled already, or is no step of the run"}
	}
	last := instant(row[LastSentAtKey])
	if instant(row[SentAtKey]).IsZero() || last.IsZero() {
		return model.FieldError{Field: "/" + SettledKey, Code: "never_sent", Detail: "the step was never sent: nothing of it can have landed"}
	}
	now, err := model.NowFrom(ctx)
	if err != nil {
		return err
	}
	if until := last.Add(landing); now.Before(until) {
		return model.FieldError{Field: "/" + SettledKey, Code: "in_flight", Detail: "a request of the step may still land until " + model.TimeText(until) + ": look at the target after it, then settle"}
	}
	patch := map[string]any{"status": StepFailed, "outcome": map[string]any{"no": map[string]any{"code": NotLanded}}}
	if landed {
		names, err := outputNames(ctx, req.Old, node)
		if err != nil {
			return err
		}
		m, isMap := outs.(map[string]any)
		if outs == nil {
			m, isMap = map[string]any{}, true
		}
		if !isMap || len(m) != len(names) || slices.ContainsFunc(names, func(n string) bool { _, has := m[n]; return !has }) {
			return bad("a step that landed carries each output it declares and no other: " + strings.Join(names, ", "))
		}
		patch = map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": m, "no": nil}} // a merge: the unknown is gone
	}
	return model.QueueStep(ctx, ResStep, versionlife.Str(row, "id"), patch)
}

// outputNames are the names of the outputs the step of node declares in the version of the run: an undo declares none.
func outputNames(ctx context.Context, run map[string]any, node string) ([]string, error) {
	if strings.HasPrefix(node, UndoPrefix) {
		return nil, nil
	}
	steps, _, err := stepsAndRows(ctx, run)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(steps, func(s Step) bool { return s.ID == node })
	if i < 0 || steps[i].Operation == "" {
		return nil, model.FieldError{Field: "/" + SettledKey, Code: "bad_claim", Detail: "the node is no call step of the version of the run"}
	}
	var names []string
	for n := range steps[i].Outputs {
		names = append(names, n)
	}
	slices.Sort(names)
	return names, nil
}

// settledStep is the write of a step row that the settle of its run queues (settleRun): the row of that run whose outcome is unknown becomes
// completed with the claim's outputs, or failed not_landed, and records who settled (the principal of the move, its kind and the accounts it acted
// through) and when (the database's clock). It keeps everything else; a row that is no longer unknown (a second settle) is refused.
// Law: FlowSettle.second_settle_loses
func settledStep(ctx context.Context, req model.Request, rec map[string]any) error {
	outer := req.Outer
	o, _ := rec["outcome"].(map[string]any)
	ok, isOK := o["ok"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	landed := rec["status"] == StepCompleted && len(o) == 1 && isOK && ok != nil
	notLanded := rec["status"] == StepFailed && len(o) == 1 && len(no) == 1 && no["code"] == NotLanded
	switch {
	case outer.Action != MoveSettle || req.Op != model.OpPatch && req.Op != model.OpUpdate || versionlife.Str(req.Old, "flow_run_id") != versionlife.Str(outer.Old, "id"):
		return model.FieldError{Field: "/status", Code: "not_settle", Detail: "a client writes a step only by the settle of its run"}
	case req.Old["status"] != StepFailed || !unknownOutcome(req.Old):
		return model.FieldError{Field: "/status", Code: "not_unknown", Detail: "a step is settled once, from an unknown outcome"}
	case !landed && !notLanded:
		return model.FieldError{Field: "/outcome", Code: "bad_claim", Detail: "a settle makes the step completed with its outputs, or failed not_landed"}
	}
	for _, k := range []string{"flow_run_id", "node", "try", "if_match", SendsKey, SentAtKey, LastSentAtKey} {
		if !versionlife.SameJSON(req.Old[k], rec[k]) {
			return errors.New(k + ": a settle writes the outcome of a step and nothing else")
		}
	}
	now, err := model.NowFrom(ctx)
	if err != nil {
		return err
	}
	rec[SettledByKey], rec[SettledKindKey], rec[SettledViaKey], rec[SettledAtKey] = orNil(outer.Actor), orNil(string(outer.Kind)), orNil(outer.Via), model.TimeText(now)
	return nil
}

// orNil is s, or nil for "": a field with nothing to say is empty.
func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// sent records one send of a step row before its request leaves, in a write the engine commits first, by the database's clock: sends goes up by
// one, sent_at is the first send of the try and last_sent_at this one. A row sent before is sent again under its key only while now + L < sent_at +
// W: past that the app it calls may have forgotten the key, so the same write makes the step failed outcome_unknown and nothing is sent (a person
// settles it). A row never sent is sent whatever the clock: nothing of it can have landed.
// Law: FlowSettle.unsent_has_no_effect
func sent(ctx context.Context, req model.Request, rec map[string]any, s Sending) error {
	if intOf(rec[SendsKey]) != intOf(req.Old[SendsKey])+1 || req.Old["status"] != StepActive || rec["status"] != StepActive || rec["outcome"] != nil {
		return model.FieldError{Field: "/" + SendsKey, Code: "bad_send", Detail: "a send is recorded one at a time, of an active step with no answer"}
	}
	now, err := model.NowFrom(ctx)
	if err != nil {
		return err
	}
	switch first := instant(req.Old[SentAtKey]); {
	case first.IsZero():
		rec[SentAtKey] = model.TimeText(now)
	case !now.Add(s.Landing()).Before(first.Add(s.Window)):
		rec[SendsKey], rec["status"], rec["outcome"] = req.Old[SendsKey], StepFailed, map[string]any{"no": map[string]any{"code": OutcomeUnknown}}
		return nil
	}
	rec[LastSentAtKey] = model.TimeText(now)
	return nil
}
