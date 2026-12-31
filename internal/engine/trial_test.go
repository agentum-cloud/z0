// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// oneTx has one record, and it is found by any id.
type oneTx struct {
	model.Tx
	rec model.Record
}

func (o oneTx) Get(string, string) (model.Record, bool, error) { return o.rec, true, nil }

// A trial is judged as the write is, by the rule that it is given: a get that this rule refuses shows nothing and is no error; what an update keeps is not among what it
// sets; and a step that the state does not take is asked for by its name.
func TestATrialAsksTheRuleThatItIsGiven(t *testing.T) {
	t.Parallel()
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String}, {Name: "pin", Type: model.String, Secret: true}, {Name: "made", Type: model.String, HookSet: true},
		{Name: "scan", Type: model.File}, {Name: "state", Type: model.String, Enum: []string{"open", "done"}}},
		Actions: []model.Action{{Name: "finish", Field: "state", From: []string{"open"}, To: "done"}}}
	rule := model.Resource{Name: "rule", Plural: "rules", Judge: func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }}
	peers := map[string]model.Resource{}
	for _, r := range model.Link([]model.Resource{note, rule}) {
		peers[r.Name] = r
	}
	stored := model.Record{"id": "n1", "text": "a", "pin": "1", "made": "m", "state": "done", "version": int64(1)}
	var sets []string
	try := func(op model.Op, action string, body model.Record, judge model.JudgeFunc) (out model.Tried, err error) {
		q := model.ReadOp{Name: "weigh", Run: func(_ context.Context, _ model.Reader, _ model.Request, ask model.Asks, _, _ model.Record) (model.Record, error) {
			out, err = ask.Try("note", model.Trial{Op: op, Action: action, New: body, By: model.Actor{ID: "bob"}, Judge: judge,
				Reads:  func(_, s []string) error { sets = s; return nil },
				Record: func() (model.Record, error) { return stored, nil }})
			return nil, err
		}}
		_, _, _ = engine.OpRead(model.WithActor(t.Context(), model.Actor{ID: "ana"}), oneTx{rec: model.Record{"id": "r1", "version": int64(1)}}, peers["rule"], q, "r1", nil)
		return out, err
	}
	noGet := func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if req.Op == model.OpGet {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	if out, err := try(model.OpGet, "", nil, noGet); err != nil || out.Refusal == nil || out.Shown {
		t.Errorf("a get that is refused: %+v %v", out, err)
	}
	if _, err := try(model.OpUpdate, "", model.Record{"text": "b"}, noGet); err != nil || !slices.Equal(sets, []string{"text"}) {
		t.Errorf("an update sets %v, %v: want the text alone, and not the secret that is not sent, what the Hook made or the state that the subject is not shown", sets, err)
	}
	if out, err := try(model.OpCreate, "", model.Record{"text": "b", "state": "open"}, noGet); err != nil || out.Refusal != nil {
		t.Errorf("a create without the secret and the file: %+v %v", out, err)
	}
	var asked []string
	out, err := try(model.OpPatch, "finish", model.Record{}, func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if req.Op == model.OpPatch {
			asked = append(asked, req.Action)
		}
		return model.Allow(), nil
	})
	if err != nil || !out.Stuck || !slices.Contains(asked, "finish") || slices.Contains(asked, "") {
		t.Errorf("a step from another state: %+v %v, asked as %q", out, err, asked)
	}
}

// A read-only operation that the rule refuses is not found, beside the refusal.
func TestAReadThatIsRefusedFindsNothing(t *testing.T) {
	t.Parallel()
	rule := model.Resource{Name: "rule", Plural: "rules", Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if req.Action == "weigh" {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}}
	r := model.Link([]model.Resource{rule})[0]
	q := model.ReadOp{Name: "weigh", Run: func(context.Context, model.Reader, model.Request, model.Asks, model.Record, model.Record) (model.Record, error) {
		return nil, errors.New("it was run")
	}}
	_, found, err := engine.OpRead(model.WithActor(t.Context(), model.Actor{ID: "ana"}), oneTx{rec: model.Record{"id": "r1", "version": int64(1)}}, r, q, "r1", nil)
	if found || !errors.Is(err, model.ErrForbidden) {
		t.Errorf("found %v, %v: want a refusal", found, err)
	}
}
