// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// setTx counts what a set write asks the store: the lists of each resource, the enqueues of outbox rows and the updates (one by one, and all
// at once with the records they hold).
type setTx struct {
	model.Tx
	lists            map[string]int
	enqueues         int
	rows             int
	updates, batches int
	written          []string
}

func (c *setTx) Update(resource string, rec model.Record) error {
	c.updates++
	return c.Tx.Update(resource, rec)
}

func (c *setTx) UpdateAll(resource string, ws []model.Announced) error {
	c.batches++
	for _, w := range ws {
		id, _ := w.Rec["id"].(string)
		c.written = append(c.written, id)
	}
	return c.Tx.UpdateAll(resource, ws)
}

func (c *setTx) List(resource string, q model.Query) ([]model.Record, error) {
	c.lists[resource]++
	return c.Tx.List(resource, q)
}

func (c *setTx) EnqueueAll(ms []model.Message) error {
	c.enqueues, c.rows = c.enqueues+1, c.rows+len(ms)
	return c.Tx.EnqueueAll(ms)
}

// A set write reads the table its rule reads once for the set, before any write, and judges every member on that read (SetWrite.set_is_each), and
// enqueues the outbox rows of all its members in one statement.
// Law: SetWrite.set_is_each
func TestASetReadsTheTableInForceOnceAndEnqueuesOnce(t *testing.T) {
	t.Parallel()
	judged := 0
	judge := func(_ context.Context, rd model.Reader, _ model.Request) (model.Verdict, error) { // a rule that reads its table, as the judge of the rows does
		judged++
		if _, err := rd.List("rule", 1); err != nil {
			return model.Verdict{}, err
		}
		return model.Allow(), nil
	}
	rs := model.Link([]model.Resource{
		{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "n", Type: model.String, MaxLength: 20}}, Judge: judge},
		{Name: "rule", Plural: "rules", Fields: []model.Field{{Name: "n", Type: model.String, MaxLength: 20}}, Judge: judge},
	})
	rs, err := model.EnableOutbox(rs, []model.OutboxHandler{{Name: "h"}})
	if err != nil {
		t.Fatal(err)
	}
	s := testdb.NewStore(t, rs...)
	peers := map[string]model.Resource{}
	for _, r := range rs {
		peers[r.Name] = r
	}
	const members = 3
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for range members {
			if err := tx.Insert("doc", model.NewRecord(model.Record{"n": "x"}, model.Stamp{})); err != nil {
				return err
			}
		}
		return tx.Insert("rule", model.NewRecord(model.Record{"n": "r"}, model.Stamp{}))
	}); err != nil {
		t.Fatal(err)
	}
	var ct *setTx
	var n int
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		ct = &setTx{Tx: tx, lists: map[string]int{}}
		n, err = NewHandle(t.Context(), ct, peers, model.Stamp{At: time.Now(), By: "ann"}).WriteWhere("doc", model.OpDelete, nil, nil)
		return err
	}); err != nil || n != members {
		t.Fatalf("the set delete: %d %v, want %d", n, err, members)
	}
	if judged < members+1 {
		t.Fatalf("the rule judged %d times, want each member and the list", judged)
	}
	if ct.lists["rule"] != 1 {
		t.Errorf("the table was read %d times for a set of %d, want once", ct.lists["rule"], members)
	}
	if ct.enqueues != 1 || ct.rows != members {
		t.Errorf("%d enqueues of %d rows, want one of %d", ct.enqueues, ct.rows, members)
	}
	// 19.13 J (916 a): the writes of the members go to the store at once (Tx.UpdateAll, one round trip), each member once
	if ct.batches != 1 || ct.updates != 0 || len(ct.written) != members || len(slices.Compact(slices.Sorted(slices.Values(ct.written)))) != members {
		t.Errorf("%d writes of all, %d of one, members written %v; want one of all with each of the %d", ct.batches, ct.updates, ct.written, members)
	}
}
