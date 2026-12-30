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
func (c *catalogue) tableShape(ctx context.Context, id string, own bool) (s versionlife.Signature, permission, ok bool) {
	read := func(resource, id string) (map[string]any, bool, error) {
		if own {
			return model.ReaderFrom(ctx).Get(resource, id)
		}
		if c.read == nil {
			return nil, false, nil
		}
		return c.read(ctx, resource, id, nil)
	}
	table, found, err := read(model.ResDecision, id)
	if err != nil || !found {
		return s, false, false
	}
	if versionlife.Str(table, "resource") != "" {
		return s, true, true
	}
	vid := versionlife.Str(table, "active_version_id")
	if vid == "" {
		return s, false, false
	}
	ver, found, err := read(model.ResDecisionVersion, vid)
	if err != nil || !found || ver["decision_id"] != id {
		return s, false, false
	}
	s = versionlife.SignatureOf(ver["table"])
	return s, false, s.Revision != ""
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
		s, permission, ok := v.c.lookup(id)
		if !ok {
			v.fail(at+"/parameters/id", "unknown_decision", "allowed: the name of a decision table of the app")
			return nil
		}
		if s.Revision == "" {
			if has {
				v.fail(at+"/signature", faultSchema, "a signature needs a value table in force")
			}
			for _, name := range keys(paths) {
				if !permission || paths[name] != "$response.body#/effect" {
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
			if got != column("", typ).Kind && (typ != "decimal" || got != model.Types[model.Int].Name) {
				v.fail(at, condition.FaultKindMismatch, "expected "+typ+", got "+got)
			}
			return
		}
	}
	if !scalarFits(typ, x) {
		v.fail(at, condition.FaultKindMismatch, "expected "+typ)
	}
}

func scalarFits(typ string, x any) bool {
	switch n := x.(type) {
	case json.Number:
		_, err := n.Int64()
		return typ == "decimal" || typ == "int" && err == nil
	case bool:
		return typ == "bool"
	case string:
		if typ == "string" {
			return true
		}
		t, known := map[string]model.Type{"time": model.Time, "date": model.Date, "id": model.Ref}[typ]
		if known {
			_, ok := model.ParamValue(t, n)
			return ok
		}
	}
	return false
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
	return s.Body["record_id"] == nil || s.Body["action"] == nil || s.Body["inputs"] != nil
}

// CheckedAnswer is checked before anything is kept. The private witness
// belongs to this very call, not the pointer in force at a later instant.
// Law: Expression.matching_column
func (s Step) CheckedAnswer(e versionlife.Evaluation, body map[string]any) bool {
	if s.Signature == nil {
		return body["outputs"] == nil && versionlife.Str(body, "effect") != ""
	}
	if e.Decision != versionlife.Str(s.Parameters, "id") || e.Version == "" || e.Version != versionlife.Str(body, "version_id") || !e.Signature.Matches(*s.Signature) {
		return false
	}
	values, _ := body["outputs"].(map[string]any)
	for name, typ := range s.Signature.Outputs {
		if !scalarFits(typ, values[name]) || !e.Signature.InDomain(name, values[name]) {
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
	if s.Signature != nil && ran {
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
