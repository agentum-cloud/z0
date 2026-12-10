// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"slices"
	"strings"
)

// CodeMoveRefused is the field code of a write that is not a legal step of the moves a resource declares (the 400 invalid_record).
const CodeMoveRefused = "action_refused"

// ReservedMoves are the names a move may not take: every Op (a Rule names a move and an action by one string,
// so a move called "list" would be granted by the grant of the list), "read" (the scope "<plural>:read" is the read every
// scope implies, not a move's), the route words "search" and "batch", and the names "mcp" and "healthz" that a resource may not be called either.
var ReservedMoves = append(func() (out []string) {
	for _, a := range Ops {
		out = append(out, string(a))
	}
	return out
}(), "read", "search", "batch", "mcp", "healthz")

// Move is a named step of an Enum field: the write that sets Field to To on a record whose value is one of From (any value but To
// when Any, which takes To from the body). Input names the fields the same write may set with it. HighImpact is the flag a move
// that pays, deletes or sends outside carries, for the code that activates and approves (the catalogue's hi).
type Move struct {
	Name, Field, To string
	From            []string
	Any             bool
	Input           []string
	HighImpact      bool
	Comment         string // what the move does, in words, for people and agents: 1 to MaxComment characters, "" for none
}

// ID is the operationId of the move on r: "approve_order".
func (m Move) ID(r Resource) string { return m.Name + "_" + r.Name }

// Offered says whether a record in this state can take the move: its value of Field is one of From (any, for MoveAny, and every
// record for a move with no Field).
func (m Move) Offered(rec map[string]any) bool {
	v, _ := rec[m.Field].(string)
	return m.Field == "" || m.Any || slices.Contains(m.From, v)
}

// Makes says whether a record that holds old in the field and ends with new is this move's edge.
func (m Move) Makes(old, new any) bool {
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

// Derive is the move a write of old to new is, for the rule and the outbox: the first declared edge the final record makes (a MoveTo
// before a MoveAny, as a PATCH of the same body would), "" when it makes none. want is the move a route names. It decides nothing about
// the name; it is a check only: a route whose move has a Field needs the final record, after the Hook, to make that move's edge (a Hook
// that turns it into another move, or into none, is refused, so the move's Input never opens under another move's row).
// A move with no Field is never derived: a route that names one is that move, and makes no other with it. A want r does not declare is
// none. The error is the fault of a write that makes the moves of two fields, or that the route's move does not allow; the engine holds it
// until the rule has answered.
func (r Resource) Derive(old, new map[string]any, want string) (string, error) {
	var made []Move
	for _, m := range r.Moves {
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
	w, named := r.MoveByName(want)
	switch {
	case len(fields) > 1:
		err = fmt.Errorf("the write makes actions of %s together: one action at a time", strings.Join(fields, " and "))
	case named && w.Field == "" && len(made) > 0:
		err = fmt.Errorf("the write makes %s with %s: one action at a time", made[0].Name, want)
	case named && w.Field != "" && !slices.ContainsFunc(made, func(m Move) bool { return m.Name == want }):
		err = fmt.Errorf("the record cannot %s from where it is to what the body says", want)
	}
	if named && w.Field == "" {
		return want, err
	}
	if i := slices.IndexFunc(made, func(m Move) bool { return !m.Any }); i >= 0 {
		return made[i].Name, err
	}
	if len(made) > 0 {
		return made[0].Name, err
	}
	return "", err
}

// StrictFault says where, and why, a write of old to rec (old nil for a create) breaks a Strict field: it must start at the Default,
// and then change only by a legal step: the value kept, an edge of a declared move, or, from a value that is no longer in Values, the
// Default. closed names the fields (nil: none) whose stale step to the Default is refused too: those whose Default is the To of an
// action the writer does not own (Lean OnlyEffect strictOk, the st parameter). field is "" when the write is fine.
func (r Resource) StrictFault(old, rec map[string]any, closed func(field string) bool) (field, why string) {
	for _, f := range r.Fields {
		if !f.Strict {
			continue
		}
		n, _ := rec[f.Name].(string)
		d, _ := DefaultValue(f).(string)
		if old == nil {
			if n != d {
				return f.Name, fmt.Sprintf("a new record starts at %q, the Default, and goes on by the actions", d)
			}
			continue
		}
		o, _ := old[f.Name].(string)
		switch {
		case n == o, n == d && !slices.Contains(f.Enum, o) && (closed == nil || !closed(f.Name)):
		case slices.ContainsFunc(r.Moves, func(m Move) bool { return m.Field == f.Name && m.Makes(o, n) }):
		default:
			return f.Name, fmt.Sprintf("%q cannot become %q: no action of %s leads there", o, n, f.Name)
		}
	}
	return "", ""
}

// MoveByName is the move of that name, if r declares one.
func (r Resource) MoveByName(name string) (Move, bool) {
	i := slices.IndexFunc(r.Moves, func(m Move) bool { return m.Name == name })
	if i < 0 {
		return Move{}, false
	}
	return r.Moves[i], true
}

// fileWords are the last words of the paths of a File field (upload now, download and open for the read of its bytes): no move of a resource with a File field takes one.
var fileWords = []string{"upload", "download", "open"}

// checkMoves is the faults of the moves of r: a name that is
// reserved or repeated, a field that is no Enum, a value outside the Enum, a self-loop, two moves with one (field, from, to), two MoveAny of one field, and an Input that is
// no field, Given (Generated, HookSet, a Digest or a hint), or another move's field. A move with no Field (no Enum) has none of the Enum checks; an Immutable Input is legal: the
// move the route names is the one write that changes it.
func (r Resource) checkMoves() (ps []*Problem) {
	for _, f := range r.Fields {
		if f.Strict && !slices.ContainsFunc(r.Moves, func(m Move) bool { return m.Field == f.Name }) {
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is Strict but no action changes it: nothing could ever leave the Default", r.Name, f.Name))
		}
	}
	seen := map[string]bool{}
	edges := map[string]bool{}
	anys := map[string]bool{}
	for _, m := range r.Moves {
		fault := func(format string, args ...any) {
			ps = append(ps, bad(r.Name, m.Field, "resource %q: action %q: "+format, append([]any{r.Name, m.Name}, args...)...))
		}
		switch {
		case !ident.MatchString(m.Name):
			fault("the name must match %s", ident)
		case slices.Contains(ReservedMoves, m.Name):
			fault("the name is one of the operations every resource has (%s)", strings.Join(ReservedMoves, " "))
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
			case slices.ContainsFunc(r.Moves, func(o Move) bool { return o.Field == name }):
				fault("Input %q is the field of another action", name)
			}
		}
		_, digest := r.DigestField()
		if m.Field == "" { // an action with no Enum: a named command that writes its Input alone
			if digest && m.Name == ActivateMove {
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
		if digest && m.Name == ActivateMove {
			def, _ := DefaultValue(f).(string)
			switch {
			case !f.Strict:
				fault("%q must be Strict: the activate action makes the value of the key, and a PATCH could otherwise make the key active with none", m.Field)
			case m.Any:
				fault("the activate action of a key must name its To (Sets(field, to)): an action with no To has no value to end at, and no body could name one")
			case !slices.Contains(m.From, def):
				fault("From must hold the Default %q of %s (a record starts there, so the Default cannot be its To)", def, m.Field)
			case slices.ContainsFunc(r.Moves, func(o Move) bool { return o.Name != m.Name && o.Field == m.Field && (o.Any || o.To == m.To) }):
				fault("another action of %s leads to %q: only the activate may, for it makes the value of the key", m.Field, m.To)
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

// moveIDProblems finds the move whose operationId is another operation's: the six every resource has, "batch", "entry", or another
// move's (resource "order_line" with the move "x" and resource "order" with the move "line_x" make one id).
func moveIDProblems(rs []Resource) (ps []*Problem) {
	taken := map[string]bool{"batch": true, "entry": true}
	for _, r := range rs {
		for _, p := range []string{"create_", "get_", "update_", "patch_", "delete_", "restore_"} {
			taken[p+r.Name] = true
		}
		taken["list_"+r.Plural] = true
	}
	for _, r := range rs {
		for _, m := range r.Moves {
			if taken[m.ID(r)] {
				ps = append(ps, bad(r.Name, m.Field, "resource %q: action %q: the operationId %q is another operation's", r.Name, m.Name, m.ID(r)))
			}
			taken[m.ID(r)] = true
		}
	}
	return ps
}
