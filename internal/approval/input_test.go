// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestTheInputOfAPatchOrAnActionNamesFieldsOnly: the engine checks a patch and an action body only after the merge, so the request's Hook
// refuses a member that is no field of the resource at once, at /input/<name>; a body of fields is stored as prepared.
func TestTheInputOfAPatchOrAnActionNamesFieldsOnly(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	for _, kind := range []model.BodyKind{model.BodyPatch, model.BodyAction} {
		op := operation{model.Operation{ID: "x_item", Body: kind}, res}
		var fe model.FieldError
		_, err := catalogue{}.input(context.Background(), op, map[string]any{"input": map[string]any{"nope": "a"}}, nil)
		if !errors.As(err, &fe) || fe.Field != "/input/nope" || fe.Code != model.CodeUnknownField {
			t.Errorf("%v: a member that is no field: %v, want %s at /input/nope", kind, err, model.CodeUnknownField)
		}
		rec := map[string]any{"input": map[string]any{"title": "a"}}
		if _, err := (catalogue{}).input(context.Background(), op, rec, nil); err != nil {
			t.Errorf("%v: a body of fields: %v", kind, err)
		}
		if in, _ := rec["input"].(map[string]any); in["title"] != "a" {
			t.Errorf("%v: the stored input is %v", kind, rec["input"])
		}
	}
}

// oneRow is a Reader of one record, raw.
type oneRow struct{ rec model.Record }

func (o oneRow) Get(_, id string) (map[string]any, bool, error) { return o.rec, o.rec["id"] == id, nil }
func (oneRow) List(string, int, ...model.Cond) ([]map[string]any, error) {
	return nil, errors.New("no list")
}

// TestAReplacesInputHoldsTheDefaultsItWrites (E13 group D, L-2): the input of a replace is the record the write makes, its Defaults in, so a
// defaulted Ref the body leaves out names its target there, and the maker of that Immutable target is an author, as when the body names it.
func TestAReplacesInputHoldsTheDefaultsItWrites(t *testing.T) {
	t.Parallel()
	const made = "22222222-3333-4444-8555-666666666666"
	ver := model.Resource{Name: "ver", Plural: "vers", Immutable: true}
	use := model.Resource{Name: "use", Plural: "uses", Fields: []model.Field{{Name: "note", Type: model.String, Optional: true},
		{Name: "ver_id", Type: model.Ref, Target: "ver", Optional: true, Default: made}}}
	row := model.Record{"id": made, "created_by": "n-carol", "created_via": ""}
	ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: oneRow{row}, Get: func(_ context.Context, _, id string) (map[string]any, bool, error) {
		return row, id == made, nil
	}})
	c := catalogue{res: map[string]model.Resource{ver.Name: ver, use.Name: use}}
	op := operation{model.Operation{ID: "update_use", Body: model.BodyRecord}, use}
	for _, in := range []map[string]any{{"note": "n"}, {"note": "n", "ver_id": made}} {
		rec := map[string]any{"input": in}
		makers, err := c.input(ctx, op, rec, nil)
		if sealed, _ := rec["input"].(map[string]any); err != nil || sealed["ver_id"] != made || len(makers) != 1 || makers[0] != "n-carol" {
			t.Errorf("the input %v: sealed %v, makers %v, %v; want the Default sealed and its maker an author", in, rec["input"], makers, err)
		}
	}
	var fe model.FieldError
	if _, err := c.input(ctx, op, map[string]any{"input": map[string]any{"note": 5}}, nil); !errors.As(err, &fe) || fe.Field != "/input/note" || fe.Code != model.CodeWrongType {
		t.Errorf("an input the replace refuses: %v, want %s at /input/note", err, model.CodeWrongType)
	}
}

// TestAReplacesInputNamesAGuardedDefault (E13 group D, D1-M1): the write, not the input, gives a guarded field its Default, so an input that
// leaves one empty (out or null) is refused, required at /input/<field>; named, the value is sealed.
func TestAReplacesInputNamesAGuardedDefault(t *testing.T) {
	t.Parallel()
	lot := model.Resource{Name: "lot", Plural: "lots", Fields: []model.Field{{Name: "note", Type: model.String, Optional: true},
		{Name: "kind", Type: model.String, Immutable: true, Default: "a"}}}
	c := catalogue{res: map[string]model.Resource{lot.Name: lot}}
	op := operation{model.Operation{ID: "update_lot", Body: model.BodyRecord}, lot}
	for _, in := range []map[string]any{{"note": "n"}, {"note": "n", "kind": nil}} {
		var fe model.FieldError
		if _, err := c.input(t.Context(), op, map[string]any{"input": in}, nil); !errors.As(err, &fe) || fe.Field != "/input/kind" || fe.Code != model.CodeRequired {
			t.Errorf("the input %v: %v, want %s at /input/kind", in, err, model.CodeRequired)
		}
	}
	rec := map[string]any{"input": map[string]any{"note": "n", "kind": "b"}}
	if _, err := c.input(t.Context(), op, rec, nil); err != nil || rec["input"].(map[string]any)["kind"] != "b" {
		t.Errorf("the input that names kind: %v, sealed %v, want kind b", err, rec["input"])
	}
	patch := operation{model.Operation{ID: "patch_lot", Body: model.BodyPatch}, lot} // a patch keeps what it leaves out: nothing to name
	if _, err := c.input(t.Context(), patch, map[string]any{"input": map[string]any{"note": "n"}}, nil); err != nil {
		t.Errorf("a patch's input that leaves kind out: %v, want it sealed", err)
	}
}

// TestAVoteAsksTheRulesBeforeItsRequest: the Hook of a vote's create asks the rules first, so a caller they refuse is told it as the rule's
// refusal; one they allow then learns that a request id naming nothing is no request.
func TestAVoteAsksTheRulesBeforeItsRequest(t *testing.T) {
	t.Parallel()
	rec := map[string]any{"approval_request_id": "not-an-id"}
	req := model.Request{Resource: model.ResApproval, Op: model.OpCreate}
	deny := catalogue{allowed: func(context.Context, model.Request) error { return model.ErrForbidden }}
	if err := deny.vote(context.Background(), req, rec); !errors.Is(err, model.ErrAsRule) {
		t.Errorf("a vote the rules refuse: %v, want the rule's refusal", err)
	}
	allow := catalogue{allowed: func(context.Context, model.Request) error { return nil }}
	var fe model.FieldError
	if err := allow.vote(context.Background(), req, rec); !errors.As(err, &fe) || fe.Code != model.CodeUnknownReference {
		t.Errorf("a vote on no request: %v, want %s", err, model.CodeUnknownReference)
	}
}
