// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// W5-OD (Replay.override_do_is_inner): UnderOverride turns the check of the token off for the request's own actor and Via under the mark of an
// override, and only then; the scope names stay.
func TestUnderOverrideCoversTheRequestsOwnActorAndViaOnly(t *testing.T) {
	t.Parallel()
	actor := func(id, via string) context.Context {
		return model.WithActor(context.Background(), model.Actor{ID: id, Via: via, Token: &model.Token{Scopes: []string{"a:b"}, Check: true}})
	}
	marked := model.WithCovered(actor("u1", "agent"), "u1", "agent")
	for name, c := range map[string]struct {
		ctx     context.Context
		checked bool // the check of the token is still on
	}{
		"the marked actor and Via":   {marked, false},
		"the mark survives Unmarked": {model.Unmarked(marked), false},
		"another actor":              {model.WithCovered(actor("u2", "agent"), "u1", "agent"), true},
		"another Via":                {model.WithCovered(actor("u1", ""), "u1", "agent"), true},
		"no mark":                    {actor("u1", "agent"), true},
		"no actor id under a mark":   {model.WithCovered(actor("", ""), "", ""), true},
	} {
		got := engine.UnderOverride(c.ctx)
		held, checked := model.ActorFrom(got).CheckedScopes()
		if checked != c.checked {
			t.Errorf("%s: checked %v, want %v", name, checked, c.checked)
		}
		if scopes := model.ActorFrom(got).Token.Scopes; len(scopes) != 1 || scopes[0] != "a:b" {
			t.Errorf("%s: the scope names are %v (held %v), want them kept", name, scopes, held)
		}
	}
}

// AsOperation of a checked token that holds the scope sets no mark (upload, download and open call it too): only the override route marks.
func TestAsOperationSetsNoMark(t *testing.T) {
	t.Parallel()
	ctx := model.WithActor(context.Background(), model.Actor{ID: "u1", Token: &model.Token{Scopes: []string{"things:run"}, Check: true}})
	got, err := engine.AsOperation(ctx, model.Resource{Name: "thing"}, "things:run")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := model.Covered(got); ok {
		t.Error("AsOperation marked the context: an upload, a download and an open would cover a Do")
	}
}
