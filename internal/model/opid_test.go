// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

// TestOperationIDProblems: the operationIds of every row of a Catalogue are one namespace with "batch", "entry" and the ids a module
// declares for its routes: an id that a row has, or that batch or entry has, is another operation's.
func TestOperationIDProblems(t *testing.T) {
	t.Parallel()
	job := Resource{Name: "job", Plural: "jobs", Fields: []Field{{Name: "s", Type: String, Optional: true}}}
	rs := []Resource{job}
	if ps := OperationIDProblems(rs, map[string]string{"seal_job": "the route POST /seal"}); len(ps) != 0 {
		t.Fatalf("a free id is refused: %v", ps)
	}
	for _, id := range []string{"create_job", "list_jobs", "get_job", "batch", "entry"} {
		ps := OperationIDProblems(rs, map[string]string{id: "the route POST /seal"})
		if len(ps) != 1 || !strings.Contains(ps[0].Error(), `the route POST /seal: the operationId "`+id+`" is another operation's`) {
			t.Errorf("the id %q of a route: %v, want one problem that names the route", id, ps)
		}
	}
}

// TestAnActionIDThatAnotherRowHasIsRefused: the id of a move is checked with the rows of the Catalogue, the ids of the other resources
// included (resource "order_line" with the action "x" and resource "line" with the action "x_order" make one id).
func TestAnActionIDThatAnotherRowHasIsRefused(t *testing.T) {
	t.Parallel()
	state := Field{Name: "state", Type: String, Enum: []string{"a", "b"}, Default: "a", Strict: true}
	orderLine := Resource{Name: "order_line", Plural: "order_lines", Fields: []Field{state}, Actions: []Action{{Name: "x", Field: "state", To: "b", From: []string{"a"}}}}
	line := Resource{Name: "line", Plural: "lines", Fields: []Field{state}, Actions: []Action{{Name: "x_order", Field: "state", To: "b", From: []string{"a"}}}}
	ps := OperationIDProblems([]Resource{orderLine, line}, nil)
	if len(ps) != 1 || !strings.Contains(ps[0].Error(), `action "x_order": the operationId "x_order_line" is another operation's`) {
		t.Errorf("two moves of one id: %v", ps)
	}
}
