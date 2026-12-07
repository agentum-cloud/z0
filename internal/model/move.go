// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"slices"
	"strings"
)

// CodeMoveRefused is the field code of a write that is not a legal step of the moves a resource declares (the 400 invalid_record).
const CodeMoveRefused = "move_refused"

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

// Offered says whether a record in this state can take the move: its value of Field is one of From (any, for MoveAny).
func (m Move) Offered(rec map[string]any) bool {
	v, _ := rec[m.Field].(string)
	return m.Any || slices.Contains(m.From, v)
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
// the name; it is a check only: a MoveTo route needs the record to be in its From, a MoveAny route needs the write to change the field.
// The error is the fault of a write that makes the moves of two fields, or that the route's move does not allow; the engine holds it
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
	switch w, _ := r.MoveByName(want); {
	case len(fields) > 1:
		err = fmt.Errorf("the write makes moves of %s together: one move at a time", strings.Join(fields, " and "))
	case want != "" && w.Any && !slices.ContainsFunc(made, func(m Move) bool { return m.Name == want }),
		want != "" && !w.Any && !w.Offered(old):
		err = fmt.Errorf("the record cannot %s from where it is to what the body says", want)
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
// Default. field is "" when the write is fine.
func (r Resource) StrictFault(old, rec map[string]any) (field, why string) {
	for _, f := range r.Fields {
		if !f.Strict {
			continue
		}
		n, _ := rec[f.Name].(string)
		d, _ := DefaultValue(f).(string)
		if old == nil {
			if n != d && !r.activeAtCreate(f, rec) {
				return f.Name, fmt.Sprintf("a new record starts at %q, the Default, and goes on by the moves", d)
			}
			continue
		}
		o, _ := old[f.Name].(string)
		switch {
		case n == o, n == d && !slices.Contains(f.Enum, o):
		case slices.ContainsFunc(r.Moves, func(m Move) bool { return m.Field == f.Name && m.Makes(o, n) }):
		default:
			return f.Name, fmt.Sprintf("%q cannot become %q: no move of %s leads there", o, n, f.Name)
		}
	}
	return "", ""
}

// activeAtCreate says a create of a Digest resource that already holds its digest may end at the To of the move activate: the create of a
// person does the activate in the same write. Without a digest (an agent's create) the Default is the only start.
func (r Resource) activeAtCreate(f Field, rec map[string]any) bool {
	m, ok := r.MoveByName(ActivateMove)
	d, digest := r.DigestField()
	return ok && digest && m.Field == f.Name && rec[d.Name] != nil && rec[f.Name] == m.To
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

// checkMoves is the faults of the actions of r (a name that is reserved, repeated or a move's) and of its moves: a name that is
// reserved or repeated, a field that is no Enum, a value outside the Enum, a self-loop, two moves with one (field, from, to), two MoveAny of one field, and an Input that is not a mutable field of the record.
func (r Resource) checkMoves() (ps []*Problem) {
	for _, f := range r.Fields {
		if f.Strict && !slices.ContainsFunc(r.Moves, func(m Move) bool { return m.Field == f.Name }) {
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is Strict but no move changes it: nothing could ever leave the Default", r.Name, f.Name))
		}
	}
	seen := map[string]bool{}
	edges := map[string]bool{}
	anys := map[string]bool{}
	for _, m := range r.Moves {
		fault := func(format string, args ...any) {
			ps = append(ps, bad(r.Name, m.Field, "resource %q: move %q: "+format, append([]any{r.Name, m.Name}, args...)...))
		}
		switch {
		case !ident.MatchString(m.Name):
			fault("the name must match %s", ident)
		case slices.Contains(ReservedMoves, m.Name):
			fault("the name is one of the operations every resource has (%s)", strings.Join(ReservedMoves, " "))
		case len(r.FileFields()) > 0 && slices.Contains(fileWords, m.Name):
			fault("the name is kept for the paths of a File field (%s)", strings.Join(fileWords, " "))
		case seen[m.Name]:
			fault("the name is used by another move of the resource")
		}
		seen[m.Name] = true
		f, ok := r.Field(m.Field)
		if !ok || f.Type != String || len(f.Enum) == 0 {
			fault("%q is no Enum field", m.Field)
			continue
		}
		if f.Immutable || f.Generated {
			fault("%q is Immutable or Generated: no write changes it after the create", m.Field)
			continue
		}
		if _, digest := r.DigestField(); digest && m.Name == ActivateMove {
			def, _ := DefaultValue(f).(string)
			switch {
			case !f.Strict:
				fault("%q must be Strict: the activate move makes the value of the key, and a PATCH could otherwise make the key active with none", m.Field)
			case m.Any:
				fault("the activate move of a key must be a MoveTo: a MoveAny has no value to end at, and no body could name one")
			case !slices.Contains(m.From, def):
				fault("From must hold the Default %q of %s (a record starts there, so the Default cannot be its To)", def, m.Field)
			case slices.ContainsFunc(r.Moves, func(o Move) bool { return o.Name != m.Name && o.Field == m.Field && (o.Any || o.To == m.To) }):
				fault("another move of %s leads to %q: only the activate may, for it makes the value of the key", m.Field, m.To)
			}
		}
		in := func(v string) bool { return slices.Contains(f.Enum, v) }
		if m.Any {
			if anys[m.Field] {
				fault("%q has another MoveAny: a PATCH could only ever derive the first", m.Field)
			}
			anys[m.Field] = true
		} else {
			if !in(m.To) {
				fault("To %q is not a value of the Enum of %s", m.To, m.Field)
			}
			if len(m.From) == 0 {
				fault("a MoveTo needs From(...): the states it leaves (MoveAny leaves any)")
			}
			for _, v := range m.From {
				switch {
				case !in(v):
					fault("From %q is not a value of the Enum of %s", v, m.Field)
				case v == m.To:
					fault("From and To are both %q: a move that goes nowhere", v)
				default:
					key := m.Field + "\x00" + v + "\x00" + m.To
					if edges[key] {
						fault("%s to %s of %s is also the edge of another move", v, m.To, m.Field)
					}
					edges[key] = true
				}
			}
		}
		for _, name := range m.Input {
			switch g, ok := r.Field(name); {
			case !ok:
				fault("Input %q is no field of the resource", name)
			case name == m.Field:
				fault("Input %q is the field the move changes", name)
			case g.Immutable || g.Generated:
				fault("Input %q cannot be written after the record is created", name)
			case slices.ContainsFunc(r.Moves, func(o Move) bool { return o.Field == name }):
				fault("Input %q is the field of another move", name)
			}
		}
	}
	for _, a := range r.ScopeActions {
		if !ident.MatchString(a) || slices.Contains(ReservedMoves, a) || seen[a] {
			ps = append(ps, bad(r.Name, "", "resource %q: action %q: the name must match %s and be no operation, move or other action", r.Name, a, ident))
		}
		seen[a] = true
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
				ps = append(ps, bad(r.Name, m.Field, "resource %q: move %q: the operationId %q is another operation's", r.Name, m.Name, m.ID(r)))
			}
			taken[m.ID(r)] = true
		}
	}
	return ps
}
