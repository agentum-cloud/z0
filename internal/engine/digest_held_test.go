// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// listCounter is a Tx whose List is counted and finds nothing; any other method is not expected (the nil Tx it embeds panics).
type listCounter struct {
	model.Tx
	lists int
}

func (c *listCounter) List(string, model.Query) ([]model.Record, error) { c.lists++; return nil, nil }

// 18.6 L3: give reads the store for a held digest only on a resource that keeps a previous one (which has no unique index); a Digest field alone is
// Unique, and its index is the guard.
func TestGiveReadsTheStoreOnlyForAPreviousDigest(t *testing.T) {
	t.Parallel()
	d := model.Field{Name: "token", Type: model.String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: model.DigestLen}
	prev := model.Field{Name: "token_previous", Type: model.String, PreviousOf: "token", Secret: true, Optional: true, MaxLength: model.DigestLen}
	for name, c := range map[string]struct {
		r    model.Resource
		want int
	}{
		"no previous digest":  {model.Resource{Name: "key", Fields: []model.Field{d}}, 0},
		"with a previous one": {model.Resource{Name: "key", Fields: []model.Field{d, prev}}, 1},
	} {
		tx := &listCounter{}
		h := new(model.Holder)
		rec := model.Record{}
		if err := give(tx, c.r, d, rec, h); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if tx.lists != c.want || rec["token"] != model.DigestHex(h.Values()["token"]) {
			t.Errorf("%s: %d reads of the store, digest %v; want %d and the digest of the value given", name, tx.lists, rec["token"], c.want)
		}
	}
}
