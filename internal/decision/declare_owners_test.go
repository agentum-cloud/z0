// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// declaring is the transaction of a hand-over (a decision ever was, the new set's row is inserted) that records the ids ResolveOwners is given
// and refuses the first read of the owners' tables; any other call panics (the embedded Tx is nil).
type declaring struct {
	model.Tx
	resolved []string // the row's id and the ids
}

var errOwnerTables = errors.New("the owners' tables were reached")

func (d *declaring) List(_ string, q model.Query) ([]model.Record, error) {
	if q.IncludeDeleted { // the decision that ever was
		return []model.Record{{"id": "0f8fad5b-d9cb-469f-a165-70867728950e"}}, nil
	}
	return nil, errOwnerTables
}

func (d *declaring) Known() ([]string, error) { return nil, nil }

func (d *declaring) DeclareOwners(model.OwnerRow) (bool, bool, error) { return true, true, nil }

func (d *declaring) ResolveOwners(id, ids string) error { d.resolved = []string{id, ids}; return nil }

// A declaration with a resolve writes the ids of the keys on its row, in the set's one stored form, then goes on to core's tables for the owners.
func TestADeclarationWritesTheResolvedIDsThenTheOwnersTables(t *testing.T) {
	t.Parallel()
	tx := &declaring{}
	resolve := func(_ context.Context, key string) (string, error) {
		return map[string]string{"a@x": "id-a", "b@x": "id-b"}[key], nil
	}
	_, _, err := New(nil, nil, Options{}).Declare(context.Background(), tx, []string{"b@x", "a@x"}, nil, resolve, nil)
	if len(tx.resolved) != 2 || tx.resolved[0] == "" || tx.resolved[1] != `["id-a","id-b"]` {
		t.Errorf("the resolve written: %q, want the row's id and the sorted ids", tx.resolved)
	}
	if !errors.Is(err, errOwnerTables) || !strings.Contains(err.Error(), "the seed table of") {
		t.Errorf("the declaration: %v, want it to reach the owners' tables", err)
	}
}
