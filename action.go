// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// Action is a named step of an Enum field of a resource, declared by a method Actions() []z0.Action of its schema. It is a route
// (POST /orders/{id}/approve, with If-Match), a control of the hypermedia document on a record that can take it, an operation of
// /batch and a tool of MCP; and a write that makes the same step by PATCH is the same action to the Rule, the outbox and the Hook's
// successors: [Request.Action] names it. Make one with [Act] and [Action.Sets]. An action with no Sets is a named command on any record:
// it writes its [Action.Input] alone, and no PATCH is ever that action.
//
//	func (Order) Actions() []z0.Action {
//		return []z0.Action{
//			z0.Act("pay").Sets("status", "paid").From("new"),
//			z0.Act("cancel").Sets("status", "cancelled").From("new", "paid").Input("cancel_reason"),
//			z0.Act("reopen").Sets("status"),
//			z0.Act("rebill").Input("billing_ref"),
//		}
//	}
type Action struct {
	m   model.Action
	bad string // what is wrong with the Comment, "" for nothing: reported when the schema is read
}

// Act is the action name; [Action.Sets] says what it changes.
func Act(name string) Action { return Action{m: model.Action{Name: name}} }

// Sets makes the action set the Enum field to the value to, from the values [Action.From] names. With no value the action goes from
// any value to the one the body gives in field: it is declared, named and advertised, and the Rule decides who may make it.
// More than one value is a fault, reported when the schema is read.
func (m Action) Sets(field string, to ...string) Action {
	m.m.Field = field
	switch len(to) {
	case 0:
		m.m.Any = true
	case 1:
		m.m.To = to[0]
	default:
		m.bad = "Sets takes at most one value"
	}
	return m
}

// From names the values of the field a record may be in for the action (one that sets a value needs it; one that sets none has none).
func (m Action) From(values ...string) Action {
	m.m.From = slices.Concat(m.m.From, values)
	return m
}

// Input names the fields the action's body may set with it: a reason is a field, such as cancel_reason. They are fields of the
// record other than the action's own, not Generated, and a field of no other action. An Immutable one is changed by this action's
// route (or [Tx.Action]) alone, never by a PATCH or a PUT.
func (m Action) Input(fields ...string) Action {
	m.m.Input = slices.Concat(m.m.Input, fields)
	return m
}

// HighImpact marks an action that a person is asked about first: it pays, deletes, sends outside or cannot be taken back. It labels the action (the catalogue's Effect: OpenAPI, the controls and
// /batch) and feeds the save warning person_not_direct; no permission reads it: an action that needs a person or a vote says so by a row.
func (m Action) HighImpact() Action { m.m.HighImpact = true; return m }

// served marks an action of core's own that a route of core's serves (outboxOverrides), as the Route of a plugin marks the one it serves (mounted).
func (m Action) served() Action { m.m.Served = &model.Served{}; return m }

// Comment says what the action does, in words, for people and agents. It is the description of its operation in OpenAPI and in the catalogue, and of
// its control in the hypermedia document: with [Action.HighImpact], z0 UI, the explorer and an agent show it to a person before they say yes. So write
// what happens to whom, in their words ("They are signed out everywhere"), and name no field, handler or flow. It is 1 to 500 characters.
func (m Action) Comment(text string) Action {
	if p := commentProblem(text); p != "" {
		m.bad = p
	}
	m.m.Comment = text
	return m
}

// ScopeDescription explains this action's generated scope to the person granting it. Experimental.
// The text is literal. It changes neither the scope nor the operation's Comment.
func (m Action) ScopeDescription(text string) Action {
	if !validScopeDescription(text) {
		m.bad = scopeDescriptionProblem
	}
	m.m.ScopeDescription = text
	return m
}

const scopeDescriptionProblem = "ScopeDescription requires 1 to 500 Unicode characters, with no controls and at least one non-space"

func validScopeDescription(text string) bool {
	return utf8.ValidString(text) && strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= model.MaxComment && strings.IndexFunc(text, unicode.IsControl) < 0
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

// actions are the actions a schema declares, as the engine holds them.
func actions(v any, resource string, w where) (out []model.Action, errs []error) {
	k, ok := v.(interface{ Actions() []Action })
	if !ok {
		return nil, nil // the wrong-signature fault is a row of optionalMethods
	}
	for _, m := range k.Actions() {
		out = append(out, m.m)
		if m.bad != "" {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: action %q: %s", resource, m.m.Name, m.bad)))
		}
	}
	if len(out) == 0 && k.Actions() != nil {
		errs = append(errs, w.at("", fmt.Sprintf("resource %q: Actions() returned no action", resource)))
	}
	return out, errs
}
