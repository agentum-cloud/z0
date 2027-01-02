// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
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
	Compute    map[string]any         // cell name to value, all read before the step
	Delay      time.Duration          // more than zero for a delay step
	Signature  *versionlife.Signature // selected typed results of a value table
	Operation  string                 // the operationId of a call step
	Parameters map[string]any         // the path parameters: literals and references ($input.x, $steps.id.x)
	Body       map[string]any         // the requestBody: literals and references
	Outputs    map[string]string      // name to the field of the answer it keeps
	When, End  *condition.Node        // judged three-valued on the input and the steps completed before (End: with the step's own outputs too)
	Expect     []string               // the codes of a refusal that is a normal outcome of the step
	ExpectRows []string               // the keys of the rows of the target's table whose refusal is a normal outcome of the call ({"row": "<key>"})
	Wait       *WaitFor               // set for a wait step
	Undo       *Undo                  // the call that undoes a completed call step, when the step has one
	Each       *EachOf                // set for an each step
	// Of, Sub and Item are set by Flatten for the step of the body of an each, run for one item: the id of the each, the id of the body step, and the
	// item of the snapshot that it reads as $item. ID is the node of its row.
	Of, Sub string
	Item    map[string]any
}

// EachOf is the each of a step: the list that makes the items, the equality filters it is asked with (literals and references, read when the
// snapshot is made), the fields of an item the body names (the snapshot keeps these and the id only), and the body.
type EachOf struct {
	Operation  string
	Parameters map[string]any
	Fields     []string
	Body       []Step
}

// Undo is the `compensate` call of a step: the operation, its path parameters and its body, as for a call (the references read the step's own outputs
// and those of the steps before it).
type Undo struct {
	Signature  *versionlife.Signature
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
		s, err := stepOf(i, o)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// decisionTrace names the two entries a successful evaluation keeps beside its outputs.
func decisionTrace(operation, name string) bool {
	return operation == EvaluateID && (name == "row" || name == "version_id")
}

// stepOf reads one step, a step of the body of an each too.
func stepOf(i int, o map[string]any) (Step, error) {
	s := Step{ID: versionlife.Str(o, "stepId"), Operation: versionlife.Str(o, "operationId")}
	if raw, has := o["compute"]; has {
		s.Compute, _ = raw.(map[string]any)
		if len(s.Compute) == 0 || len(s.Compute) > maxCells {
			return Step{}, fmt.Errorf("step %d (%s): invalid compute", i, s.ID)
		}
		for k := range o {
			if k != "stepId" && k != "when" && k != "end" && k != "compute" {
				return Step{}, fmt.Errorf("step %d (%s): unexpected %s with compute", i, s.ID, k)
			}
		}
	}
	if x, has := o["wait"]; has {
		w, err := waitOf(i, s.ID, x)
		if err != nil {
			return Step{}, err
		}
		s.Wait = w
	}
	if e, has := o["each"].(map[string]any); has {
		s.Each = &EachOf{Operation: versionlife.Str(e, "operationId")}
		s.Each.Parameters, _ = e["parameters"].(map[string]any)
		for j, b := range anyList(o["steps"]) {
			bo, _ := b.(map[string]any)
			sub, err := stepOf(j, bo)
			if err != nil {
				return Step{}, fmt.Errorf("step %d (%s): %w", i, s.ID, err)
			}
			s.Each.Body = append(s.Each.Body, sub)
		}
		s.Each.Fields = []string{"id"}
		for _, sub := range s.Each.Body {
			if err := sub.reads(func(site condition.ReadSite) {
				if field, ok := strings.CutPrefix(site.Name, "$item."); ok {
					s.Each.Fields = append(s.Each.Fields, field)
				}
			}); err != nil {
				return Step{}, fmt.Errorf("step %d (%s): %w", i, s.ID, err)
			}
		}
		slices.Sort(s.Each.Fields)
		s.Each.Fields = slices.Compact(s.Each.Fields)
	}
	for k, at := range map[string]**condition.Node{"when": &s.When, "end": &s.End} {
		c, has := o[k]
		if !has {
			continue
		}
		b, err := json.Marshal(c)
		if err != nil {
			return Step{}, fmt.Errorf("step %d (%s): %s: %w", i, s.ID, k, err)
		}
		n, err := condition.ParseNode(b)
		if err != nil {
			return Step{}, fmt.Errorf("step %d (%s): %s: %w", i, s.ID, k, err)
		}
		*at = &n
	}
	for _, c := range anyList(o["expect"]) {
		if row, isRow := c.(map[string]any); isRow {
			s.ExpectRows = append(s.ExpectRows, versionlife.Str(row, "row"))
			continue
		}
		s.Expect = append(s.Expect, fmt.Sprint(c))
	}
	if d, ok := o["delay"].(string); ok {
		dur, err := time.ParseDuration(d)
		if err != nil || dur <= 0 {
			return Step{}, fmt.Errorf("step %d (%s): delay %q", i, s.ID, d)
		}
		s.Delay = dur
	}
	s.Parameters, _ = o["parameters"].(map[string]any)
	s.Body, _ = o["requestBody"].(map[string]any)
	if c, ok := o["compensate"].(map[string]any); ok {
		u := &Undo{Operation: versionlife.Str(c, "operationId")}
		u.Parameters, _ = c["parameters"].(map[string]any)
		u.Body, _ = c["requestBody"].(map[string]any)
		if raw, has := c["signature"]; has {
			sig, ok := readShape(raw)
			if u.Operation != EvaluateID || !ok || len(sig.Outputs) != 0 {
				return Step{}, fmt.Errorf("step %d: invalid compensation signature", i)
			}
			u.Signature = &sig
		}
		s.Undo = u
	}
	if outs, ok := o["outputs"].(map[string]any); ok {
		s.Outputs = map[string]string{}
		for name, src := range outs {
			if decisionTrace(s.Operation, name) {
				return Step{}, fmt.Errorf("step %d (%s): reserved decision output %q", i, s.ID, name)
			}
			if ref := outputRef.FindStringSubmatch(fmt.Sprint(src)); ref != nil {
				s.Outputs[name] = ref[1]
			}
		}
	}
	if raw, has := o["signature"]; has {
		sig, ok := readShape(raw)
		if s.Operation != EvaluateID || !ok {
			return Step{}, fmt.Errorf("step %d: invalid signature", i)
		}
		s.Signature = &sig
		if err := s.verifyProjection(); err != nil {
			return Step{}, err
		}
	}
	return s, nil
}

// Flatten is steps with the body of each each step run out for the items of its snapshot: after the each step itself, one step for each body step of
// each item, in the order they ran (ID is the node of its row, Of, Sub and Item say what it is). The compensation reads these as plain steps, last
// first. snapshot gives the row of a node (the snapshot's), nil when there is none; an each with no completed snapshot has no items.
func Flatten(steps []Step, snapshot func(node string) map[string]any) []Step {
	out := make([]Step, 0, len(steps))
	for _, s := range steps {
		out = append(out, s)
		if s.Each == nil {
			continue
		}
		row := snapshot(SnapshotNode(s.ID))
		if row["status"] != StepCompleted {
			continue
		}
		o, _ := row["outcome"].(map[string]any)
		ok, _ := o["ok"].(map[string]any)
		for i, x := range anyList(ok["items"]) {
			item, _ := x.(map[string]any)
			for _, b := range s.Each.Body {
				sub := b
				sub.ID, sub.Of, sub.Sub, sub.Item = ItemNode(s.ID, i, b.ID), s.ID, b.ID, item
				out = append(out, sub)
			}
		}
	}
	return out
}

// EachPlanBytes is a bound of the plan of the compensation of the each step s over n items, a JSON list that must fit a JSON value: for each
// item, each body step that has a compensate names its node ("<each>:<i>:<sub>") once, with its quotes and its comma. A list that would make
// a plan past model.MaxJSONBytes is refused when the snapshot is made, not found as a `driver` incident at the first compensation.
func EachPlanBytes(s Step, n int) int {
	if s.Each == nil {
		return 0
	}
	per := 0
	for _, b := range s.Each.Body {
		if b.Undo != nil {
			per += len(s.ID) + len(b.ID) + len(fmt.Sprint(n)) + 6
		}
	}
	return n * per
}

// PlanBytes is a bound of the plan of the whole run, which is ONE JSON list: the node of each top-level step that has a compensate, with its quotes
// and comma, and EachPlanBytes of each each step over the number of items items says it has (0 for one with no snapshot yet).
func PlanBytes(steps []Step, items func(each string) int) int {
	total := 0
	for _, s := range steps {
		switch {
		case s.Each != nil:
			total += EachPlanBytes(s, items(s.ID))
		case s.Undo != nil:
			total += len(s.ID) + 3
		}
	}
	return total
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

// stepHook lets the engine write a step: a new one starts active with no answer and never sent, never over an earlier try of its node that was sent
// and has no stored outcome (noOpenTry), and over a wait of its try only as that wait's end (overWait); no row is deleted; an answer is written
// once, for the step of the run and the node it was made for; a send is recorded
// before the request leaves (sent); a delay is over when the database's clock says so, whichever clock the engine reads. The one write of a step that
// is not the engine's is the settle of a run (settledStep).
// Law: FlowSteps.decided_in_order
func stepHook(mayCreate hook, send func() Sending) hook {
	refuse := engineOnly(mayCreate)
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if model.IsStep(req) {
			return settledStep(ctx, req, rec)
		}
		if !isEngine(req) {
			return refuse(ctx, req, rec)
		}
		if o, _ := rec["outcome"].(map[string]any); req.Old == nil || req.Old["outcome"] == nil {
			if no, _ := o["no"].(map[string]any); no["code"] == IncidentOutcomeUnknown { // only the clock of the database says so, in sent
				return model.FieldError{Field: "/outcome", Code: model.CodeGenerated, Detail: "an outcome is unknown when the database's clock says the key's window is over"}
			}
		}
		switch req.Op {
		case model.OpCreate:
			skipped := rec["status"] == StepSkipped && versionlife.SameJSON(rec["outcome"], map[string]any{"skipped": map[string]any{}}) // one write: no crash between the row and its answer
			valid := skipped || endedAtCreate(rec) || rec["status"] == StepActive && rec["outcome"] == nil
			if intOf(rec[FieldSends]) != 0 {
				return model.FieldError{Field: "/" + FieldSends, Code: model.CodeGenerated, Detail: "a step is made never sent: each send is recorded on its own, before it leaves"}
			}
			if err := overWait(ctx, rec); err != nil { // a wait of the try decides it: the row is its end or none
				return err
			}
			// the row of a step is made when it may send: a run that does not run makes none (a stop that commits between the end of a wait and the
			// row, or a pause, leaves the step unmade); the row of an undo is made for a step of the plan of a run that compensates
			var err error
			if step, undo := strings.CutPrefix(versionlife.Str(rec, "node"), UndoPrefix); undo {
				err = undoStep(ctx, versionlife.Str(rec, "flow_run_id"), step)
			} else {
				var run map[string]any
				run, err = runOf(ctx, versionlife.Str(rec, "flow_run_id"))
				if err == nil && !skipped && run["flow_version_id"] != nil {
					var step Step
					step, err = computeStep(ctx, run, versionlife.Str(rec, "node"))
					if step.Compute != nil {
						valid = step.computed(rec)
					}
				}
			}
			if err != nil {
				return err
			}
			if !valid {
				return model.FieldError{Field: "/status", Code: "bad_step", Detail: "the initial status and outcome must match the step"}
			}
			return noOpenTry(ctx, rec) // never a next try over one that may have landed
		case model.OpUpdate, model.OpPatch:
			for _, k := range []string{"flow_run_id", "node", "try"} {
				if !versionlife.SameJSON(req.Old[k], rec[k]) {
					return errors.New(k + ": a step keeps its run, node and try")
				}
			}
			if req.Old["status"] == StepCompleted && rec["status"] == StepCompensated && versionlife.SameJSON(req.Old["outcome"], rec["outcome"]) { // undone
				return undoneStep(ctx, req.Old)
			}
			if req.Old["outcome"] != nil {
				return model.FieldError{Field: "/outcome", Code: "answered", Detail: "a step has its answer: it is written once"}
			}
			if o := req.Old["if_match"]; o != nil && !versionlife.SameJSON(o, rec["if_match"]) {
				return model.FieldError{Field: "/if_match", Code: "answered", Detail: "the version a step sends is written once"}
			}
			if intOf(rec[FieldSends]) != intOf(req.Old[FieldSends]) {
				return sent(ctx, req, rec, send())
			}
			if rec["status"] == StepCompleted {
				return delayOver(ctx, req)
			}
		case model.OpDelete:
			return errNoDelete
		}
		return nil
	}
}

// endedAtCreate says rec is the row of a step made already over, in one write: a wait completed as matched, a wait failed with a code of a wait
// (the wait step has no row while it waits: its flow_waits row is its state, and the row it ends in is made once the wait has ended), or a call
// refused before anything was sent, failed with a status and a code of CallRefusals; of an each, its snapshot (completed with the items, or failed
// with a code of EachIncidents) and its join (completed with the count and the failed); a list step (completed with the ids and the first, an id
// or NULL, or failed as a snapshot is).
func endedAtCreate(rec map[string]any) bool {
	switch rec["status"] {
	case StepCompleted:
		o, _ := rec["outcome"].(map[string]any)
		ok, _ := o["ok"].(map[string]any)
		_, items := ok["items"].([]any)
		_, count := ok["count"].(json.Number)
		_, failed := ok["failed"].(json.Number)
		_, ids := ok["ids"].([]any)
		first, hasFirst := ok["first"]
		_, firstID := first.(string)
		return versionlife.SameJSON(rec["outcome"], map[string]any{"ok": map[string]any{"outcome": WaitMatched}}) ||
			len(o) == 1 && (len(ok) == 1 && items || len(ok) == 2 && (count && failed || ids && hasFirst && (first == nil || firstID)))
	case StepFailed:
		o, _ := rec["outcome"].(map[string]any)
		no, _ := o["no"].(map[string]any)
		code, _ := no["code"].(string)
		if len(o) != 1 {
			return false
		}
		return len(no) == 1 && (slices.Contains(WaitIncidents, code) || slices.Contains(EachIncidents, code)) || refusedBeforeSend(no)
	}
	return false
}

// refusedBeforeSend says no is the outcome of a call refused before it was sent: its status and a code of CallRefusals (never IncidentNotLanded,
// a person's settle), and for not_allowed the row of the target's table that refused, with its title and with the match's mark when the step expects it.
func refusedBeforeSend(no map[string]any) bool {
	code, _ := no["code"].(string)
	row, hasRow := no["row"].(string)
	mark, hasMark := no[ExpectedKey]
	title, hasTitle := no[RowTitleKey].(string)
	return len(no) == 2+btoi(hasRow)+btoi(hasMark)+btoi(hasTitle) && (!hasTitle || hasRow && title != "") && no["status"] != nil && code != IncidentNotLanded && slices.Contains(CallRefusals, code) &&
		(!hasRow || code == IncidentNotAllowed && row != "") && (!hasMark || mark == true && hasRow)
}

// delayOver refuses the end of a delay step before its time by the database's clock (the instant the step was made, plus the delay), and while its
// run, as this transaction reads it, is not running: a timer that read the run running before a pause committed ends nothing (a paused run ends no
// wait and no delay; it ends at resume). The answer of a call is no delay and is recorded whatever the run's state.
// Law: FlowMoves2.paused_sends_nothing
func delayOver(ctx context.Context, req model.Request) error {
	rd := model.ReaderFrom(ctx)
	run, ok, err := rd.Get(model.ResFlowRun, versionlife.Str(req.Old, "flow_run_id"))
	if err != nil || !ok {
		return err
	}
	ver, ok, err := rd.Get(model.ResFlowVersion, versionlife.Str(run, "flow_version_id"))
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
		if versionlife.Str(run, "status") != RunRunning {
			return model.FieldError{Field: "/status", Code: FaultRunNotRunning, Detail: "a delay ends for a run that is running"}
		}
		if made, ok := req.Old["created_at"].(time.Time); ok && req.At.Before(made.Add(s.Delay)) {
			return model.FieldError{Field: "/status", Code: FaultNotDue, Detail: "the delay is not over"}
		}
	}
	return nil
}

func walkSteps(def any, visit func(Step)) error {
	return walkAt(def, func(s Step, _ string) { visit(s) })
}

// Names lists the resources a definition calls and those it observes through a trigger or a wait.
func (o Ops) Names(def any) ([]string, []string, error) {
	var err error
	var other []string
	if _, on := o.triggerOn(def); on != "" {
		other = append(other, on)
	}
	var out []string
	parseErr := walkSteps(def, func(s Step) {
		if s.Wait != nil {
			other = append(other, s.Wait.Resource)
		}
		ids := []string{s.Operation}
		if s.Undo != nil {
			ids = append(ids, s.Undo.Operation)
		}
		if s.Each != nil {
			ids = append(ids, s.Each.Operation)
		}
		for _, id := range ids {
			if id == "" {
				continue
			}
			if _, r, ok := o.Find(id); ok {
				out = append(out, r.Name)
			} else {
				err = fmt.Errorf("unknown operation %q", id)
			}
		}
	})
	if err == nil {
		err = parseErr
	}
	return out, other, err
}

// Only a computation may start with its cells already decided.
// Law: FlowCompute.same_record
func computeStep(ctx context.Context, run map[string]any, node string) (Step, error) {
	v, found, err := model.ReaderFrom(ctx).Get(model.ResFlowVersion, versionlife.Str(run, "flow_version_id"))
	if err != nil {
		return Step{}, err
	}
	if !found {
		return Step{}, errors.New("missing flow version")
	}
	def, _ := v["definition"].(map[string]any)
	list := anyList(def["steps"])
	id, rest, item := strings.Cut(node, ":")
	if item {
		index, sub, ok := strings.Cut(rest, ":")
		i, parseErr := strconv.Atoi(index)
		if !ok || parseErr != nil || i < 0 || ItemNode(id, i, sub) != node {
			return Step{}, nil
		}
		parents := list
		list = nil
		for _, x := range parents {
			o, _ := x.(map[string]any)
			if o["stepId"] == id && o["each"] != nil {
				list = anyList(o["steps"])
				break
			}
		}
		id = sub
	}
	for _, x := range list {
		o, _ := x.(map[string]any)
		if o["stepId"] == id {
			cells, _ := o["compute"].(map[string]any)
			return Step{Compute: cells}, nil
		}
	}
	return Step{}, nil
}
