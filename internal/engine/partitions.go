// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0/internal/model"
)

// The list of the partitions a request may enter: the one value the judge's partition row reads ($request.z0_partitions) and the fill of a
// create reads, so the two never differ. It is the meet over the chain of the actor (model.ChainOf): the roots every member of the chain holds
// a live seat in; with no actor and no bound it is empty; with a bound B and no actor it is {B}; with both, the meet with {B}. A member of
// the chain that is no id holds nothing, so the list is empty.
//
// It is read from the entitlement rows in the transaction that is judged, once for each (chain, bound) of that attempt, and kept in the
// Scratch of the attempt (a retry is a new attempt and starts with none; a Tx with no Scratch reads it each time). Every write of the
// entitlement resource drops it (commit), on every path, so a seat written or deleted earlier in the transaction is seen by the next
// judgement. It is never carried from one actor to another: the key holds the whole chain and the bound.

// maxSeats is the most seats of one member of the chain that the list reads; an actor with more holds nothing, which is a refusal.
// ponytail: V3b reads the list with one query (a GROUP BY root over an array of the chain), which has no such cap.
const maxSeats = 10000

// partitionMemo is the lists of one attempt, by key.
type partitionMemo struct {
	mu sync.Mutex
	m  map[string][]string
}

type partitionMemoKey struct{}

// memoOf is the memo of the attempt of tx, nil for a Tx that keeps none.
func memoOf(tx model.Tx) *partitionMemo {
	s, ok := tx.(model.Scratcher)
	if !ok {
		return nil
	}
	v, _ := s.Scratch().M.LoadOrStore(partitionMemoKey{}, &partitionMemo{})
	return v.(*partitionMemo)
}

// dropPartitions forgets the lists kept for tx: called when the entitlement resource is written.
func dropPartitions(tx model.Tx) {
	if m := memoOf(tx); m != nil {
		m.mu.Lock()
		clear(m.m)
		m.mu.Unlock()
	}
}

// partitionsOf is the list of the partitions req may enter, bound being the partition core bound the request to ("" for none). set is false
// when the app has no entitlement (nothing judges by it, so there is no list); the list is empty, never absent, otherwise.
func partitionsOf(tx model.Tx, peers map[string]model.Resource, req model.Request, bound string) (list []string, set bool, err error) {
	e, user, root, ok := entitlement(peers)
	if !ok {
		return nil, false, nil
	}
	ids, n := model.ChainOf(req)
	key := strconv.Itoa(n) + "|" + strings.Join(ids, ",") + "|" + bound // the whole chain and the bound: another actor never hits another's list
	m := memoOf(tx)
	if m != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		if got, hit := m.m[key]; hit {
			return got, true, nil
		}
	}
	list, err = meet(tx, e, user, root, ids, n, bound)
	if err != nil {
		return nil, false, err
	}
	if m != nil {
		if m.m == nil {
			m.m = map[string][]string{}
		}
		m.m[key] = list
	}
	return list, true, nil
}

// meet reads the list: the roots held by every one of ids (n members, so a member that is no id empties it), and the bound.
func meet(tx model.Tx, e model.Resource, user, root string, ids []string, n int, bound string) ([]string, error) {
	list := []string{}
	if n == 0 { // no actor: the bound alone
		if bound != "" {
			list = append(list, bound)
		}
		return list, nil
	}
	if len(ids) < n {
		return list, nil
	}
	var held map[string]bool
	for _, id := range ids {
		seats, err := tx.List(e.Name, model.Query{
			Filters:   []model.Where{{Field: user, Type: model.Ref, Cmp: model.Eq, Value: id}},
			SortField: "created_at", SortType: model.Time, Limit: maxSeats + 1,
		})
		if err != nil {
			return nil, err
		}
		if len(seats) > maxSeats {
			return list, nil
		}
		mine := map[string]bool{}
		for _, s := range seats {
			if v, _ := s[root].(string); v != "" && model.IsLive(s) { // a seat with no root holds nothing
				mine[v] = true
			}
		}
		if held == nil {
			held = mine
			continue
		}
		for k := range held {
			if !mine[k] {
				delete(held, k)
			}
		}
	}
	for k := range held {
		if bound == "" || k == bound {
			list = append(list, k)
		}
	}
	slices.Sort(list)
	return list, nil
}
