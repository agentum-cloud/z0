// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// Step is one step of a stored definition as the driver reads it. A save has checked the definition (validate), so this reader only picks
// the members the driver acts on and refuses the ones it does not run yet.
type Step struct {
	ID         string
	Delay      time.Duration     // more than zero for a delay step
	Operation  string            // the operationId of a call step
	Parameters map[string]any    // the path parameters: literals and references ($input.x, $steps.id.x)
	Body       map[string]any    // the requestBody: literals and references
	Outputs    map[string]string // name to the field of the answer it keeps
	When, End  *condition.Node   // judged three-valued on the input and the steps completed before (End: with the step's own outputs too)
	Expect     []string          // the codes of a refusal that is a normal outcome of the step
	Wait       *WaitFor          // set for a wait step
	Undo       *Undo             // the call that undoes a completed call step, when the step has one
}

// Undo is the `compensate` call of a step: the operation, its path parameters and its body, as for a call (the references read the step's own outputs
// and those of the steps before it).
type Undo struct {
	Operation  string
	Parameters map[string]any
	Body       map[string]any
}

// UndoPrefix starts the node of the row of a step's undo: "undo:<stepId>".
const UndoPrefix = "undo:"

// WaitFor is the wait of a step: the resource of the record waited for, the reference to its id, the condition on its fields (as parsed and as
// stored, to be copied into the wait row), the timeout, zero for the setting's default, and the deadline: an RFC 3339 instant or a reference, nil
// when the wait has a timeout (a save checked that it has not both).
type WaitFor struct {
	Resource string
	ID       string
	Until    *condition.Node
	UntilRaw any
	Timeout  time.Duration
	Deadline any
}

// waitOf reads the wait member of a step; a save has checked it.
func waitOf(i int, id string, x any) (*WaitFor, error) {
	o, _ := x.(map[string]any)
	rec, _ := o["record"].(map[string]any)
	w := &WaitFor{Resource: versionlife.Str(rec, "resource"), ID: versionlife.Str(rec, "id"), UntilRaw: o["until"], Deadline: o["deadline"]}
	b, err := json.Marshal(o["until"])
	if err != nil {
		return nil, fmt.Errorf("step %d (%s): until: %w", i, id, err)
	}
	n, err := condition.ParseNode(b)
	if err != nil {
		return nil, fmt.Errorf("step %d (%s): until: %w", i, id, err)
	}
	w.Until = &n
	if t, ok := o["timeout"].(string); ok {
		if w.Timeout, err = time.ParseDuration(t); err != nil || w.Timeout <= 0 {
			return nil, fmt.Errorf("step %d (%s): timeout %q", i, id, t)
		}
	}
	return w, nil
}

// StepsOf reads the steps of a definition in the order they run. A member the driver does not run is an error that names the step: the run is an
// incident, never a step run half.
func StepsOf(def any) ([]Step, error) {
	m, _ := def.(map[string]any)
	list, _ := m["steps"].([]any)
	out := make([]Step, 0, len(list))
	for i, x := range list {
		o, _ := x.(map[string]any)
		s := Step{ID: versionlife.Str(o, "stepId"), Operation: versionlife.Str(o, "operationId")}
		if x, has := o["wait"]; has {
			w, err := waitOf(i, s.ID, x)
			if err != nil {
				return nil, err
			}
			s.Wait = w
		}
		for k, at := range map[string]**condition.Node{"when": &s.When, "end": &s.End} {
			c, has := o[k]
			if !has {
				continue
			}
			b, err := json.Marshal(c)
			if err != nil {
				return nil, fmt.Errorf("step %d (%s): %s: %w", i, s.ID, k, err)
			}
			n, err := condition.ParseNode(b)
			if err != nil {
				return nil, fmt.Errorf("step %d (%s): %s: %w", i, s.ID, k, err)
			}
			*at = &n
		}
		for _, c := range anyList(o["expect"]) {
			s.Expect = append(s.Expect, fmt.Sprint(c))
		}
		if d, ok := o["delay"].(string); ok {
			dur, err := time.ParseDuration(d)
			if err != nil || dur <= 0 {
				return nil, fmt.Errorf("step %d (%s): delay %q", i, s.ID, d)
			}
			s.Delay = dur
		}
		s.Parameters, _ = o["parameters"].(map[string]any)
		s.Body, _ = o["requestBody"].(map[string]any)
		if c, ok := o["compensate"].(map[string]any); ok {
			u := &Undo{Operation: versionlife.Str(c, "operationId")}
			u.Parameters, _ = c["parameters"].(map[string]any)
			u.Body, _ = c["requestBody"].(map[string]any)
			s.Undo = u
		}
		if outs, ok := o["outputs"].(map[string]any); ok {
			s.Outputs = map[string]string{}
			for name, src := range outs {
				if ref := outputRef.FindStringSubmatch(fmt.Sprint(src)); ref != nil {
					s.Outputs[name] = ref[1]
				}
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// Ops are the operations of the app a step may call, by operationId.
type Ops struct{ c *catalogue }

// NewOps is the catalogue of rs.
func NewOps(rs []model.Resource) Ops { return Ops{newCatalogue(rs, nil)} }

// Find is the operation of an id and the resource it is of.
func (o Ops) Find(id string) (model.Operation, model.Resource, bool) {
	if o.c == nil {
		return model.Operation{}, model.Resource{}, false
	}
	op, ok := o.c.ops[id]
	return op.Operation, op.resource, ok
}

// stepHook lets the engine write a step: a new one starts active with no answer, and an answer is written once, for the step of the run and
// the node it was made for; a delay is over when the database's clock says so, whichever clock the engine reads.
func stepHook(mayCreate hook) hook {
	refuse := engineOnly(mayCreate)
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if !isEngine(req) {
			return refuse(ctx, req, rec)
		}
		switch req.Op {
		case model.OpCreate:
			skipped := rec["status"] == StepSkipped && versionlife.SameJSON(rec["outcome"], map[string]any{"skipped": map[string]any{}}) // one write: no crash between the row and its answer
			if !skipped && !waitEnded(rec) && (rec["status"] != StepActive || rec["outcome"] != nil) {
				return model.FieldError{Field: "/status", Code: "bad_step", Detail: "a step starts active with no answer, skipped, or the end of a wait"}
			}
			// the row of a step is made when it may send: a run that does not run makes none (a stop that commits between the settle of a wait and the
			// row, or a pause, leaves the step unmade); the row of an undo is made for a step of the plan of a run that compensates
			if step, undo := strings.CutPrefix(versionlife.Str(rec, "node"), UndoPrefix); undo {
				return undoStep(ctx, versionlife.Str(rec, "flow_run_id"), step)
			}
			if _, err := runOf(ctx, versionlife.Str(rec, "flow_run_id")); err != nil {
				return err
			}
		case model.OpUpdate, model.OpPatch:
			for _, k := range []string{"flow_run_id", "node", "try"} {
				if !versionlife.SameJSON(req.Old[k], rec[k]) {
					return errors.New(k + ": a step keeps its run, node and try")
				}
			}
			if req.Old["status"] == StepCompleted && rec["status"] == StepCompensated && versionlife.SameJSON(req.Old["outcome"], rec["outcome"]) { // undone
				run, found, err := model.ReaderFrom(ctx).Get(ResRun, versionlife.Str(req.Old, "flow_run_id"))
				if err != nil || found && versionlife.Str(run, "status") == RunCompensating {
					return err
				}
				return model.FieldError{Field: "/status", Code: "not_running", Detail: "a step is undone by a run that compensates"}
			}
			if req.Old["outcome"] != nil {
				return model.FieldError{Field: "/outcome", Code: "answered", Detail: "a step has its answer: it is written once"}
			}
			if o := req.Old["if_match"]; o != nil && !versionlife.SameJSON(o, rec["if_match"]) {
				return model.FieldError{Field: "/if_match", Code: "answered", Detail: "the version a step sends is written once"}
			}
			if rec["status"] == StepCompleted {
				return delayOver(ctx, req)
			}
		}
		return nil
	}
}

// waitEnded says rec is the row of a wait step made already over, in one write: completed as matched, or failed with a code of a wait. The wait
// step has no row while it waits (its flow_waits row is its state), and the row it ends in is made by the driver once the wait has ended.
func waitEnded(rec map[string]any) bool {
	switch rec["status"] {
	case StepCompleted:
		return versionlife.SameJSON(rec["outcome"], map[string]any{"ok": map[string]any{"outcome": WaitMatched}})
	case StepFailed:
		o, _ := rec["outcome"].(map[string]any)
		no, _ := o["no"].(map[string]any)
		code, _ := no["code"].(string)
		return len(o) == 1 && len(no) == 1 && slices.Contains(WaitIncidents, code)
	}
	return false
}

// delayOver refuses the end of a delay step before its time by the database's clock: the instant the step was made, plus the delay.
func delayOver(ctx context.Context, req model.Request) error {
	rd := model.ReaderFrom(ctx)
	run, ok, err := rd.Get(ResRun, versionlife.Str(req.Old, "flow_run_id"))
	if err != nil || !ok {
		return err
	}
	ver, ok, err := rd.Get(ResVersion, versionlife.Str(run, "flow_version_id"))
	if err != nil || !ok {
		return err
	}
	steps, err := StepsOf(ver["definition"])
	if err != nil {
		return nil // a definition the driver does not run has no delay to keep
	}
	for _, s := range steps {
		if s.ID != versionlife.Str(req.Old, "node") || s.Delay == 0 {
			continue
		}
		if made, ok := req.Old["created_at"].(time.Time); ok && req.At.Before(made.Add(s.Delay)) {
			return model.FieldError{Field: "/status", Code: "not_due", Detail: "the delay is not over"}
		}
	}
	return nil
}
