// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// seeding is the transaction of a later start (a decision ever was; inserted says whether the set is new): it records each lookup of a flow by its
// name and of a decision by its resource, and refuses it, so the entry is skipped (a later start) or the declaration stops (core's tables of a
// hand-over); it records the resolve too. Any other call panics (the embedded Tx is nil).
type seeding struct {
	model.Tx
	inserted bool
	calls    []string
}

var errSeeding = errors.New("refused by the test")

func (s *seeding) List(res string, q model.Query) ([]model.Record, error) {
	if q.IncludeDeleted { // the decision that ever was
		return []model.Record{{"id": "0f8fad5b-d9cb-469f-a165-70867728950e"}}, nil
	}
	s.calls = append(s.calls, res+":"+fmt.Sprint(q.Filters[0].Value))
	return nil, errSeeding
}

func (s *seeding) DeclareOwners(model.OwnerRow) (bool, bool, error) { return s.inserted, true, nil }

func (s *seeding) ResolveOwners(string, string) error { return nil }

func (s *seeding) OwnerIDs() (string, error) { return "", nil }

// patchSeedDoc is a seed of every kind of entry: a flow, a table of the app's resource item, a record of it and an extend of core's table of
// flow_run.
var patchSeedDoc = []byte(`[{"name":"reads","definition":{"steps":[]}},
	{"name":"items","resource":"item","table":{"rows":[]}},
	{"name":"first","resource":"item","record":{"title":"x"}},
	{"name":"more","resource":"flow_run","extend":true,"table":{"rows":[]}}]`)

// A later start looks up each seed flow by its name, then the decision of each seed table by its resource; a record and an extend of core's table
// (with no owner in force) are looked up by nothing. A hand-over looks up its seed flows before the resolve: a flow the owners renamed is made
// again before a table the resolve is judged by names it (Kinds.handover_ignores_edits).
// Law: Kinds.handover_ignores_edits
func TestALaterStartPatchesTheSeedFlowsFirst(t *testing.T) {
	t.Parallel()
	j := New(nil, nil, Options{Seed: [][]byte{patchSeedDoc}})
	for name, c := range map[string]struct {
		owners   []string
		inserted bool
		want     []string
	}{
		"no owner":     {nil, false, []string{"flow:reads", "decision:item"}},
		"the same set": {[]string{"a"}, false, []string{"flow:reads", "decision:item"}},
		"a hand-over":  {[]string{"a"}, true, []string{"flow:reads", "resolve:a"}},
	} {
		tx := &seeding{inserted: c.inserted}
		resolve := func(_ context.Context, key string) (string, error) {
			tx.calls = append(tx.calls, "resolve:"+key)
			return "id-" + key, nil
		}
		_, _, err := j.Declare(context.Background(), tx, c.owners, nil, resolve, nil)
		got := tx.calls
		if c.inserted { // the hand-over goes on to core's tables for the owners, whose first lookup the test refuses
			if !errors.Is(err, errSeeding) || len(got) < len(c.want) {
				t.Fatalf("%s: %v %q, want it to reach core's tables", name, err, got)
			}
			got = got[:len(c.want)]
		} else if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: the lookups %q, want %q", name, tx.calls, c.want)
		}
	}
}
