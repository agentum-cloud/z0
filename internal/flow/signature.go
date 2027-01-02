// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// tableShape is read in the caller's transaction, through the same masked
// getter as a manual start. The seed alone reads what it declared itself.
func (c *catalogue) tableShape(ctx context.Context, id string, own bool) (s versionlife.Signature, resource string, ok bool) {
	read := func(resource, id string) (map[string]any, bool, error) {
		if own {
			return model.ReaderFrom(ctx).Get(resource, id)
		}
		if c.read == nil {
			return nil, false, nil
		}
		return c.read(ctx, resource, id, nil)
	}
	return shape(id, read)
}

// Check stored definitions against the projected catalog, in the
// snapshot that check already holds. A new seed has no stored signatures.
func (o Ops) WithTables(tx model.Tx) Ops {
	c := *o.c
	c.activating = true
	c.lookup = func(id string) (versionlife.Signature, string, bool) {
		return shape(id, func(resource, key string) (map[string]any, bool, error) {
			return tx.Get(resource, key)
		})
	}
	return Ops{&c}
}

func shape(id string, read func(string, string) (map[string]any, bool, error)) (s versionlife.Signature, resource string, ok bool) {
	table, found, err := read(model.ResDecision, id)
	if err != nil || !found || !model.IsLive(table) {
		return s, "", false
	}
	if versionlife.Str(table, "resource") != "" {
		return s, versionlife.Str(table, "resource"), true
	}
	vid := versionlife.Str(table, "active_version_id")
	if vid == "" {
		return s, "", false
	}
	ver, found, err := read(model.ResDecisionVersion, vid)
	if err != nil || !found || ver["decision_id"] != id {
		return s, "", false
	}
	s = versionlife.SignatureOf(ver["table"])
	return s, "", s.Revision != ""
}

func readShape(x any) (s versionlife.Signature, ok bool) {
	b, err := json.Marshal(x)
	if err != nil || json.Unmarshal(b, &s) != nil || len(s.Revision) != model.DigestLen || s.Inputs == nil || s.Outputs == nil {
		return s, false
	}
	return s, true
}

// signature is supplied by the server. At a new save it must be absent or
// equal to the declaration. The offline check has only the stored declaration.
func (v *checker) signature(at string, o map[string]any, out []condition.Field) map[string]string {
	p, _ := o["parameters"].(map[string]any)
	id := versionlife.Str(p, "id")
	paths, _ := o["outputs"].(map[string]any)
	raw, has := o["signature"]
	stored, valid := readShape(raw)
	var sig versionlife.Signature
	if v.c.lookup == nil {
		if !has {
			return nil
		}
		if !valid {
			v.fail(at+"/signature", faultSchema, "invalid stored signature")
			return nil
		}
		sig = stored
	} else {
		s, resource, ok := v.c.lookup(id)
		if !ok {
			v.fail(at+"/parameters/id", "unknown_decision", "allowed: the name of a decision table of the app")
			return nil
		}
		if s.Revision == "" {
			b, _ := o["requestBody"].(map[string]any)
			for _, name := range []string{"record_id", "action"} {
				if b[name] == nil || b[name] == "" {
					v.fail(at+"/requestBody", faultSchema, "a permission table needs "+name)
				}
			}
			action, text := b["action"].(string)
			literal := text && !strings.HasPrefix(action, "$")
			if wrapper, ok := b["action"].(map[string]any); ok {
				action, literal = wrapper["literal"].(string)
			}
			if literal && !slices.Contains(v.c.res[resource].EvaluateVocab(), action) {
				v.fail(at+"/requestBody/action", faultSchema, fmt.Sprintf("%q is no action that the table of %s is asked about for a stored record", action, resource))
			}
			if _, hasInputs := b["inputs"]; hasInputs {
				v.fail(at+"/requestBody/inputs", faultSchema, "a permission table takes record_id, action and new")
			}
			if m, _ := v.c.res[resource].ActionByName(action); literal && b["new"] == nil && (len(m.Input) > 0 || m.Any || action == string(model.OpUpdate) || action == string(model.OpPatch)) {
				v.fail(at+"/requestBody/new", faultSchema, action+" sends fields: say in new what it would send")
			}
			if has {
				v.fail(at+"/signature", faultSchema, "a signature needs a value table in force")
			}
			for _, name := range keys(paths) {
				if resource == "" || paths[name] != "$response.body#/effect" {
					v.fail(at+"/outputs/"+model.PointerToken(name), faultSchema, "the table does not declare this result")
				}
			}
			return nil
		}
		sig = s
	}
	kept := map[string]string{}
	for i, f := range out {
		name, ok := strings.CutPrefix(versionlife.Str(paths, f.Name), "$response.body#/outputs/")
		typ := sig.Outputs[name]
		if !ok || typ == "" {
			v.fail(at+"/outputs/"+f.Name, condition.FaultUnknownPath, "expected a declared result of the value table")
			continue
		}
		kept[name] = typ
		out[i] = column(f.Name, typ)
	}
	sig.Outputs = kept
	if has && (!valid || !versionlife.SameJSON(stored, sig) || !versionlife.SameJSON(raw, sig)) {
		v.fail(at+"/signature", "incompatible_signature", "the table declaration has changed")
		return nil
	}
	// Store ordinary JSON, just as it will be read from a saved version.
	if !has && v.c.activating {
		v.fail(at, "missing_signature", "save a new version of the flow with the table declaration")
	}
	if !has && !v.c.activating {
		o["signature"] = map[string]any{"revision": sig.Revision, "inputs": members(sig.Inputs), "outputs": members(sig.Outputs)}
	}
	b, _ := o["requestBody"].(map[string]any)
	for _, name := range []string{"record_id", "action"} {
		if _, ok := b[name]; ok {
			v.fail(at+"/requestBody/"+name, faultSchema, "a value table takes inputs")
		}
	}
	inputs, _ := b["inputs"].(map[string]any)
	for _, k := range keys(sig.Inputs) {
		if _, ok := inputs[k]; !ok {
			v.fail(at+"/requestBody/inputs", faultWrongType, "missing parameter "+k)
		}
	}
	return sig.Inputs
}

func members(m map[string]string) map[string]any {
	result := map[string]any{}
	for k, v := range m {
		result[k] = v
	}
	return result
}

func column(name, typ string) condition.Field {
	if typ == "id" {
		typ = model.Types[model.Ref].Name
	}
	return condition.Field{Name: name, Kind: typ, Scale: model.MaxDecimalDigits}
}

// checkArgument checks kinds, never evaluating on a guessed sample. Whole
// number literals fit int; the arithmetic grammar computes decimal.
func (v *checker) checkArgument(at string, x any, typ string) {
	direct := false
	if s, ok := x.(string); ok && strings.HasPrefix(s, "$") {
		if !reference.MatchString(s) {
			v.fail(at, "bad_expression", "expected a direct reference")
			return
		}
		direct = true
		x = map[string]any{"ref": s}
	}
	if m, ok := x.(map[string]any); ok {
		if l, has := m[LiteralKey]; has && len(m) == 1 {
			x = l
		} else {
			raw, _ := json.Marshal(m)
			term, err := condition.ParseValue(raw)
			var got string
			if err == nil {
				got, err = term.Check(v.decl())
			}
			if err != nil {
				v.condFaults(at, err, direct)
				return
			}
			if typ == "int" && got == "decimal" && term.Kind == condition.Ref && v.numericCell(m) {
				return // ArgumentsFit checks the actual number before the call.
			}
			if got != column("", typ).Kind && (typ != "decimal" || got != model.Types[model.Int].Name) {
				v.fail(at, condition.FaultKindMismatch, "expected "+typ+", got "+got)
			}
			return
		}
	}
	if !model.FitsParam(typ, x) {
		v.fail(at, condition.FaultKindMismatch, "expected "+typ)
	}
}

// ArgumentsFit checks the actual values after binding and on every resend.
// A missing slot or a listed refusal can leave a required input empty.
func (s Step) ArgumentsFit() bool {
	if s.Signature == nil {
		return true
	}
	in, present := s.Body["inputs"]
	args, ok := in.(map[string]any)
	if present && !ok || len(args) != len(s.Signature.Inputs) {
		return false
	}
	for name, typ := range s.Signature.Inputs {
		if !model.FitsParam(typ, args[name]) {
			return false
		}
	}
	return true
}

// MissingSignature checks the saved calls before a drive reads any old
// outcomes. Only a permission request can run without a declaration.
// Its answer has an effect and no value columns.
// Law: Expression.matching_column
func (s Step) MissingSignature() bool {
	if s.Each != nil {
		return slices.ContainsFunc(s.Each.Body, Step.MissingSignature)
	}
	if u := s.Undo; u != nil && (Step{Operation: u.Operation, Body: u.Body, Signature: u.Signature}).MissingSignature() {
		return true
	}
	if s.Operation != EvaluateID || s.Signature != nil {
		return false
	}
	for _, path := range s.Outputs {
		if path != "effect" {
			return true
		}
	}
	_, hasInputs := s.Body["inputs"]
	return s.Body["record_id"] == nil || s.Body["record_id"] == "" || s.Body["action"] == nil || s.Body["action"] == "" || hasInputs
}

// CheckedAnswer is checked before anything is kept. The private witness
// belongs to this very call, not the pointer in force at a later instant.
// Law: Expression.matching_column
func (s Step) CheckedAnswer(e versionlife.Evaluation, body map[string]any) bool {
	if s.Signature == nil {
		_, mixed := body["outputs"]
		return !mixed && versionlife.Str(body, "effect") != ""
	}
	if _, mixed := body["effect"]; mixed || e.Decision != versionlife.Str(s.Parameters, "id") || e.Version == "" || e.Version != versionlife.Str(body, "version_id") || !e.Signature.Matches(*s.Signature) {
		return false
	}
	values, ok := body["outputs"].(map[string]any)
	if !ok {
		return false
	}
	for name, typ := range s.Signature.Outputs {
		if !model.FitsParam(typ, values[name]) || !e.Signature.InDomain(name, values[name]) {
			return false
		}
	}
	return true
}

// The expression reader expects the decimal text of a record. Its direct
// reference to another table is encoded back to a JSON number at the call.
// Law: Expression.operand_agrees
func (s Step) slot(fields []condition.Field, rec map[string]any, ran bool) condition.Slot {
	slot := condition.Slot{Fields: fields, Rec: rec, Skipped: !ran}
	if (s.Signature != nil || s.Compute != nil) && ran {
		slot.Rec = maps.Clone(rec)
		for _, f := range fields {
			if n, ok := rec[f.Name].(json.Number); ok && f.Kind == model.Types[model.Decimal].Name {
				slot.Rec[f.Name] = n.String()
			}
		}
	}
	return slot
}

func (s Step) verifyProjection() error {
	selected := s.Signature.Select(s.Outputs)
	if !maps.Equal(selected.Outputs, s.Signature.Outputs) {
		return fmt.Errorf("inconsistent output projection")
	}
	for _, path := range s.Outputs {
		if !strings.HasPrefix(path, "outputs/") || s.Signature.Outputs[strings.TrimPrefix(path, "outputs/")] == "" {
			return fmt.Errorf("unknown table result")
		}
	}
	return nil
}

// Restored checks a saved success before Kept removes its trace. Failure is
// an incident, never an invitation to make the call again. As at settlement,
// only a step whose outputs are never read can have a blind, empty success.
// Law: Expression.matching_column
func (s Step) Restored(def any, row map[string]any, read func(string) (versionlife.Evaluation, error)) (bool, error) {
	if s.Compute != nil && (row["status"] == StepCompleted || row["status"] == StepFailed) {
		return s.computed(row), nil
	}
	if s.Signature == nil || row["status"] != StepCompleted && row["status"] != StepCompensated {
		return true, nil
	}
	outcome, _ := row["outcome"].(map[string]any)
	ok, found := outcome["ok"].(map[string]any)
	if !found {
		return false, nil
	}
	// Law: FlowSettle.blind_step_no_outputs
	if len(ok) == 0 {
		id := s.ID
		if s.Sub != "" {
			id = s.Sub
		}
		return !readsStep(def, id), nil
	}
	vid := versionlife.Str(ok, "version_id")
	if model.CanonicalID(vid) == "" || versionlife.Str(ok, "row") == "" || len(ok) != len(s.Outputs)+2 {
		return false, nil
	}
	e, err := read(vid)
	if err != nil {
		return false, err
	}
	if e.Version != vid || e.Decision != versionlife.Str(s.Parameters, "id") || !e.Signature.Matches(*s.Signature) {
		return false, nil
	}
	for alias, path := range s.Outputs {
		key := strings.TrimPrefix(path, "outputs/")
		if !model.FitsParam(s.Signature.Outputs[key], ok[alias]) || !e.Signature.InDomain(key, ok[alias]) {
			return false, nil
		}
	}
	return true, nil
}

// AnswerSource is the historical version. A later activation may have changed
// the formula while keeping exactly the same declaration.
func AnswerSource(v map[string]any) versionlife.Evaluation {
	return versionlife.Evaluation{Decision: versionlife.Str(v, "decision_id"), Version: versionlife.Str(v, "id"), Signature: versionlife.SignatureOf(v["table"])}
}
