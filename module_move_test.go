// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ModStep is a resource with one declared move, the write a module's Need may name by the name of the move.
type ModStep struct{ Schema }

func (ModStep) Fields() []Field {
	return []Field{String("body").MaxLen(20).Default(""), Enum("status").Values("open", "done").Default("open")}
}
func (ModStep) Actions() []Action { return []Action{Act("finish").Sets("status", "done").From("open")} }

// stepNew is an App of ModStep with the rows given, on a scratch PostgreSQL database, and the error New answered.
func stepNew(t *testing.T, rows string, opts ...Option) (*App, *pgxpool.Pool, error) {
	t.Helper()
	schemas := []Interface{ModStep{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(seedTables(table{ModStep{}, rows}), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(seedTables(table{ModStep{}, rows}), append([]Option{WithPool(pool), quick}, opts...)...)...)
	if a != nil {
		t.Cleanup(a.Close)
	}
	return a, pool, err
}

// A Need names a write operation or a move the resource declares: a name that is neither is refused at assembly, naming it.
func TestANeedMayNameAMoveOfItsResource(t *testing.T) {
	t.Parallel()
	_, o := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_step", "nope"}}})
	_, err := pgNew(t, []Interface{ModStep{}}, o)
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "neither a write operation nor an action") {
		t.Errorf("a Need of a name that is no action:New answered %v", err)
	}
	_, o = plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_step", "finish"}}})
	if _, err := pgNew(t, []Interface{ModStep{}}, o); err != nil && strings.Contains(err.Error(), "neither a write operation nor an action") {
		t.Errorf("a Need of an action of the resource was refused at assembly: %v", err)
	}
}

// The start checks the row of a move by the move's name, as the rows ask a move: a row for the create alone does not admit the module to
// the move, and with the row the module makes the move through its Do.
func TestTheStartChecksTheRowOfAMove(t *testing.T) {
	t.Parallel()
	const mod = `{"key":"mod","when":{"all":[{"field":"$request.handler","eq":"app_mod"},{"field":"$request.action","in":[%s]}]},"then":{"effect":"allow"}}`
	needs := []Need{{"mod_step", OpCreate}, {"mod_step", "finish"}}

	_, o := plugHandler(Handler{Name: "app_mod", Needs: needs})
	_, _, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create","patch"`, 1)+"]", o)
	if err == nil || !strings.Contains(err.Error(), "mod_step") || !strings.Contains(err.Error(), "finish") || strings.Contains(err.Error(), "to create") {
		t.Fatalf("no row for the move: New answered %v, want a refusal that names the move and not the create", err)
	}

	m, o := plugHandler(Handler{Name: "app_mod", Needs: needs})
	a, pool, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create","finish"`, 1)+"]", o)
	if err != nil {
		t.Fatalf("New with the rows: %v", err)
	}
	ctx := a.Context(t.Context())
	var id string
	if err := Do(ctx, AsHandler(m), func(tx Tx) error {
		rec, err := tx.Create("mod_step", map[string]any{})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatalf("the module's create: %v", err)
	}
	if err := Do(ctx, AsHandler(m), func(tx Tx) error { _, err := tx.Action("mod_step", id, "finish", nil); return err }); err != nil {
		t.Errorf("the module's move: %v", err)
	}
	var status string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM mod_steps WHERE id = $1`, id).Scan(&status); err != nil || status != "done" {
		t.Errorf("the record is %q (%v), want done", status, err)
	}
}

// A Need may name a get: the read of a record of the resource as the handler, which is what check A of the handler's write of an edge makes of the target.
// The start admits the Need when a row lets the handler get, and refuses it, naming the resource and the get, when no row does.
func TestANeedMayNameAGet(t *testing.T) {
	t.Parallel()
	const mod = `{"key":"mod","when":{"all":[{"field":"$request.handler","eq":"app_mod"},{"field":"$request.action","in":[%s]}]},"then":{"effect":"allow"}}`
	needs := []Need{{"mod_step", OpCreate}, {"mod_step", OpGet}}

	_, o := plugHandler(Handler{Name: "app_mod", Needs: needs})
	_, _, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create"`, 1)+"]", o)
	if err == nil || !strings.Contains(err.Error(), "mod_step") || !strings.Contains(err.Error(), "get") || strings.Contains(err.Error(), "to create") || strings.Contains(err.Error(), "neither a write operation") {
		t.Fatalf("no row for the get: New answered %v, want a refusal that names the resource and the get, and not the create", err)
	}

	_, o = plugHandler(Handler{Name: "app_mod", Needs: needs})
	if _, _, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create","get"`, 1)+"]", o); err != nil {
		t.Fatalf("New with a row for the get: %v", err)
	}

	// a get is a Need's, not an Only's: an Only names a write
	_, o = plugHandler(Handler{Name: "app_mod", Only: []Need{{"mod_step", OpGet}}})
	if _, err := pgNew(t, []Interface{ModStep{}}, o); err == nil || !strings.Contains(err.Error(), "neither a write operation nor an action") {
		t.Errorf("an Only that names a get: New answered %v, want the refusal of a name that is no write", err)
	}
}
