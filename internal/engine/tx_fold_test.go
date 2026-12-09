// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A Tx that wraps another one (struct{ model.Tx }) still reaches InsertIfAbsent, GetForShare and ClaimFile: they are methods of model.Tx,
// not optional interfaces a type assertion finds only on the PostgreSQL type.
func TestAWrappedTxReachesTheMethodsOfThePostgreSQLTx(t *testing.T) {
	rs := model.Link([]model.Resource{{Name: "user", Plural: "users", Fields: []model.Field{{Name: "email", Type: model.String, Unique: true, MaxLength: 40}}}})
	st := testdb.NewStore(t, rs...)
	err := st.Do(t.Context(), func(real model.Tx) error {
		tx := struct{ model.Tx }{real}
		key, err := uniqueKeyOf(rs[0], "")
		if err != nil {
			return err
		}
		a := &absentRun{key: key}
		rec := model.NewRecord(model.Record{"email": "a@x"}, model.Stamp{})
		if err := commitAbsent(t.Context(), tx, rs[0], rec, model.Stamp{}, a); err != nil {
			t.Errorf("commitAbsent through a wrapper: %v", err)
		}
		if !a.made {
			t.Errorf("the record was not made through a wrapper")
		}
		if _, ok := any(tx).(interface {
			GetForShare(resource, id string) (model.Record, bool, error)
		}); !ok {
			t.Errorf("a wrapped Tx hides GetForShare")
		}
		if _, ok := any(tx).(model.FileTx); !ok {
			t.Errorf("a wrapped Tx hides ClaimFile")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
