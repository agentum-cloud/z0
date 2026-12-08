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
	if name == "" && activating(ctx, r, old) { // the core move of a Digest resource has no field to derive it from: the rule and the Hook are told its name
		return model.ActivateMove
	}
	return name
}

// activating says the write of old is the one OpActivate makes.
func activating(ctx context.Context, r model.Resource, old model.Record) bool {
	mark, _ := ctx.Value(activateKey{}).(activateMark)
	return mark.resource == r.Name && mark.id == old["id"]
}

// activateKey marks the write of OpActivate, so that the Hook and the rule see Request.Move activate: that write of that record only (a
// write a Hook asks for, or a question, is its own action: runQueue and withoutChain clear the mark next to wantKey).
type activateKey struct{}

type activateMark struct{ resource, id string }

// checkMoves is the fault of a write that is not a legal step of the declared moves: it makes the moves of two fields, it is not
// the move the route names, or it breaks a Strict field (it starts a record away from the Default, or changes the field by no edge).
// old is nil for a create.
func checkMoves(ctx context.Context, r model.Resource, old, rec model.Record) error {
	if old != nil {
		if name, _ := r.Derive(old, rec, ""); name == model.ActivateMove && !activating(ctx, r, old) { // a Digest resource's status moves by its activate and nothing else: no write makes the value, so a key would be active with none
			if _, digest := r.DigestField(); digest {
				m, _ := r.MoveByName(name)
				return newInvalid([]FieldError{{Field: "/" + m.Field, Code: model.CodeMoveRefused, Detail: fmt.Sprintf("the move %q is made by POST /%s/{id}/%s alone: it makes the value of the key", name, r.Plural, name)}})
			}
		}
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
	req.Move = q.Name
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
	if partitioned(r.Peers) { // an evaluate reads the table of another resource: the list of the request is read here, once for the attempt
		ps, set, perr := partitionsOf(tx, r.Peers, req, "")
		if perr != nil {
			return nil, false, perr
		}
		req.Partitions = model.NewPartitionList(ps, set)
	}
	rec, err := q.Run(ctx, rd, req, allowed, old, body)
	return rec, err == nil, err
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
