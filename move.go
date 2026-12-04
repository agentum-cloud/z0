// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// Move is a named step of an Enum field of a resource, declared by a method Moves() []z0.Move of its schema. It is a route
// (POST /orders/{id}/approve, with If-Match), a control of the hypermedia document on a record that can take it, an operation of
// /batch and a tool of MCP; and a write that makes the same step by PATCH is the same move to the Rule, the outbox and the Hook's
// successors: [Request.Move] names it. Make one with [MoveTo] or [MoveAny].
//
//	func (Order) Moves() []z0.Move {
//		return []z0.Move{
//			z0.MoveTo("pay", "status", "paid").From("new"),
//			z0.MoveTo("cancel", "status", "cancelled").From("new", "paid").Input("cancel_reason"),
//			z0.MoveAny("reopen", "status"),
//		}
//	}
type Move struct {
	m   model.Move
	bad string // what is wrong with the Comment, "" for nothing: reported when the schema is read
}

// Target is the name of the move, its Enum field and the value it leaves there, "" for a [MoveAny], whose body gives it (Experimental).
func (m Move) Target() (name, field, to string) { return m.m.Name, m.m.Field, m.m.To }

// MoveTo is the move name of the Enum field to the value to, from the values [Move.From] names.
func MoveTo(name, field, to string) Move {
	return Move{m: model.Move{Name: name, Field: field, To: to}}
}

// MoveAny is the move name of the Enum field from any value to the one the body gives in field: it is declared, named and
// advertised, and the Rule decides who may make it.
func MoveAny(name, field string) Move {
	return Move{m: model.Move{Name: name, Field: field, Any: true}}
}

// From names the values of the field a record may be in for the move (a MoveTo needs it; a MoveAny has none).
func (m Move) From(values ...string) Move {
	m.m.From = slices.Concat(m.m.From, values)
	return m
}

// Input names the fields the move's body may set with it: a reason is a field, such as cancel_reason. They are mutable fields
// of the record other than the move's own, and a field of no other move.
func (m Move) Input(fields ...string) Move {
	m.m.Input = slices.Concat(m.m.Input, fields)
	return m
}

// HighImpact marks a move that pays, deletes or sends outside; the flag is for the code that activates and approves, which reads it.
func (m Move) HighImpact() Move { m.m.HighImpact = true; return m }

// Comment describes the move in words, for people and agents: it is the description of its operation in OpenAPI and in the catalogue. It is
// 1 to 500 characters.
func (m Move) Comment(text string) Move {
	m.bad = commentProblem(text)
	m.m.Comment = text
	return m
}

// commentProblem says why text is no Comment, "" when it is one.
func commentProblem(text string) string {
	if strings.TrimSpace(text) == "" {
		return "the Comment is empty"
	}
	if n := utf8.RuneCountInString(text); n > model.MaxComment {
		return fmt.Sprintf("the Comment has %d characters, at most %d", n, model.MaxComment)
	}
	return ""
}

// moves are the moves a schema declares, as the engine holds them.
func moves(v any, resource string, w where) (out []model.Move, errs []error) {
	k, ok := v.(interface{ Moves() []Move })
	if !ok {
		return nil, nil // the wrong-signature fault is a row of optionalMethods
	}
	for _, m := range k.Moves() {
		out = append(out, m.m)
		if m.bad != "" {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: move %q: %s", resource, m.m.Name, m.bad)))
		}
	}
	if len(out) == 0 && k.Moves() != nil {
		errs = append(errs, w.at("", fmt.Sprintf("resource %q: Moves() returned no move", resource)))
	}
	return out, errs
}
