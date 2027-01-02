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

// core is set only by withActivate: the write is core's activate of a Digest resource, which owns its Only entry (model.CoreOwner, Lean
// L5 routed). It is the mark's, so it names that record alone and is cleared with it.
type actionMark struct {
	resource, id, action string
	core                 bool
}

func withAction(ctx context.Context, r model.Resource, id, action string) context.Context {
	return context.WithValue(ctx, actionKey{}, actionMark{r.Name, id, action, false})
}

// withActivate marks the write of the record id as core's activate: OpActivate, a create judged as it (activatedAtCreate) and the probe's
// ask of it. Nothing else sets the core bit; OpAction's withAction never does.
func withActivate(ctx context.Context, r model.Resource, id string) context.Context {
	return withCore(ctx, r, id, model.ActionActivate)
}

// withCore marks the write of the record id as core's action of a Digest resource, the activate or the regenerate (IsCoreMove).
func withCore(ctx context.Context, r model.Resource, id, move string) context.Context {
	return context.WithValue(ctx, actionKey{}, actionMark{r.Name, id, move, true})
}

// owner is who makes the write of old for the Only entries: core when the core bit names this record, else handler (Request.Handler, which
// stays as it is: rows see nothing new).
func owner(ctx context.Context, r model.Resource, old model.Record, handler string) string {
	if activating(ctx, r, old) {
		return model.CoreOwner
	}
	return handler
}

// named is the action the route names for the write of old, "" for any other write.
func named(ctx context.Context, r model.Resource, old model.Record) string {
	m, _ := ctx.Value(actionKey{}).(actionMark)
	if old == nil || m.resource != r.Name || m.id != old["id"] {
		return ""
	}
	return m.action
}

// namedInput is the Input of the action the route names for the write of old to rec: the Immutable fields, and the Strict fields no
// action sets, that write may change. It
// opens only when the write is judged as that action: a named route whose record makes another action's edge too, and so is judged as
// that one (Derive), opens none. A write Derive faults (the route's edge not made) keeps it open: checkActions refuses it as action_refused.
// A derived action never opens one.
func namedInput(ctx context.Context, r model.Resource, old, rec model.Record) []string {
	name := named(ctx, r, old)
	if judged, err := r.Derive(old, rec, name); err == nil && judged != name {
		return nil
	}
	m, _ := r.ActionByName(name)
	return m.Input
}

// derived is the action a write of old to rec is: what the route asked for, else the edge the two make. The error is held until the rule
// has answered and the version is checked (checkActions), so that a stranger and a stale client learn nothing of the record's state.
func derived(ctx context.Context, r model.Resource, old, rec model.Record) string {
	if old == nil { // a create starts a record; it is no step
		return ""
	}
	name, _ := r.Derive(old, rec, named(ctx, r, old))
	if name == "" && activating(ctx, r, old) { // the core action of a Digest resource has no field to derive it from: the rule and the Hook are told its name
		return named(ctx, r, old)
	}
	return name
}

// activating says the write of old is core's activate (the core bit of its mark): OpActivate's, or a create judged as it.
func activating(ctx context.Context, r model.Resource, old model.Record) bool {
	m, _ := ctx.Value(actionKey{}).(actionMark)
	return m.core && named(ctx, r, old) != ""
}

// A guard is one check of a write that reads the stored record, old, to decide: reads declares each field whose stored value it reads, and
// check reads only that field's stored and new value (the step g (o g) (n g) of the law), and accepts a value the write leaves as it is. The
// guarded fields are derived from these declarations alone (guarded), never from a list of kinds; TestEachGuardReadsOnlyWhatItDeclares holds
// each guard to its own. A check that reads a stored value to decide about another field is a rule, not a guard.
// Law: MaskWrite.noninterference_any_order
type guard struct {
	reads func(r model.Resource, f model.Field) bool
	check func(ctx context.Context, r model.Resource, old, rec, body model.Record) error // nil: claimFiles, which commit runs with the store
}

// guards are the checks of a write that read old, in the order checkActions asks them, then claimFiles's declaration: a File field the write
// changes is claimed anew, so its stored value decides whether a claim is made.
var guards = [...]guard{
	{func(_ model.Resource, f model.Field) bool { return f.Generated || f.HookSet }, func(_ context.Context, r model.Resource, old, _, body model.Record) error {
		if old == nil { // a create's body is PrepareCreate's, judged before the defaults go in
			return nil
		}
		return checkGenerated(r, old, body)
	}},
	{func(r model.Resource, f model.Field) bool { return f.Immutable || r.StrictIn(f) }, func(ctx context.Context, r model.Resource, old, rec, _ model.Record) error {
		if old == nil {
			return nil
		}
		return checkImmutable(r, old, rec, namedInput(ctx, r, old, rec))
	}},
	{actionField, func(ctx context.Context, r model.Resource, old, rec, _ model.Record) error {
		if old == nil {
			return nil
		}
		if _, err := r.Derive(old, rec, named(ctx, r, old)); err != nil {
			field := ""
			if m, ok := r.ActionByName(named(ctx, r, old)); ok {
				field = m.Field
			}
			return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeActionRefused, Detail: err.Error()}})
		}
		return nil
	}},
	{func(_ model.Resource, f model.Field) bool { return f.Strict }, func(_ context.Context, r model.Resource, old, rec, _ model.Record) error {
		if field, why := r.StrictFault(old, rec, nil); field != "" {
			return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeActionRefused, Detail: why}})
		}
		return nil
	}},
	{func(r model.Resource, f model.Field) bool {
		return len(r.Only) > 0 && (f.Strict || f.Immutable || onlyReads(r, f))
	}, // effectFault's view
		func(ctx context.Context, r model.Resource, old, rec, _ model.Record) error {
			return onlyFault(ctx, r, old, rec)
		}},
	{func(_ model.Resource, f model.Field) bool { return f.Type == model.File }, nil},
}

// guarded says some guard reads the stored value of f to decide a write: such a field the caller's mask hides is outside its write (outsideOf).
// Law: MaskWrite.noninterference_any_order
func guarded(r model.Resource, f model.Field) bool {
	return slices.ContainsFunc(guards[:], func(g guard) bool { return g.reads(r, f) })
}

// actionField says f is the Enum field of a declared action: the action a write derives, and its From, read the stored value.
func actionField(r model.Resource, f model.Field) bool {
	return slices.ContainsFunc(r.Actions, func(m model.Action) bool { return m.Field == f.Name })
}

// onlyReads says f is the field or an Input of an action r.Only gives a handler: effectFault holds it Strict or Immutable for any other request.
func onlyReads(r model.Resource, f model.Field) bool {
	return slices.ContainsFunc(r.Actions, func(m model.Action) bool {
		_, only := r.ActionOwner(m.Name)
		return only && (m.Field == f.Name || slices.Contains(m.Input, f.Name))
	})
}

// checkActions is the fault of a write that a guard refuses: it names a Generated or HookSet field with another value than the stored one
// (body is the client's, nil for none), it changes an Immutable field, or a Strict field no action sets, outside the Input of the action the
// route names (checkImmutable), it makes the actions of two fields, it is not the action the route names, or it breaks a Strict field (it starts
// a record away from the Default, or changes the field by no edge), or the effect of another's action (onlyFault). old is nil for a create.
// Every write asks it after the rule and the If-Match test (finish, OpCreate, activatedAtCreate), never before (defence in depth: a
// guarded field the caller's mask hides is outside its write, so no guard compares a value of it the caller sent).
func checkActions(ctx context.Context, r model.Resource, old, rec, body model.Record) error {
	for _, g := range guards {
		if g.check == nil {
			continue
		}
		if err := g.check(ctx, r, old, rec, body); err != nil {
			return err
		}
	}
	return nil
}

// onlyFault is the fault of a write that makes the effect of an action r.Only gives to another handler than the request's: for such a request the action's Enum field is Strict (its edges are derived and refused by ruleScope's key check), with
// no stale step to the Default when the Default is the action's To, and its Input is Immutable, which a create leaves empty (absent or
// null, never the zero value) or at its Default. The owner's writes are not asked here. It runs on the record after the Hook.
// Law: OnlyEffect.only_effect_by_handler
func onlyFault(ctx context.Context, r model.Resource, old, rec model.Record) error {
	if len(r.Only) == 0 {
		return nil
	}
	h := owner(ctx, r, old, request(ctx, r, model.OpPatch).Handler)
	return effectFault(ctx, r, old, rec, func(move string) bool { o, _ := r.ActionOwner(move); return o == h })
}

// effectFault is onlyFault for the actions own does not say are the request's: every Only action with own(name) false has its Enum field Strict
// and its Input Immutable in this write. The fact stage of ruleScope passes name == the action it admits (an owned action of the same
// handler, another's, or the {res, patch} claim's, is "not its own" there): a confirming write that also makes another action's effect is judged by the rows.
func effectFault(ctx context.Context, r model.Resource, old, rec model.Record, own func(move string) bool) error {
	view := r // r as this request sees it: the fields of the actions it does not own are Strict or Immutable
	view.Fields = slices.Clone(r.Fields)
	var closed, inputs []string // the fields whose stale step would make a non-owned action's To; its Inputs
	for _, m := range r.Actions {
		if _, ok := r.ActionOwner(m.Name); !ok || own(m.Name) { // a {res, patch} claim takes every action of the resource, so each is Only for the effect too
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
	if field, why := view.StrictFault(old, rec, closed); field != "" {
		return newInvalid([]FieldError{{Field: "/" + field, Code: model.CodeActionRefused, Detail: why}})
	}
	if old != nil {
		return checkImmutable(view, old, rec, namedInput(ctx, r, old, rec))
	}
	var errs []FieldError
	for _, name := range inputs {
		f, _ := r.Field(name)
		if v := rec[name]; v != nil && !model.SameValue(f, v, model.DefaultValue(f)) {
			errs = append(errs, FieldError{Field: "/" + name, Code: model.CodeImmutable, Detail: fmt.Sprintf("field %q is set by the handler of its action: a new record leaves it empty or at its Default", name)})
		}
	}
	if len(errs) > 0 {
		return newInvalid(errs)
	}
	return nil
}

// OpRead answers the read-only operation q of r on the live record id, in tx: the rule is asked for the action q.Name on the record
// unchanged, with the refusal's row (a refusal of a record the caller cannot get is not found, as a write's), then q.Run answers. found
// is false when there is no record it can be asked of. It writes nothing.
func OpRead(ctx context.Context, tx model.Tx, r model.Resource, q model.ReadOp, id string, body model.Record) (model.Record, bool, error) {
	old, ok, err := GetLive(tx, r.Name, id)
	if err != nil || !ok {
		return nil, false, err
	}
	if len(q.Required) > 0 {
		shown, found, e := getAs(ctx, &reader{tx: tx, peers: r.Peers}, r.Name, id)
		if e != nil || !found {
			return nil, false, e
		}
		for _, field := range q.Required {
			if _, ok := shown[field]; !ok {
				return nil, false, nil
			}
		}
	}
	rd := &reader{tx: tx, peers: r.Peers}
	req := request(ctx, r, model.OpPatch)
	req.Action = q.Name
	in, err := admits(ctx, rd, r, req, old, old)
	if err == nil && !in {
		err = &model.Refusal{Resource: r.Name}
	}
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		_, can, gerr := get(readUnder(ctx, r, asksOf(r, req, old, old)...), tx, r, id, false) // what a GET of this record would return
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
	rec, err := q.Run(asking(ctx, rd), rd, req, questions(ctx, tx, r), old, body)
	return rec, err == nil, err
}

func questions(ctx context.Context, tx model.Tx, r model.Resource) model.Asks {
	return model.Asks{
		Allowed: func(asked model.Request) error { return AllowedIn(ctx, tx, r.Peers, asked) },
		Hidden: func(resource string, rec model.Record) (map[string]bool, error) {
			return hiddenOn(ctx, tx, r.Peers[resource], rec)
		},
		Shown: func(resource, id string, withDeleted bool) (model.Record, bool, error) {
			return shownAs(ctx, &reader{tx: tx, peers: r.Peers}, resource, id, withDeleted, true)
		},
		Get: func(resource, id string) (model.Record, bool, error) {
			return getDeletedAs(ctx, &reader{tx: tx, peers: r.Peers}, resource, id)
		},
		Try: func(resource string, t model.Trial) (model.Tried, error) { return try(ctx, tx, r.Peers[resource], t) },
	}
}

// OpAction makes the action m of r on the live record id: the Input fields of body and the value m ends in, as one patch that must be
// that action, so the hook, the rule, the version and the outbox see what a PATCH of the same fields would be.
func OpAction(ctx context.Context, tx model.Tx, r model.Resource, m model.Action, id string, body model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	patch, err := actionPatch(m, body)
	if err != nil {
		return nil, false, err
	}
	return OpPatch(withAction(ctx, r, id, m.Name), tx, r, id, patch, by, ifMatch)
}

// actionPatch is the patch that the action m makes with body: its Input and the value it ends in.
func actionPatch(m model.Action, body model.Record) (model.Record, error) {
	patch := model.Record{}
	for k, v := range body {
		if !slices.Contains(m.Input, k) && (k != m.Field || !m.Any) {
			return nil, newInvalid([]FieldError{{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("field %q is not an input of the action %q", k, m.Name)}})
		}
		patch[k] = v
	}
	if !m.Any && m.Field != "" { // an action with no Field writes its Input alone
		patch[m.Field] = m.To
	}
	return patch, nil
}
