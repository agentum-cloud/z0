// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
)

// TestAJudgedGoesToItsOwnRequestOnly (FlowExpect rule 2): the Judged a caller puts on an API request is the first request's to fill: a request
// made below it under its context finds none, and so does one with none put; the Judged of a question is taken out of the context it is asked
// with (a question inside finds none) and emptied, so a run again of its transaction keeps nothing of an earlier one.
func TestAJudgedGoesToItsOwnRequestOnly(t *testing.T) {
	t.Parallel()
	j := new(Judged)
	top := Answering(WithAnswered(t.Context(), j))
	if AnsweredFrom(top) != j {
		t.Fatal("the request its caller put a Judged on has none")
	}
	if below := Answering(top); AnsweredFrom(below) != nil {
		t.Error("a request made below the first one has its Judged")
	}
	if AnsweredFrom(top) != j {
		t.Error("the first request lost its Judged to the one below it")
	}
	if AnsweredFrom(Answering(t.Context())) != nil {
		t.Error("a request with no Judged put has one")
	}

	q := &Judged{Refusal: &Refusal{Resource: "stale"}}
	ctx, got := Asked(WithAsked(t.Context(), q))
	if got != q || q.Refusal != nil {
		t.Errorf("the question's Judged: %v, holding %v", got, q.Refusal)
	}
	if _, inner := Asked(ctx); inner != nil {
		t.Error("a question inside the question has its Judged")
	}
	if _, none := Asked(context.Background()); none != nil {
		t.Error("a question with no Judged put has one")
	}
}
