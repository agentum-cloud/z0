// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A Hook's QueueCreateStep makes the record in the transaction of its write, after it, as a step of that write: the Hook of the record it makes
// sees the mark (model.IsStep) and the write it is a step of (Outer). The database's clock a Hook reads (model.NowFrom) is the transaction's.
func TestAHooksCreateStepIsMadeAsAStepOfItsWrite(t *testing.T) {
	t.Parallel()
	var stepOf string
	var now time.Time
	thing := model.Resource{Name: "thing", Plural: "things", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
	thing.Hook = func(ctx context.Context, _ model.Request, _ map[string]any) error {
		var err error
		if now, err = model.NowFrom(ctx); err != nil {
			return err
		}
		return model.QueueCreateStep(ctx, "peer", map[string]any{"n": "made"})
	}
	peer := model.Resource{Name: "peer", Plural: "peers", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
	peer.Hook = func(_ context.Context, req model.Request, _ map[string]any) error {
		if model.IsStep(req) {
			stepOf = req.Outer.Resource
		}
		return nil
	}
	rs := model.Link([]model.Resource{thing, peer})
	var peers []model.Record
	err := testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
		if _, err := engine.OpCreate(t.Context(), tx, rs[0], model.Record{}, model.Stamp{}); err != nil {
			return err
		}
		var err error
		peers, err = tx.List("peer", model.Query{SortField: "created_at", SortType: model.Time, Limit: 10})
		return err
	})
	if err != nil || len(peers) != 1 || peers[0]["n"] != "made" || stepOf != "thing" {
		t.Fatalf("the step made %v (%v), as a step of %q", peers, err, stepOf)
	}
	if now.IsZero() || time.Since(now) > time.Minute {
		t.Errorf("the hook's clock %v is not the transaction's", now)
	}
}
