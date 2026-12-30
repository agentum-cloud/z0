// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package versionlife

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Signature is the interface a call reads of a value table. All of its
// parameters and results are required, scalar and non-null in this grammar.
// A step carries only the result names it requested. Revision compares the
// complete declaration, including the domains and order of ranked values.
type Signature struct {
	domains  map[string]any    // retained only by the in-process witness
	Revision string            `json:"revision"`
	Inputs   map[string]string `json:"inputs"`
	Outputs  map[string]string `json:"outputs"`
}

// SignatureOf reads a checked value table. Computed inputs, row order, formulas
// and defaults are implementation, not part of a caller's interface.
func SignatureOf(table any) Signature {
	t, _ := table.(map[string]any)
	s := Signature{Inputs: map[string]string{}, Outputs: map[string]string{}}
	ins, _ := t["inputs"].([]any)
	for _, x := range ins {
		in, _ := x.(map[string]any)
		if typ := Str(in, "type"); typ != "" {
			s.Inputs[Str(in, "name")] = typ
		}
	}
	domains := map[string]any{}
	outs, _ := t["outputs"].([]any)
	for _, x := range outs {
		out, _ := x.(map[string]any)
		name, typ := Str(out, "name"), Str(out, "type")
		if values, has := out["values"]; has {
			typ = "string"
			domains[name] = values
		}
		if typ == "" {
			return Signature{}
		}
		s.Outputs[name] = typ
	}
	if len(s.Outputs) > 0 {
		raw, _ := json.Marshal([]any{s.Inputs, s.Outputs, domains})
		s.Revision = model.DigestHex(string(raw))
		s.domains = domains
	}
	return s
}

// InDomain checks a ranked answer against the actual declaration. The domain
// itself need not be copied to a flow or made available to a reader of one.
func (s Signature) InDomain(column string, value any) bool {
	values, ranked := s.domains[column]
	if !ranked {
		return true
	}
	choices, _ := values.([]any)
	return slices.Contains(choices, value)
}

// Select returns the names retained by a step. Sources are paths, not aliases.
func (s Signature) Select(outputs map[string]string) Signature {
	selected := map[string]string{}
	for _, path := range outputs {
		if k, ok := strings.CutPrefix(path, "outputs/"); ok {
			selected[k] = s.Outputs[k]
		}
	}
	s.Outputs = selected
	return s
}

// Matches checks the revision as well as the projection actually used to type expressions.
func (s Signature) Matches(want Signature) bool {
	if s.Revision == "" || s.Revision != want.Revision || !maps.Equal(s.Inputs, want.Inputs) {
		return false
	}
	for k, t := range want.Outputs {
		if t == "" || s.Outputs[k] != t {
			return false
		}
	}
	return true
}

// Evaluation records the declaration actually evaluated. Like a Judged answer,
// it travels only in the context of the driver's in-process call. A fresh read
// of the active pointer after the response could see a different version.
type Evaluation struct {
	Decision, Version string
	Signature         Signature
}

type evaluationKey struct{}

// WithEvaluation asks to retain the source of this one value-table response.
func WithEvaluation(ctx context.Context, e *Evaluation) context.Context {
	return context.WithValue(ctx, evaluationKey{}, e)
}

// Evaluated records a successful value-table call in the transaction that read its version.
func Evaluated(ctx context.Context, id, version string, table any) {
	if e, ok := ctx.Value(evaluationKey{}).(*Evaluation); ok {
		*e = Evaluation{id, version, SignatureOf(table)}
	}
}
