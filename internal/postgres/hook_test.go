// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgconn"
)

// failUpdate makes the first update fail with err, as a database does.
type failUpdate struct {
	model.Tx
	err    error
	failed *bool
}

func (f failUpdate) Update(resource string, rec model.Record) error {
	if !*f.failed {
		*f.failed = true
		return f.err
	}
	return f.Tx.Update(resource, rec)
}

// A serialization failure (40001) runs the transaction again, and the hook with it: once per attempt, and the second attempt commits
// the record the hook made.
func TestAHookRunsAgainOnASerializationFailure(t *testing.T) {
	t.Parallel()
	var calls int
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}},
		Hook: func(_ context.Context, _ model.Request, rec map[string]any) error {
			calls++
			rec["title"] = "hooked"
			return nil
		}}
	rs := model.Link([]model.Resource{note})
	note = rs[0]
	store, err := postgres.New(context.Background(), newDB(t, rs), rs)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	n := model.NewRecord(model.Record{"title": "x"}, model.Stamp{})
	if err := store.Do(ctx, func(tx model.Tx) error { return tx.Insert("note", n) }); err != nil {
		t.Fatal(err)
	}
	failed, runs := false, 0
	err = store.Do(ctx, func(tx model.Tx) error {
		runs++
		_, _, err := engine.OpPatch(ctx, failUpdate{tx, &pgconn.PgError{Code: "40001"}, &failed}, note, n["id"].(string), model.Record{"title": "y"}, model.Stamp{}, 0)
		return err
	})
	if err != nil || runs != 2 || calls != 2 {
		t.Errorf("err %v after %d runs and %d calls of the hook, want nil after 2 and 2", err, runs, calls)
	}
	if got, _, _ := engine.Get(ctx, store, note, n["id"].(string), false); got["title"] != "hooked" || model.Version(got) != 2 {
		t.Errorf("the record after the retry: %v, want the title of the hook at version 2", got)
	}
}
