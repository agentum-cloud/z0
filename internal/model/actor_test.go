// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
)

func TestActorInTheContext(t *testing.T) {
	t.Parallel()
	if got := ActorFrom(context.Background()); got != (Actor{}) {
		t.Errorf("no actor named: %+v", got)
	}
	ctx := WithActor(context.Background(), Actor{ID: "ann"})
	if got := ActorFrom(ctx); got.ID != "ann" {
		t.Errorf("the actor of the context: %+v", got)
	}
	// a later actor replaces an earlier one, as with any context value
	if got := ActorFrom(WithActor(ctx, Actor{ID: "bob"})); got.ID != "bob" {
		t.Errorf("replaced: %+v", got)
	}
}
