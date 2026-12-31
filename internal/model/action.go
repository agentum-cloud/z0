// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// CodeActionRefused is the code of a record that cannot take an action from where it is: the field code of a write that is not a legal step of
// the actions a resource declares (the 400 invalid_record), and the answer's own of an outbox row no retry or discard may change (a 409).
const CodeActionRefused = "action_refused"

// ReservedActions are the names an action may not take: every Op (a Rule names an Op and an action by one string,
// so an action called "list" would be granted by the grant of the list), "read" (the scope "<plural>:read" is the read every
// scope implies, not an action's), the route words "search" and "batch", and the names "mcp" and "healthz" that a resource may not be called either.
var ReservedActions = append(func() (out []string) {
	for _, a := range Ops {
		out = append(out, string(a))
	}
	return out
}(), "read", "search", "batch", "mcp", "healthz")

// Action is a named step of an Enum field: the write that sets Field to To on a record whose value is one of From (any value but To
// when Any, which takes To from the body). Input names the fields the same write may set with it. HighImpact is the flag of an
// action that a client asks its person about first: the catalogue's Effect labels it, and no permission reads it.
type Action struct {
	Name, Field, To  string
	From             []string
	Any              bool
	Input            []string
	HighImpact       bool
	ScopeDescription string `json:"-"`
	Comment          string // what the action does, in words, for people and agents: 1 to MaxComment characters, "" for none
	// Served is what the route that serves the action reads (a module's z0.Route, or core's own of an outbox row), nil when the engine serves it.
	// The row of the catalogue is made from it, so the catalogue, the OpenAPI document, the control and the flow engine say of the action what its
	// route does: it takes no Idempotency-Key, and its body is Body, not Input.
	Served *Served
}

// Served is what a client is told of the route of an action: the fields of its JSON body, none when it reads none, and that no document offers a
// control for it (NoControl). AsksRows says the handler asks the rows this action, on this record, as the caller: core asks them the same before
// it calls the handler, and a document offers the control as they answer.
type Served struct {
	Body      []Field
	NoControl bool
	AsksRows  bool
}

// ID is the operationId of the action on r: "approve_order".
func (m Action) ID(r Resource) string { return m.Name + "_" + r.Name }

// Offered says whether a record in this state can take the action: its value of Field is one of From (any, when Any, and every
// record for an action with no Field).
func (m Action) Offered(rec map[string]any) bool {
	v, _ := rec[m.Field].(string)
	return m.Field == "" || m.Any || slices.Contains(m.From, v)
}

// Makes says whether a record that holds old in the field and ends with new is this action's edge.
func (m Action) Makes(old, new any) bool {
	o, _ := old.(string)
	n, ok := new.(string)
	if !ok || n == o {
		return false
	}
	if m.Any {
		return true
	}
	return n == m.To && slices.Contains(m.From, o)
}

// Derive is the action a write of old to new is, for the rule and the outbox: the first declared edge the final record makes (an action with
// a To before one with Any, as a PATCH of the same body would), "" when it makes none. want is the action a route names. It decides nothing about
// the name; it is a check only: a route whose action has a Field needs the final record, after the Hook, to make that action's edge (a Hook
// that turns it into another action, or into none, is refused, so the action's Input never opens under another action's row).
// An action with no Field is never derived: a route that names one is that action, and makes no other with it. A want r does not declare is
// none. The error is the fault of a write that makes the actions of two fields, or that the route's action does not allow; the engine holds it
// until the rule has answered.
// Law: Actions.engine_legal
func (r Resource) Derive(old, new map[string]any, want string) (string, error) {
	var made []Action
	for _, m := range r.Actions {
		if m.Makes(old[m.Field], new[m.Field]) {
			made = append(made, m)
		}
	}
	var fields []string
	for _, m := range made {
		if !slices.Contains(fields, m.Field) {
			fields = append(fields, m.Field)
		}
	}
	var err error
	w, named := r.ActionByName(want)
	switch {
	case len(fields) > 1:
		err = fmt.Errorf("the write makes actions of %s together: one action at a time", strings.Join(fields, " and "))
	case named && w.Field == "" && len(made) > 0:
		err = fmt.Errorf("the write makes %s with %s: one action at a time", made[0].Name, want)
	case named && w.Field != "" && !slices.ContainsFunc(made, func(m Action) bool { return m.Name == want }):
		err = fmt.Errorf("the record cannot %s from where it is to what the body says", want)
	}
	if named && w.Field == "" {
		return want, err
	}
	if i := slices.IndexFunc(made, func(m Action) bool { return !m.Any }); i >= 0 {
		return made[i].Name, err
	}
	if len(made) > 0 {
		return made[0].Name, err
	}
	return "", err
}

// Derivable are the names that [Resource.Derive] may give a write that a route calls want and that ends with these values of the fields it sets, whatever is stored: "" is none.
// The first is want. A route whose action ends in a value of its own is that action wherever it starts from the record, and no other, for no two actions share a field, a
// start and an end; from any other state the write is refused as no step. An action with Any is the step that another has declared between the same two values, or none
// where the value stays.
// Law: Actions.engine_legal
func (r Resource) Derivable(want string, ends map[string]any) []string {
	names := []string{want}
	if w, named := r.ActionByName(want); want != "" && (!named || !w.Any) { // (one that is not declared is core's own, which ends in no value)
		return names
	}
	for _, m := range r.Actions {
		if v, set := ends[m.Field].(string); set && m.Name != want && (m.Any || m.To == v) {
			names = append(names, m.Name)
		}
	}
	if want != "" {
		names = append(names, "")
	}
	return names
}

// StrictFault says where, and why, a write of old to rec (old nil for a create) breaks a Strict field. A create holds every Strict field
// at its start, the Default or none for an Optional field with none, compared by SameValue over the field's type. A later write changes a
// field an action sets only by a legal step: the value kept, an edge of a declared action, or, from a value that is no longer in Values,
// the Default. closed names the fields (nil: none) whose stale step to the Default is refused too: those whose Default is the To of an
// action the writer does not own. Any other Strict field (StrictIn) is the engine's checkImmutable's after a create, which the engine asks
// after the rule. field is "" when the write is fine.
// Law: Actions.strict_any_born
func (r Resource) StrictFault(old, rec map[string]any, closed []string) (field, why string) {
	for _, f := range r.Fields {
		switch {
		case !f.Strict:
		case old == nil:
			if d := DefaultValue(f); !SameValue(f, rec[f.Name], d) {
				switch {
				case d == nil && r.StrictIn(f):
					return f.Name, "a new record leaves it empty: only an action whose Input holds it sets it"
				case d == nil:
					return f.Name, "a new record leaves it empty: only its actions set it"
				}
				return f.Name, fmt.Sprintf("a new record starts at %q, the Default, and goes on by the actions", fmt.Sprint(d))
			}
		case r.StrictIn(f):
		default:
			n, _ := rec[f.Name].(string) // an action's field is an Enum
			o, _ := old[f.Name].(string)
			d, _ := DefaultValue(f).(string)
			switch {
			case SameValue(f, old[f.Name], rec[f.Name]), n == d && !slices.Contains(f.Enum, o) && !slices.Contains(closed, f.Name):
			case slices.ContainsFunc(r.Actions, func(m Action) bool { return m.Field == f.Name && m.Makes(o, n) }):
			default:
				return f.Name, fmt.Sprintf("%q cannot become %q: no action of %s leads there", o, n, f.Name)
			}
		}
	}
	return "", ""
}

// StrictIn says f is Strict and no action Sets it: it changes only by the action a route names whose Input holds it (checkImmutable walks
// it with the Immutable fields), never by a derived one's, and StrictFault's edges and stale step are not its.
// Law: Actions.strict_in_step
func (r Resource) StrictIn(f Field) bool {
	return f.Strict && !slices.ContainsFunc(r.Actions, func(m Action) bool { return m.Field == f.Name })
}

// Edits are the fields a write of old to rec changes besides the action m it is (Action{} for none): the one changed set the engine (an
// action's plain ask) and a row that lists fields both read. It leaves out m's field and Input (the
// action's own, asked as the action), a HookSet field (no body writes one: its change is the Hook's), the system fields and the writers.
// A changed key r does not declare is kept: no row lists it, so a row that lists fields refuses it (closed). A field named holds (the
// caller's mask hides it: Named) changed by provenance alone, never by its values. Sorted.
// Law: HookSetEdit.p10_reads
func (r Resource) Edits(m Action, old, rec map[string]any, named map[string]bool) []string {
	var out []string
	own := func(name string) bool { return name == m.Field || slices.Contains(m.Input, name) }
	// Law: MaskWrite.declassify_any_order
	changed := func(f Field) bool {
		if n, hidden := named[f.Name]; hidden {
			return n
		}
		return !sameAsked(f, old[f.Name], rec[f.Name])
	}
	for _, f := range r.Fields {
		if !f.HookSet && !own(f.Name) && changed(f) {
			out = append(out, f.Name)
		}
	}
	for _, side := range []map[string]any{old, rec} {
		for k := range side {
			if _, declared := r.Field(k); !declared && !own(k) && !IsSystem(k) && !slices.Contains(out, k) && !reflect.DeepEqual(old[k], rec[k]) {
				out = append(out, k)
			}
		}
	}
	slices.Sort(out)
	return out
}

// sameAsked is SameValue for the records a rule may be asked of unchecked (z0.Allowed, a table's tests): a value the Check of f's type
// refuses is no value of f, so it is the same as itself alone and the field reads as changed (closed). A plain false, as the decision layer
// reads a fact of the wrong type (decision.CredentialOf: a claim of another Go type is NULL, no error). Only an ordered type's Compare reads
// the Go type, so only it is checked.
func sameAsked(f Field, a, b any) bool {
	if t := Types[f.Type]; t.Compare != nil && a != nil && b != nil && (!t.Check(a) || !t.Check(b)) {
		return reflect.DeepEqual(a, b)
	}
	return SameValue(f, a, b)
}

// SameValue says a and b, both of the type of f and checked, are one value: by the order of the type when it has one (so Int -0 is 0),
// else as they are. None is the same as none and nothing else.
func SameValue(f Field, a, b any) bool {
	if c := Types[f.Type].Compare; c != nil && a != nil && b != nil {
		return c(a, b) == 0
	}
	return reflect.DeepEqual(a, b)
}

// ActionOwner is the owner of the action (or write operation) name in r.Only: its own entry, else the {r, patch} entry, which takes every
// action of the resource. ok is false when no handler and not core claims it. The one definition the engine, the assembly's check and
// the OpenAPI document read.
func (r Resource) ActionOwner(name string) (owner string, ok bool) {
	if owner, ok = r.Only[name]; !ok {
		owner, ok = r.Only[string(OpPatch)]
	}
	return owner, ok
}

// ActionByName is the action of that name, if r declares one.
func (r Resource) ActionByName(name string) (Action, bool) {
	i := slices.IndexFunc(r.Actions, func(m Action) bool { return m.Name == name })
	if i < 0 {
		return Action{}, false
	}
	return r.Actions[i], true
}

// fileWords are the last words of the paths of a File field (upload now, download and open for the read of its bytes): no action of a resource with a File field takes one.
var fileWords = []string{"upload", "download", "open"}

// checkActions is the faults of the actions of r: a name that is
// reserved or repeated, a field that is no Enum, a value outside the Enum, a self-loop, two actions with one (field, from, to), two with Any of one field, and an Input that is
// no field, Given (Generated, HookSet, a Digest or a hint), or another action's field. An action with no Field (no Enum) has none of the Enum checks; an Immutable Input is legal: the
// action the route names is the one write that changes it. A Strict field an action sets needs a Default and is not Optional; any other
// needs an action whose Input holds it.
func (r Resource) checkActions() (ps []*Problem) {
	for _, f := range r.Fields {
		switch in := slices.ContainsFunc(r.Actions, func(m Action) bool { return slices.Contains(m.Input, f.Name) }); {
		case !f.Strict:
		case !r.StrictIn(f) && f.Default == nil:
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is Strict and an action sets it: it needs a Default, the state a record starts in", r.Name, f.Name))
		case !r.StrictIn(f) && f.Optional:
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is Strict and an action sets it: it cannot be Optional, it always has a state", r.Name, f.Name))
		case r.StrictIn(f) && !in:
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is Strict but no action changes it: no action sets it or holds it in its Input, so nothing could ever leave where it starts", r.Name, f.Name))
		}
	}
	seen := map[string]bool{}
	edges := map[string]bool{}
	anys := map[string]bool{}
	for _, m := range r.Actions {
		fault := func(format string, args ...any) {
			ps = append(ps, bad(r.Name, m.Field, "resource %q: action %q: "+format, append([]any{r.Name, m.Name}, args...)...))
		}
		switch {
		case !ident.MatchString(m.Name):
			fault("the name must match %s", ident)
		case slices.Contains(ReservedActions, m.Name):
			fault("the name is one of the operations every resource has (%s)", strings.Join(ReservedActions, " "))
		case len(r.FileFields()) > 0 && slices.Contains(fileWords, m.Name):
			fault("the name is kept for the paths of a File field (%s)", strings.Join(fileWords, " "))
		case seen[m.Name]:
			fault("the name is used by another action of the resource")
		}
		seen[m.Name] = true
		for _, name := range m.Input {
			switch g, ok := r.Field(name); {
			case !ok:
				fault("Input %q is no field of the resource", name)
			case name == m.Field:
				fault("Input %q is the field the action changes", name)
			case g.Given():
				fault("Input %q cannot be written: the database, the module or z0 gives it", name)
			case slices.ContainsFunc(r.Actions, func(o Action) bool { return o.Field == name }):
				fault("Input %q is the field of another action", name)
			}
		}
		_, digest := r.DigestField()
		if m.Field == "" { // an action with no Enum: a named command that writes its Input alone
			if digest && m.Name == ActionActivate {
				fault("the activate action of a key must say the field it sets: Sets(field, to)")
			}
			continue
		}
		f, ok := r.Field(m.Field)
		if !ok || f.Type != String || len(f.Enum) == 0 {
			fault("%q is no Enum field", m.Field)
			continue
		}
		if f.Immutable || f.Given() {
			fault("%q is Immutable, Generated, HookSet, a Digest or a hint: no body changes it after the create", m.Field)
			continue
		}
		if digest && m.Name == ActionActivate {
			def, _ := DefaultValue(f).(string)
			switch {
			case !f.Strict:
				fault("%q must be Strict: the activate action makes the value of the key, and a PATCH could otherwise make the key active with none", m.Field)
			case m.Any:
				fault("the activate action of a key must name its To (Sets(field, to)): an action with no To has no value to end at, and no body could name one")
			case !slices.Contains(m.From, def):
				fault("From must hold the Default %q of %s (a record starts there, so the Default cannot be its To)", def, m.Field)
			}
		}
		in := func(v string) bool { return slices.Contains(f.Enum, v) }
		if m.Any {
			if anys[m.Field] {
				fault("%q has another action with no To: a PATCH could only ever derive the first", m.Field)
			}
			anys[m.Field] = true
		} else {
			if !in(m.To) {
				fault("To %q is not a value of the Enum of %s", m.To, m.Field)
			}
			if len(m.From) == 0 {
				fault("an action with a To needs From(...): the states it leaves (an action with no To leaves any)")
			}
			for _, v := range m.From {
				switch {
				case !in(v):
					fault("From %q is not a value of the Enum of %s", v, m.Field)
				case v == m.To:
					fault("From and To are both %q: an action that goes nowhere", v)
				default:
					key := m.Field + "\x00" + v + "\x00" + m.To
					if edges[key] {
						fault("%s to %s of %s is also the edge of another action", v, m.To, m.Field)
					}
					edges[key] = true
				}
			}
		}
	}
	return ps
}

// OperationIDProblems finds the row of a Catalogue whose operationId is another operation's: one a row of an earlier resource has, "batch"
// or "entry" (resource "order_line" with the action "x" and resource "order" with the action "line_x" make one id), and the id of each
// entry of extra (an id a module declares for a route, with the words that name its owner) that a row has. A route's id twice is the
// module's to refuse: a map holds an id once.
func OperationIDProblems(rs []Resource, extra map[string]string) (ps []*Problem) {
	taken := map[string]bool{"batch": true, "entry": true}
	for _, r := range rs {
		if r.Unstored { // no route and no id
			continue
		}
		for _, o := range Catalogue(r) {
			switch {
			case !taken[o.ID]:
			case o.Action != nil:
				ps = append(ps, bad(r.Name, o.Action.Field, "resource %q: action %q: the operationId %q is another operation's", r.Name, o.Action.Name, o.ID))
			default:
				ps = append(ps, bad(r.Name, "", "resource %q: the operationId %q is another operation's", r.Name, o.ID))
			}
			taken[o.ID] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(extra)) {
		if taken[id] {
			ps = append(ps, bad("", "", "%s: the operationId %q is another operation's", extra[id], id))
		}
	}
	return ps
}
