// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// The cascade of a parent into its Private children opens nothing of them: a child the module's own SQL wrote, holding a value in a sealed
// column that core never sealed and cannot open, goes with its parent's delete, and no live child names the deleted parent. New refuses a
// sealed field on a Private resource (model privateProblems); this holds the engine's read of a live child to opening nothing all the same.
// Law: SetWrite.const_set_once
func TestAPrivateCascadeOpensNothingOfItsChildren(t *testing.T) {
	t.Parallel()
	parent, kid := model.Resource{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		model.Resource{Name: "team_code", Plural: "team_codes", NoRestore: true, Fields: []model.Field{
			{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true},
			{Name: "code", Type: model.String, Secret: true, Optional: true}}}
	// the table and the store are the routed twin's: the DDL and the store's New refuse the Private declaration, and the engine reads it alone
	stored := model.Link([]model.Resource{parent, kid})
	kid.Private = true
	rs := model.Link([]model.Resource{parent, kid})
	pool := newDB(t, stored)
	store, err := postgres.New(t.Context(), pool, stored)
	if err != nil {
		t.Fatal(err)
	}
	store.Keys = sealKeys
	var team string
	if err := store.Do(t.Context(), func(tx model.Tx) error {
		rec, err := engine.OpCreate(t.Context(), tx, rs[0], model.Record{}, model.Stamp{})
		team, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO team_codes (id, version, created_at, updated_at, team_id, code)
		SELECT gen_random_uuid(), 1, now(), now(), $1, 'the module''s own value' FROM generate_series(1, 2)`, team); err != nil {
		t.Fatal(err)
	}
	if err := store.Do(t.Context(), func(tx model.Tx) error {
		_, _, err := engine.OpDelete(t.Context(), tx, rs[0], team, model.Stamp{}, 0)
		return err
	}); err != nil {
		t.Fatalf("the delete of a team whose Private codes hold a value core cannot open: %v, want it to go", err)
	}
	var live, orphans int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE c.team_id = $1), count(*) FILTER (WHERE t.deleted_at IS NOT NULL)
		FROM team_codes c JOIN teams t ON t.id = c.team_id WHERE c.deleted_at IS NULL`, team).Scan(&live, &orphans); err != nil {
		t.Fatal(err)
	}
	if live != 0 || orphans != 0 {
		t.Errorf("%d live codes of the deleted team, %d live codes of a deleted team, want none", live, orphans)
	}
}
