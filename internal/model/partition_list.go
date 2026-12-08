// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"sync"
)

// ChainOf is the chain of the actor of req ($actor.chain): the actor, and for an agent the ids of its Via, which are the accounts it acts
// for (a Via holds no kinds, so every one of them counts as a person: the meet only narrows); the actor alone for a person and for a
// service, whose Via is provenance and never a delegation. n is the number of distinct members (the actor alone is one); ids are the
// members that are ids, in the form a reference is written, which the entitlement rows can hold: a member that is none (an actor named
// cli, a subject of an outside issuer) is counted in n and left out of ids, so the count of members that hold a partition falls short of
// n and the actor is entitled to nothing. A request with no actor has the empty chain ([] and 0, never an absent one). This is the one
// place the chain is made: the facts of the judge read it, and so does the engine's list of the partitions the request may enter.
func ChainOf(req Request) (ids []string, n int) {
	if req.Actor == "" {
		return []string{}, 0
	}
	members := []string{req.Actor}
	if req.Kind == KindAgent {
		members = append(members, ViaIDs(req.Via)...)
	}
	ids, seen := []string{}, map[string]bool{}
	for _, m := range members {
		id := CanonicalID(m)
		key := cmp.Or(id, m)
		if m == "" || seen[key] {
			continue
		}
		seen[key] = true
		n++
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids, n
}

// A Scratch is the memory of ONE attempt of a transaction: a Tx that has one (a Scratcher) starts each attempt with an empty one, so what is
// kept in it never outlives a retry and is never seen by another transaction. The engine keeps the list of the partitions a request may
// enter in it.
type Scratch struct{ M sync.Map }

// A Scratcher is a Tx with a Scratch of its own. A Tx that is not one (a wrapper that hides it) keeps nothing between two reads.
type Scratcher interface{ Scratch() *Scratch }
