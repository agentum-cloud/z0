// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// wantKey carries the name of the move a route asks for (POST /orders/{id}/approve): the one write that must be that move.
type wantKey struct{}

func wantFrom(ctx context.Context) string {
	s, _ := ctx.Value(wantKey{}).(string)
	return s
}

// derived is the move a write of old to rec is: what the route asked for, else the edge the two make. The error is held until the rule
// has answered and the version is checked (checkMoves), so that a stranger and a stale client learn nothing of the record's state.
func derived(ctx context.Context, r model.Resource, old, rec model.Record) string {
	if old == nil { // a create starts a record; it is no step
		return ""
	}
	name, _ := r.Derive(old, rec, wantFrom(ctx))
	return name
}

// checkMoves is the fault of a write that is not a legal step of the declared moves: it makes the moves of two fields, it is not
// the move the route names, or it breaks a Strict field (it starts a record away from the Default, or changes the field by no edge).
// old is nil for a create.
func checkMoves(ctx context.Context, r model.Resource, old, rec model.Record) error {
	if old != nil {
		if _, err := r.Derive(old, rec, wantFrom(ctx)); err != nil {
			field := ""
			if m, ok := r.MoveByName(wantFrom(ctx)); ok {
				field = m.Field
			}
			return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeMoveRefused, Detail: err.Error()}})
		}
	}
	if field, why := r.StrictFault(old, rec); field != "" {
		return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeMoveRefused, Detail: why}})
	}
	return nil
}

// edits lists the declared fields old and rec differ in, other than the field of move m and its Input.
func edits(r model.Resource, m model.Move, old, rec model.Record) []string {
	var out []string
	for _, f := range r.Fields {
		if f.Name != m.Field && !slices.Contains(m.Input, f.Name) && !sameValue(f, old[f.Name], rec[f.Name]) {
			out = append(out, f.Name)
		}
	}
	return out
}

// OpMove makes the move m of r on the live record id: the Input fields of body and the value m ends in, as one patch that must be
// that move, so the hook, the rule, the version and the outbox see what a PATCH of the same fields would be.
func OpMove(ctx context.Context, tx model.Tx, r model.Resource, m model.Move, id string, body model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	patch := model.Record{}
	for k, v := range body {
		if !slices.Contains(m.Input, k) && (k != m.Field || !m.Any) {
			return nil, false, newInvalid([]FieldError{{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("field %q is not an input of the move %q", k, m.Name)}})
		}
		patch[k] = v
	}
	if !m.Any {
		patch[m.Field] = m.To
	}
	return OpPatch(context.WithValue(ctx, wantKey{}, m.Name), tx, r, id, patch, by, ifMatch)
}
