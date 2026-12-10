// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The mark of an activate makes the rule and the Hook see Request.Move activate on one write. Three guards keep it on that write: it names
// the resource and the record, the queue of a Hook's writes clears it, and a question clears it. Each guard has its own test, because a
// write made inside an activate reaches the other two guards first.

var markedKey = model.Resource{Name: "key", Fields: []model.Field{{Name: "token", Type: model.String, Digest: true}}}

func marked(ctx context.Context) context.Context {
	return withAction(ctx, markedKey, "a", model.ActivateMove)
}

// The one mark is the activate only on a Digest resource: a declared action named activate of another resource is a plain named action.
func TestTheMarkIsAnActivateOnADigestResourceOnly(t *testing.T) {
	plain := model.Resource{Name: "key"}
	if activating(marked(t.Context()), plain, model.Record{"id": "a"}) || named(marked(t.Context()), plain, model.Record{"id": "a"}) != model.ActivateMove {
		t.Error("the mark of an action named activate on a resource with no Digest field is the Digest activate, or no mark")
	}
}

// The mark names a resource and a record: another record of the same resource, and a record of another resource with the same id, are not
// the activate.
func TestTheMarkOfAnActivateNamesOneRecordOfOneResource(t *testing.T) {
	ctx := marked(t.Context())
	for name, tc := range map[string]struct {
		r    model.Resource
		id   string
		want bool
	}{
		"the record":                 {markedKey, "a", true},
		"another record":             {markedKey, "b", false},
		"another resource, same id":  {model.Resource{Name: "note"}, "a", false},
		"a record with no id at all": {markedKey, "", false},
	} {
		if got := activating(ctx, tc.r, model.Record{"id": tc.id}); got != tc.want {
			t.Errorf("%s: activating %v, want %v", name, got, tc.want)
		}
	}
	if activating(t.Context(), markedKey, model.Record{"id": "a"}) {
		t.Error("a context with no mark is an activate")
	}
}

// The writes a Hook asks for run with no mark, even on the very record the mark names (the value of the context the queue passes on).
func TestTheQueueOfAHooksWritesClearsTheMark(t *testing.T) {
	ctx := begin(marked(t.Context()), model.Stamp{})
	var inside = true
	q, _ := ctx.Value(queueKey{}).(*queue)
	q.runs = append(q.runs, func(ctx context.Context, _ model.Tx) error {
		inside = activating(ctx, markedKey, model.Record{"id": "a"})
		return nil
	})
	if ran, err := runQueue(ctx, nil, markedKey, model.OpPatch, model.Record{"id": "a"}, model.Record{"id": "a"}); err != nil || !ran {
		t.Fatalf("runQueue: ran %v err %v", ran, err)
	}
	if inside {
		t.Error("a write the Hook of an activate asked for ran with the mark of the activate")
	}
}

// The writes a Hook asks for below a step are judged: the queue clears the mark of the step, which a create, an update, a delete and a
// restore below it would otherwise inherit (only a Writer.Patch sets the mark itself, and clears it).
func TestAWriteBelowAStepIsJudged(t *testing.T) {
	ctx := begin(model.WithStep(t.Context(), true), model.Stamp{})
	if !model.IsStep(model.MarkStep(ctx, model.Request{Outer: &model.Request{}})) {
		t.Fatal("the context of a step carries no mark")
	}
	var step = true
	q, _ := ctx.Value(queueKey{}).(*queue)
	q.runs = append(q.runs, func(ctx context.Context, _ model.Tx) error {
		step = model.IsStep(model.MarkStep(ctx, model.Request{Outer: &model.Request{}}))
		return nil
	})
	if ran, err := runQueue(ctx, nil, markedKey, model.OpPatch, model.Record{"id": "a"}, model.Record{"id": "a"}); err != nil || !ran {
		t.Fatalf("runQueue: ran %v err %v", ran, err)
	}
	if step {
		t.Error("a write below a step ran with the mark of the step")
	}
}

// A question (z0.Allowed, a read of the rule) is the question of its principal alone: it carries no mark, even for the record the mark names.
func TestAQuestionCarriesNoActivateMark(t *testing.T) {
	if activating(withoutChain(marked(t.Context())), markedKey, model.Record{"id": "a"}) {
		t.Error("a question asked inside an activate is judged as the activate")
	}
}
