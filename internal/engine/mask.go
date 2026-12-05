// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

// mask replaces each record of recs (as stored) by a copy without the fields the field mask shown hides on it (draft §6): a field of
// shown is kept on a record that meets its condition, and dropped from the others; a field not in shown is kept. shown is the mask of the
// decision that allowed the read or the write (model.MaskOf), nil for none. A condition core cannot judge hides its field; conditions that
// are the same filters are judged once a record.
// ponytail: each record is judged in Go after the read; S20 puts the mask in the store's query.
func mask(tx model.Tx, r model.Resource, recs []model.Record, shown map[string]model.Cond) error {
	if len(shown) == 0 {
		return nil
	}
	type cond struct {
		w   []model.Where
		key string
	}
	conds := map[string]cond{}
	for name, c := range shown {
		w, err := r.Scope([]model.Cond{c})
		if err != nil {
			w = []model.Where{{Cmp: model.Any}} // an Any of none: FALSE
		}
		conds[name] = cond{w, model.FilterDigest(w)}
	}
	for i, rec := range recs {
		held := map[string]bool{}
		var out model.Record
		for name, c := range conds {
			in, done := held[c.key]
			if !done {
				var err error
				if in, err = model.Matches(tx, c.w, rec); err != nil {
					return err
				}
				held[c.key] = in
			}
			if _, has := rec[name]; has && !in {
				if out == nil {
					out = maps.Clone(rec)
				}
				delete(out, name)
			}
		}
		if out != nil {
			recs[i] = out
		}
	}
	return nil
}

// masked is the answer of a write of the stored record rec (answer), without the fields shown hides on it.
func masked(tx model.Tx, r model.Resource, rec model.Record, shown map[string]model.Cond) (model.Record, error) {
	one := []model.Record{rec}
	if err := mask(tx, r, one, shown); err != nil {
		return nil, err
	}
	return answer(tx, r, one[0])
}
