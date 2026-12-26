// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// openRequests is a transaction whose every list is the rows given; any other call panics (the embedded Tx is nil).
type openRequests struct {
	model.Tx
	rows []model.Record
}

func (o openRequests) List(string, model.Query) ([]model.Record, error) { return o.rows, nil }

// A write of the declaration that is refused fails the declaration, naming what it was: the cancel of an open approval request on a
// hand-over (ApprovalRequest.declare_voids_requests: a request left open would still count the votes of the owners that are gone), and the
// save of a seed flow at the first install. The writes here are refused because the app has no such resource; no transaction is reached.
func TestARefusedWriteOfTheDeclarationFailsIt(t *testing.T) {
	t.Parallel()
	ctx, none := context.Background(), map[string]model.Resource{}
	tx := openRequests{rows: []model.Record{{"id": "0f8fad5b-d9cb-469f-a165-70867728950e", "created_at": "2026-12-20T00:00:00Z"}}}
	if err := cancelRequests(ctx, tx, none, model.Stamp{}); err == nil || !strings.Contains(err.Error(), "cancel of an approval request") {
		t.Errorf("a refused cancel: %v, want the declaration's error", err)
	}
	j := New(nil, nil, Options{Seed: []SeedDoc{{JSON: []byte(`[{"name":"f","definition":{"steps":[]}}]`)}}})
	if err := j.putFlows(ctx, nil, none, map[string]string{"f": "0f8fad5b-d9cb-469f-a165-70867728950e"}, nil, model.Stamp{}); err == nil || !strings.Contains(err.Error(), "the seed flow f") {
		t.Errorf("a refused seed flow: %v, want the declaration's error naming it", err)
	}
}
