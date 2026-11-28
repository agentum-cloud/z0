// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"log/slog"
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

// Refused is a write the hook of the resource refused: Msg is the text of the error it returned, which the API sends to the
// client as a 422.
type Refused struct{ Msg string }

func (e *Refused) Error() string { return e.Msg }

// runHook gives the hook of r the new record rec (stamped or merged; a copy, so a refusal leaves rec alone) and returns the
// record it leaves, or an error: a *Refused when the hook refused (or panicked: logged, never shown, as a rule that panics is),
// an *Invalid when the record fails its Check after the hook. The system fields are the engine's: the hook's change to any of
// them is undone, so a hook cannot move a write to another id or version. A resource with no hook returns rec as it is.
func runHook(ctx context.Context, r model.Resource, op model.Action, old, rec model.Record) (model.Record, error) {
	if r.Hook == nil {
		return rec, nil
	}
	next := model.Record(cloneMap(rec))
	req := model.Request{Resource: r.Name, Actor: model.ActorFrom(ctx).ID, Op: op, Old: cloneMap(old)}
	if err := callHook(ctx, r, req, next); err != nil {
		return nil, err
	}
	for _, f := range model.SystemFields {
		if v, ok := rec[f.Name]; ok {
			next[f.Name] = v
		} else {
			delete(next, f.Name)
		}
	}
	for k, v := range next { // a null removes the member, as in a patch
		if v == nil {
			delete(next, k)
		}
	}
	normalize(r, next)
	user := maps.Clone(next)
	model.StripSystem(user)
	if err := Check(r, user); err != nil {
		return nil, err
	}
	return next, nil
}

func callHook(ctx context.Context, r model.Resource, req model.Request, rec model.Record) (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "z0: the hook panicked", "resource", r.Name, "op", req.Op, "panic", p)
			err = &Refused{Msg: "the hook failed"}
		}
	}()
	if err := r.Hook(ctx, req, rec); err != nil {
		return &Refused{Msg: err.Error()}
	}
	return nil
}

// cloneMap is a deep copy of a record, so that a hook cannot change the stored one through a nested object or array.
func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return cloneMap(v)
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = cloneValue(e)
		}
		return out
	}
	return v
}
