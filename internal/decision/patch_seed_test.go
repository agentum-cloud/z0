// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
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

func (s *seeding) Known() ([]string, error) { return nil, nil }

func (s *seeding) Know([]string) error { return nil }

// patchSeedDoc gives one flow and one table.
var patchSeedDoc = []byte(`[{"name":"reads","definition":{"steps":[]}},
	{"name":"items","resource":"item","table":{"rows":[]}}]`)

// A later start looks up each flow by its name, then the decision of each table by its resource.
// A hand-over looks up its flows before the resolve: a flow the owners renamed is made
// again before a table the resolve is judged by names it (Kinds.handover_ignores_edits). An entry the store refuses is skipped and said, one
// log line each.
// Law: Kinds.handover_ignores_edits
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestALaterStartPatchesTheSeedFlowsFirst(t *testing.T) {
	var log strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	j := New(nil, nil, Options{Seed: []SeedDoc{{JSON: patchSeedDoc}}})
	for name, c := range map[string]struct {
		owners   []string
		inserted bool
		want     []string
	}{
		"no owner":     {nil, false, []string{"flow:reads", "decision:item"}},
		"the same set": {[]string{"a"}, false, []string{"flow:reads", "decision:item"}},
		"a hand-over":  {[]string{"a"}, true, []string{"flow:reads", "resolve:a"}},
	} {
		log.Reset()
		tx := &seeding{inserted: c.inserted}
		resolve := func(_ context.Context, key string) (string, error) {
			tx.calls = append(tx.calls, "resolve:"+key)
			return "id-" + key, nil
		}
		_, _, err := j.Declare(context.Background(), tx, c.owners, nil, resolve)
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
		said := map[string]int{"entry=reads": 1, "entry=items": 1} // the flow and the table, each refused once
		if c.inserted {
			said["entry=items"] = 0 // the hand-over stops at core's tables, before the tables of the later seed
		}
		for entry, n := range said {
			if got := strings.Count(log.String(), `a later seed entry is not offered" `+entry+" "); got != n {
				t.Errorf("%s: %d log lines of %s, want %d: %s", name, got, entry, n, log.String())
			}
		}
	}
}

// A previous start put a table in force with extra rows. A later release
// must not offer a draft that silently drops them, or point at one again.
func TestNoDraftTakesAwayAddedRows(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		reason string
		skip   bool
	}{
		{"put in force by the start; rows added by the seed entry a", true},
		{"put in force by the start; rows added by the seed entries a, b", true},
		{"put in force by the start", false},
	} {
		tx := &storedTx{
			decisions: []model.Record{{"id": "d", "resource": "item", "active_version_id": "v"}},
			versions:  map[string]model.Record{"v": {"id": "v", "decision_id": "d", "reason": x.reason}},
		}
		// storedTx refuses the version list, the first step in offering a draft.
		err := new(Judge).patchTable(t.Context(), tx, nil, model.Stamp{}, seedTable{Resource: "item", Table: []byte("{}")})
		if x.skip && err != nil || !x.skip && (err == nil || !strings.Contains(err.Error(), "a list of decision_version")) {
			t.Errorf("reason %q, skip %t: %v", x.reason, x.skip, err)
		}
	}
}

// When a start on an existing database binds a new table to a live flow
// by name, the name alone cannot tell who made that flow.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAStartNamesTheFlowItFoundByName(t *testing.T) {
	var log strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	j := New([]model.Resource{{Name: "item", Plural: "items"}}, nil, Options{})
	ctx := model.WithHooked(t.Context(), &model.Hooked{Reader: oneFlow("id-f")})
	req := model.MarkStep(model.WithStep(ctx, true), model.Request{Op: model.OpCreate, Outer: &model.Request{Resource: model.ResDecision}})
	doc := tableOf(t, `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},`+rowWhen(`{"field":"$actor.id","eq":{"flow":"f"}}`)[1:])
	for _, install := range []bool{true, false} {
		log.Reset()
		j.met = meeting{install: install}
		_, err := j.spec().Check(ctx, req, model.Record{"resource": "item"}, model.Record{"table": doc})
		if err != nil {
			t.Fatal(err)
		}
		j.Say()
		if strings.Contains(log.String(), "id-f") == install {
			t.Errorf("install %t: %s", install, log.String())
		}
	}
}

func TestExistingFlowVersionTableIsReviewedForRequirements(t *testing.T) {
	t.Parallel()
	tx := &seeding{}
	j := New(nil, nil, Options{})
	peers := map[string]model.Resource{model.ResFlowVersion: {Reads: []model.ReadOp{{Name: "requirements"}}}}
	j.patchTables(t.Context(), tx, peers, model.Stamp{})
	if !slices.Equal(tx.calls, []string{"decision:flow_version"}) {
		t.Errorf("no comparison with the installed table: %v", tx.calls)
	}
}
