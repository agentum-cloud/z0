// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// brokenTx fails every Get of the peer, as a database that asks for the transaction to be run again does.
type brokenTx struct{ model.Tx }

var errSerialization = errors.New("serialization failure")

func (brokenTx) Get(resource, id string) (model.Record, bool, error) {
	if resource == "peer" {
		return nil, false, errSerialization
	}
	return nil, false, nil
}

// An error of the Reader a hook reads through is the database's: the write returns it as it is, whatever the hook did with it, so the Store
// may run the transaction again. It is not a 422.
func TestAnErrorOfTheReaderOfAHookIsTheDatabasesWhateverTheHookDid(t *testing.T) {
	for name, swallow := range map[string]bool{"returned": false, "swallowed": true} {
		t.Run(name, func(t *testing.T) {
			thing := model.Resource{Name: "thing", Plural: "things", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
			thing.Hook = func(ctx context.Context, _ model.Request, _ map[string]any) error {
				_, _, err := model.ReaderFrom(ctx).Get("peer", "x")
				if swallow {
					return nil
				}
				return err
			}
			peer := model.Resource{Name: "peer", Plural: "peers", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
			rs := model.Link([]model.Resource{thing, peer})
			err := memstore.New(rs...).Do(t.Context(), func(tx model.Tx) error {
				_, err := engine.OpCreate(t.Context(), brokenTx{tx}, rs[0], model.Record{}, model.Stamp{})
				return err
			})
			if !errors.Is(err, errSerialization) {
				t.Errorf("OpCreate: %v, want the error of the Reader as it is", err)
			}
		})
	}
}
