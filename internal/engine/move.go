// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// actionKey marks the one write that is the action a route names (POST /orders/{id}/approve, Tx.Action, OpActivate, a create judged as
// its activate): that write of that record only. A write a Hook asks for, and a question, are their own: runQueue and withoutChain clear it.
type actionKey struct{}

type actionMark struct{ resource, id, action string }

func withAction(ctx context.Context, r model.Resource, id, action string) context.Context {
	return context.WithValue(ctx, actionKey{}, actionMark{r.Name, id, action})
}

// named is the action the route names for the write of old, "" for any other write.
func named(ctx context.Context, r model.Resource, old model.Record) string {
	m, _ := ctx.Value(actionKey{}).(actionMark)
	if old == nil || m.resource != r.Name || m.id != old["id"] {
		return ""
	}
	return m.action
}

// namedInput is the Input of the action the route names for the write of old to rec: the Immutable fields that write may change. It
// opens only when the write is judged as that action: a named route whose record makes another action's edge too, and so is judged as
// that one (Derive), opens none. A write Derive faults (the route's edge not made) keeps it open: checkMoves refuses it as action_refused.
// A derived action never opens one.
func namedInput(ctx context.Context, r model.Resource, old, rec model.Record) []string {
	name := named(ctx, r, old)
	if judged, err := r.Derive(old, rec, name); err == nil && judged != name {
		return nil
	}
	m, _ := r.MoveByName(name)
	return m.Input
}

// derived is the move a write of old to rec is: what the route asked for, else the edge the two make. The error is held until the rule
// has answered and the version is checked (checkMoves), so that a stranger and a stale client learn nothing of the record's state.
func derived(ctx context.Context, r model.Resource, old, rec model.Record) string {
	if old == nil { // a create starts a record; it is no step
		return ""
	}
	name, _ := r.Derive(old, rec, named(ctx, r, old))
	if name == "" && activating(ctx, r, old) { // the core move of a Digest resource has no field to derive it from: the rule and the Hook are told its name
		return model.ActivateMove
	}
	return name
}

// activating says the write of old is the one OpActivate makes (or a create judged as it): the activate of a Digest resource.
func activating(ctx context.Context, r model.Resource, old model.Record) bool {
	_, digest := r.DigestField()
	return digest && named(ctx, r, old) == model.ActivateMove
}

// checkMoves is the fault of a write that is not a legal step of the declared moves: it makes the moves of two fields, it is not
// the move the route names, or it breaks a Strict field (it starts a record away from the Default, or changes the field by no edge).
// old is nil for a create.
func checkMoves(ctx context.Context, r model.Resource, old, rec model.Record) error {
	if old != nil {
		if name, _ := r.Derive(old, rec, ""); name == model.ActivateMove && !activating(ctx, r, old) { // a Digest resource's status moves by its activate and nothing else: no write makes the value, so a key would be active with none
			if _, digest := r.DigestField(); digest {
				m, _ := r.MoveByName(name)
				return newInvalid([]FieldError{{Field: "/" + m.Field, Code: model.CodeMoveRefused, Detail: fmt.Sprintf("the action %q is made by POST /%s/{id}/%s alone: it makes the value of the key", name, r.Plural, name)}})
			}
		}
		if _, err := r.Derive(old, rec, named(ctx, r, old)); err != nil {
			field := ""
			if m, ok := r.MoveByName(named(ctx, r, old)); ok {
				field = m.Field
			}
			return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeMoveRefused, Detail: err.Error()}})
		}
	}
	if field, why := r.StrictFault(old, rec); field != "" {
		return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeMoveRefused, Detail: why}})
	}
	return onlyFault(ctx, r, old, rec)
}

// onlyFault is the fault of a write that makes the effect of an action r.Only gives to another handler than the request's (Lean L4b,
// OnlyEffect): for such a request the action's Enum field is Strict (its edges are derived and refused by ruleScope's key check), with
// no stale step to the Default when the Default is the action's To, and its Input is Immutable, which a create leaves empty (absent or
// null, never the zero value) or at its Default. The owner's writes are not asked here. It runs on the record after the Hook.
func onlyFault(ctx context.Context, r model.Resource, old, rec model.Record) error {
	if len(r.Only) == 0 {
		return nil
	}
	h := request(ctx, r, model.OpPatch).Handler
	view := r // r as this request sees it: the fields of the actions it does not own are Strict or Immutable
	view.Fields = slices.Clone(r.Fields)
	var closed, inputs []string // the fields whose stale step would make a non-owned action's To; its Inputs
	for _, m := range r.Moves {
		o, ok := r.Only[m.Name]
		if !ok { // a {res, patch} claim takes every action of the resource, so each is Only for the effect too
			o, ok = r.Only[string(model.OpPatch)]
		}
		if !ok || o == h {
			continue
		}
		inputs = append(inputs, m.Input...)
		for i, f := range view.Fields {
			switch {
			case f.Name == m.Field:
				view.Fields[i].Strict = true
				if d, _ := model.DefaultValue(f).(string); !m.Any && m.To == d {
					closed = append(closed, f.Name)
				}
			case slices.Contains(m.Input, f.Name):
				view.Fields[i].Immutable = true
			}
		}
	}
	if field, why := view.StrictFault(old, rec); field != "" {
		return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeMoveRefused, Detail: why}})
	}
	for _, name := range closed {
		f, _ := r.Field(name)
		o, _ := old[name].(string)
		n, _ := rec[name].(string) // an absent value is "" on both sides: kept is no step (Lean strictOk, val 0 = 0)
		if old != nil && n != o && !slices.Contains(f.Enum, o) {
			return newInvalid([]FieldError{{Field: "/" + name, Code: model.CodeMoveRefused, Detail: fmt.Sprintf("%q cannot become %q: the action that leads there is another handler's", o, n)}})
		}
	}
	if old != nil {
		return checkImmutable(view, old, rec, namedInput(ctx, r, old, rec))
	}
	var errs []FieldError
	for _, name := range inputs {
		f, _ := r.Field(name)
		if v := rec[name]; v != nil && !sameValue(f, v, model.DefaultValue(f)) {
			errs = append(errs, FieldError{Field: "/" + name, Code: model.CodeImmutable, Detail: fmt.Sprintf("field %q is set by the handler of its action: a new record leaves it empty or at its Default", name)})
		}
	}
	if len(errs) > 0 {
		return newInvalid(errs)
	}
	return nil
}

// edits lists the declared fields old and rec differ in, other than the field of move m, its Input and a HookSet field (Lean L4c,
// HookSetEdit): no body writes a HookSet field (checkGenerated), so its change is the Hook's, never an edit of the request.
func edits(r model.Resource, m model.Move, old, rec model.Record) []string {
	var out []string
	for _, f := range r.Fields {
		if !f.HookSet && f.Name != m.Field && !slices.Contains(m.Input, f.Name) && !sameValue(f, old[f.Name], rec[f.Name]) {
			out = append(out, f.Name)
		}
	}
	return out
}

// OpRead answers the read-only operation q of r on the live record id, in tx: the rule is asked for the move q.Name on the record
// unchanged, with the refusal's row (a refusal of a record the caller cannot get is not found, as a write's), then q.Run answers. found
// is false when there is no record it can be asked of. It writes nothing.
func OpRead(ctx context.Context, tx model.Tx, r model.Resource, q model.ReadOp, id string, body model.Record) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, r.Name, id)
	if err != nil || !ok {
		return nil, false, err
	}
	rd := &reader{tx: tx, peers: r.Peers}
	req := request(ctx, r, model.OpPatch)
	req.Action = q.Name
	in, err := admits(ctx, rd, r, req, old, old)
	if err == nil && !in {
		err = &model.Refusal{Resource: r.Name}
	}
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		_, can, gerr := get(ctx, tx, r, id, false) // what a GET of this record would return
		if _, refused := errors.AsType[*model.Refusal](gerr); refused {
			gerr = nil
		}
		if gerr != nil || !can {
			return nil, false, gerr
		}
	}
	if err != nil {
		return nil, false, err
	}
	allowed := func(asked model.Request) error { return AllowedIn(ctx, tx, r.Peers, asked) }
	rec, err := q.Run(ctx, rd, req, allowed, old, body)
	return rec, err == nil, err
}

// OpMove makes the move m of r on the live record id: the Input fields of body and the value m ends in, as one patch that must be
// that move, so the hook, the rule, the version and the outbox see what a PATCH of the same fields would be.
func OpMove(ctx context.Context, tx model.Tx, r model.Resource, m model.Move, id string, body model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	patch := model.Record{}
	for k, v := range body {
		if !slices.Contains(m.Input, k) && (k != m.Field || !m.Any) {
			return nil, false, newInvalid([]FieldError{{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("field %q is not an input of the action %q", k, m.Name)}})
		}
		patch[k] = v
	}
	if !m.Any && m.Field != "" { // a move with no Field writes its Input alone
		patch[m.Field] = m.To
	}
	return OpPatch(withAction(ctx, r, id, m.Name), tx, r, id, patch, by, ifMatch)
}
