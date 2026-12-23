// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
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
	t.Parallel()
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
			err := testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
				_, err := engine.OpCreate(t.Context(), brokenTx{tx}, rs[0], model.Record{}, model.Stamp{})
				return err
			})
			if !errors.Is(err, errSerialization) {
				t.Errorf("OpCreate: %v, want the error of the Reader as it is", err)
			}
		})
	}
}

// abortTx fails the Get of the peer as a 40001 does and then, as PostgreSQL does, every later call: the transaction is aborted (25P02).
type abortTx struct {
	model.Tx
	aborted *bool
}

var errAborted = errors.New("current transaction is aborted")

func (a abortTx) Get(resource, id string) (model.Record, bool, error) {
	if *a.aborted {
		return nil, false, errAborted
	}
	if resource == "peer" {
		*a.aborted = true
		return nil, false, errSerialization
	}
	return a.Tx.Get(resource, id)
}

func (a abortTx) List(resource string, q model.Query) ([]model.Record, error) {
	if *a.aborted {
		return nil, errAborted
	}
	return a.Tx.List(resource, q)
}

// A 40001 that the Reader of a hook meets aborts the transaction, so the engine must return it as it is on every write that has a
// stored record (an update, a patch, a delete, a restore): answering the record a refusal hides would read the aborted transaction and
// return 25P02 in its place and hide the cause from the answer and the log (the retry itself is decided by postgres.Run).
func TestADatabaseErrorOfTheHookReaderIsNotHiddenByTheAbortItCaused(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"update", "patch", "delete", "restore"} {
		t.Run(op, func(t *testing.T) {
			arm := false
			thing := model.Resource{Name: "thing", Plural: "things", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
			thing.Hook = func(ctx context.Context, _ model.Request, _ map[string]any) error {
				if arm {
					_, _, err := model.ReaderFrom(ctx).Get("peer", "x")
					return err
				}
				return nil
			}
			peer := model.Resource{Name: "peer", Plural: "peers", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
			rs := model.Link([]model.Resource{thing, peer})
			st := testdb.NewStore(t, rs...)
			var id string
			if err := st.Do(t.Context(), func(tx model.Tx) error {
				rec, err := engine.OpCreate(t.Context(), tx, rs[0], model.Record{}, model.Stamp{})
				if err != nil {
					return err
				}
				id = rec["id"].(string)
				if op == "restore" {
					_, _, err = engine.OpDelete(t.Context(), tx, rs[0], id, model.Stamp{}, 0)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			arm = true
			err := st.Do(t.Context(), func(tx model.Tx) error {
				tx = abortTx{tx, new(bool)}
				var err error
				switch op {
				case "update":
					_, _, err = engine.OpUpdate(t.Context(), tx, rs[0], id, model.Record{"n": "x"}, engine.NamesOf(model.Record{"n": "x"}), model.Stamp{}, 0)
				case "patch":
					_, _, err = engine.OpPatch(t.Context(), tx, rs[0], id, model.Record{"n": "x"}, model.Stamp{}, 0)
				case "delete":
					_, _, err = engine.OpDelete(t.Context(), tx, rs[0], id, model.Stamp{}, 0)
				default:
					_, _, err = engine.OpRestore(t.Context(), tx, rs[0], id, model.Stamp{}, 0)
				}
				return err
			})
			if !errors.Is(err, errSerialization) {
				t.Errorf("%s: %v, want the 40001 as it is", op, err)
			}
		})
	}
}
