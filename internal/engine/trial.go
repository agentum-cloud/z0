// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// try answers the trial t of a request on r, and writes nothing. The questions, their fields and the record that is left are made by the code of the write
// ([clientWrite], [asMade], [admits], [waiting], [checkActions]), with the rule of t in the place of the one in force. It runs no Hook, takes no scope and no
// claim of a handler into account, and stores nothing, so a write that it lets through may be refused by any of them.
// Law: Trial.trial_is_the_write
func try(ctx context.Context, tx model.Tx, r model.Resource, t model.Trial) (out model.Tried, err error) {
	ctx, _ = FromOutside(model.WithScopeNotes(withoutChain(ctx), nil))
	ctx = model.WithActor(ctx, t.By)
	r.Judge, r.Waits, r.Only, r.Confirms = t.Judge, t.Waits, nil, nil
	upload, file := false, ""                // file: the field of the file that a download or an open gives
	for _, row := range model.Catalogue(r) { // the routes of a file have a name of their own, and the rule is asked of what they do with the record
		if row.Field != "" && row.Name == t.Action {
			if upload = row.Body == model.BodyFile; !upload {
				t.Op, t.Action, file = row.Op, "", row.Field
			}
		}
	}
	body := maps.Clone(t.New)
	named, err := trialBody(r, t.Op, body)
	if err != nil {
		return out, inNew(err)
	}
	move, declared := r.ActionByName(t.Action)
	if declared {
		if body, err = actionPatch(move, body); err != nil {
			return out, inNew(err)
		}
	}
	actions, sets, err := foretold(ctx, tx, r, t, body, named)
	if err != nil {
		return out, err
	}
	if upload {
		actions = []string{string(model.OpCreate), string(model.OpUpdate)}
	}
	if err := t.Reads(actions, sets); err != nil {
		return out, err
	}
	var old, rec model.Record
	if t.Op != model.OpCreate {
		if old, err = t.Record(); err != nil {
			return out, err
		}
	}
	rd := &reader{tx: tx, peers: r.Peers, memo: newMemo()} // nothing is written while it is asked
	req, by := request(ctx, r, t.Op), model.StampOf(ctx)
	req.Old, req.Action = old, t.Action
	as := ctx // the write; ctx stays that of a get, which is no part of it

	// an upload is asked of no record: old is what the caller looks at, and says no more than what a get of it shows
	if upload {
		if req, err = mayOne(ctx, rd, r, model.OpCreate, model.OpUpdate); err != nil {
			ref, refused := errors.AsType[*model.Refusal](err)
			if !refused {
				return out, err
			}
			out.Refusal = ref
		}
		out.Asked = asked(req)
		out.Hidden, out.Shown, err = getHides(ctx, tx, r, old)
		return out, err
	}
	switch {
	case t.Op == model.OpCreate:
		rec = model.StampCreate(body, by)
	case slices.ContainsFunc(r.Reads, func(q model.ReadOp) bool { return q.Name == t.Action }): // as [OpRead] asks it
		rec = old
	case t.Op == model.OpUpdate, t.Op == model.OpPatch:
		mk := replacing(r, body, by)
		if t.Op == model.OpPatch {
			mk = func(old model.Record, _ map[string]bool) (model.Record, error) { // a fault of a field that the patch leaves alone would tell what is stored in it
				return patching(r, body, by)(old, everyField(r))
			}
		}
		if id, _ := old["id"].(string); IsCoreMove(r, t.Action) {
			as = withCore(ctx, r, id, t.Action)
		} else if declared {
			as = withAction(ctx, r, id, t.Action)
		}
		if rec, err = clientWrite(as, tx, r, t.Op, old, body, rd, mk); err != nil {
			return out, inNew(err)
		}
		req = asMade(as, r, req, rec, rd)
	}
	if out.Stuck = declared && !move.Offered(old); out.Stuck { // the write makes no such step and is refused, whatever a rule says: the rule is asked of the step that was named
		req.Action = t.Action
	}
	asks := asksOf(r, req, old, rec)
	if t.Op == model.OpGet { // which is asked before its record is read
		req.Old = nil
		asks = []model.Request{req}
	}
	for _, ask := range asks { // what the rows of an action read was looked at for those that were foretold, and for no other
		if !slices.Contains(actions, cmp.Or(ask.Action, string(ask.Op))) {
			return out, errors.New("engine: a trial is judged as an action that was not foretold")
		}
	}
	out.Asked = asked(asks[0])
	in, err := admitsAll(as, rd, r, asks, old, rec)
	err = waiting(as, rd, r, err, old, rec, asks...)
	switch ref, refused := errors.AsType[*model.Refusal](err); {
	case refused:
		out.Refusal = ref
	case err != nil:
		return out, err
	case !in:
		out.Refusal = &model.Refusal{Resource: r.Name}
	case rec != nil && !out.Stuck: // after the rule, as every write is
		if err := checkActions(as, r, old, rec, body); err != nil {
			return out, inNew(err)
		}
	}
	seen := old
	if t.Op == model.OpCreate {
		seen = rec
	}
	out.Hidden, out.Shown, err = getHides(ctx, tx, r, seen)
	// a file that the get leaves out is not found, nor is one that a record is known to be without (a field that the caller is not shown is not in old: nothing is said of it)
	if stored, told := old[file]; out.Refusal == nil && file != "" && (out.Hidden[file] || told && stored == nil) {
		out.Refusal = &model.Refusal{Resource: r.Name}
	}
	return out, err
}

// trialBody prepares the body of a request of op, which it changes, as the route of it does. What it says of a patch is of the members that it sends, as it is
// said once more of the record that they leave. A Secret and a file that are not sent are no fault: no rule reads one, so a trial does without.
func trialBody(r model.Resource, op model.Op, body model.Record) (named Names, err error) {
	r.Fields = slices.Clone(r.Fields)
	for i, f := range r.Fields {
		r.Fields[i].Optional = f.Optional || f.Secret || f.Type == model.File
	}
	switch op {
	case model.OpCreate:
		return nil, PrepareCreate(r, body, false)
	case model.OpUpdate:
		return PrepareReplace(r, body)
	case model.OpPatch:
		if err := Prepare(r, body, true); err != nil {
			return nil, err
		}
		return nil, check(r, body, func(f model.Field) bool { _, sent := body[f.Name]; return !sent })
	}
	return nil, nil
}

// foretold is what is known of a trial before any data is read: the actions that its request may be judged as, whatever is stored, and the fields that it sets.
func foretold(ctx context.Context, tx model.Tx, r model.Resource, t model.Trial, body model.Record, named Names) (actions, sets []string, err error) {
	var outside map[string]bool
	if t.Op == model.OpUpdate { // a guarded field that no record shows the subject is kept
		rd := &reader{tx: tx, peers: r.Peers}
		_, err := ruleScope(ctx, rd, r, request(ctx, r, model.OpGet))
		if _, refused := errors.AsType[*model.Refusal](err); refused {
			outside = outsideOf(r, everyField(r))
		} else if err != nil {
			return nil, nil, err
		} else {
			outside = outsideOf(r, neverShown(r, rd.mask))
		}
	}
	ends := map[string]any{}
	for _, f := range r.Fields {
		v, sent := body[f.Name]
		_, own := named[f.Name]
		if t.Op != model.OpUpdate && (t.Op != model.OpPatch || !sent) || t.Op == model.OpUpdate && !own && keeps(f, own, outside) { // (one that is named is compared with what is stored, though it is kept)
			continue
		}
		sets = append(sets, f.Name)
		if v == nil && t.Op == model.OpUpdate { // which puts the Default in
			v = model.DefaultValue(f)
		}
		ends[f.Name] = v
	}
	for _, name := range r.Derivable(t.Action, ends) {
		actions = append(actions, cmp.Or(name, string(t.Op)))
	}
	return actions, sets, nil
}

// inNew is err, a fault of the body of the request tried, as one of the member new of the trial; any other error is as it is.
func inNew(err error) error {
	inv, ok := errors.AsType[*Invalid](err)
	if !ok {
		return err
	}
	items := make([]map[string]any, len(inv.Errs))
	for i, e := range inv.Errs {
		items[i] = map[string]any{"field": "/new" + e.Field, "code": e.Code, "detail": e.Detail}
	}
	return &model.Answer{Status: http.StatusBadRequest, Code: model.CodeInvalidBody, Detail: "new: " + inv.Msg, Members: map[string]any{"errors": items}}
}
