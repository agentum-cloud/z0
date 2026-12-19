// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
)

// generatedColumns lists, by table, the columns of the Generated fields of rs whose value the database gives by its own means (a trigger, a
// default): a default and a PostgreSQL generated expression that a hand-written file gave them are the author's, and z0 declares neither. A
// GeneratedAs field is not among them: its expression is z0's (or, a fold, z0 writes the column).
func generatedColumns(rs []model.Resource) map[string][]string {
	out := map[string][]string{}
	for _, r := range rs {
		for _, f := range r.Fields {
			if f.Generated && f.GeneratedAs == "" {
				out[r.Plural] = append(out[r.Plural], f.Name)
			}
		}
	}
	return out
}

// matchGenerated gives each Generated column of want the default and the generated expression it has in have (what the database holds),
// so that a diff and a check see no change in them and write no DROP DEFAULT or DROP EXPRESSION.
func matchGenerated(have, want *schema.Schema, gen map[string][]string) {
	for table, names := range gen {
		ht, okh := have.Table(table)
		wt, okw := want.Table(table)
		if !okh || !okw {
			continue
		}
		for _, name := range names {
			hc, okh := ht.Column(name)
			wc, okw := wt.Column(name)
			if !okh || !okw {
				continue
			}
			wc.Default = hc.Default
			wc.Attrs = slices.DeleteFunc(wc.Attrs, func(a schema.Attr) bool { _, is := a.(*schema.GeneratedExpr); return is })
			for _, a := range hc.Attrs {
				if g, is := a.(*schema.GeneratedExpr); is {
					wc.Attrs = append(wc.Attrs, g)
				}
			}
		}
	}
}

// exprChange is a generated column of the declaration whose expression is not the one the database holds: expr is the declared one, plain
// says the database's column has none (PostgreSQL cannot make an existing column generated).
type exprChange struct {
	table, column, expr string
	plain               bool
}

// exprChanges finds each generated column of want (a GeneratedAs field) that have holds with another expression or with none, and gives the
// want column the expression have holds: Atlas cannot change an expression (it errors), so the change is z0's own statement (setExpression)
// or, at the start, a difference it reports.
func exprChanges(have, want *schema.Schema) []exprChange {
	var out []exprChange
	for _, wt := range want.Tables {
		ht, ok := have.Table(wt.Name)
		if !ok {
			continue
		}
		for _, wc := range wt.Columns {
			hc, ok := ht.Column(wc.Name)
			w, h := generatedExpr(wc), generatedExpr(hc)
			if !ok || w == nil || h != nil && h.Expr == w.Expr {
				continue
			}
			out = append(out, exprChange{wt.Name, wc.Name, w.Expr, h == nil})
			wc.Attrs = slices.DeleteFunc(wc.Attrs, func(a schema.Attr) bool { _, is := a.(*schema.GeneratedExpr); return is })
			if h != nil {
				wc.Attrs = append(wc.Attrs, h)
			}
		}
	}
	return out
}

// generatedExpr is the generated expression of c, nil for none (or no column).
func generatedExpr(c *schema.Column) *schema.GeneratedExpr {
	if c == nil {
		return nil
	}
	for _, a := range c.Attrs {
		if g, ok := a.(*schema.GeneratedExpr); ok {
			return g
		}
	}
	return nil
}

// setExpression is the change of the expression of a generated column, which Atlas does not plan: PlanChanges writes it as ALTER COLUMN ...
// SET EXPRESSION (PostgreSQL 17 and later), after Atlas's own statements.
type setExpression struct {
	schema.Change // none: Atlas never sees it
	exprChange
}

// statement is the SET EXPRESSION of c.
// ponytail: PostgreSQL rewrites the table under an ACCESS EXCLUSIVE lock to recompute the column: a big table is locked while it runs.
func (c setExpression) statement() *migrate.Change {
	return &migrate.Change{
		Cmd:     fmt.Sprintf("ALTER TABLE %q ALTER COLUMN %q SET EXPRESSION AS (%s)", c.table, c.column, c.expr),
		Comment: fmt.Sprintf("set the expression of the generated column %q.%q", c.table, c.column),
	}
}

// declared lists, by table, the generated columns ("c <name>") and the CHECKs ("k <name>") rs declares in the grammar (GeneratedAs, Check):
// the text z0 compiles, which normalize turns into PostgreSQL's print. A text written by hand (the checks of a Private table, of the files)
// is that print already, so an app that declares none probes nothing, and its drift check reads alone.
func declared(rs []model.Resource) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, r := range rs {
		for _, f := range r.Fields {
			for key, on := range map[string]bool{"c " + f.Name: f.GeneratedSQL != "", "k " + r.CheckName(f.Name): f.CheckSQL != ""} {
				if !on {
					continue
				}
				if out[r.Plural] == nil {
					out[r.Plural] = map[string]bool{}
				}
				out[r.Plural][key] = true
			}
		}
	}
	return out
}

// normalize writes into want the text PostgreSQL prints for each generated expression and each CHECK of own (declared), so that the text
// compare of Atlas (and of exprChanges) holds between the declaration and a database that holds it. It makes each table that has one in
// pg_temp, with the declared types, in a transaction of db that is rolled back: nothing outlives it, on the development database or the
// app's. An expression PostgreSQL refuses (not IMMUTABLE, of another type) is the error, naming the table.
func normalize(ctx context.Context, db *sql.DB, want *schema.Schema, own map[string]map[string]bool) error {
	for _, t := range want.Tables {
		var gens []*schema.Column
		for _, c := range t.Columns {
			if own[t.Name]["c "+c.Name] {
				gens = append(gens, c)
			}
		}
		var checks []*schema.Check
		for _, a := range t.Attrs {
			if c, ok := a.(*schema.Check); ok && own[t.Name]["k "+c.Name] {
				checks = append(checks, c)
			}
		}
		if len(gens)+len(checks) == 0 {
			continue
		}
		if err := normalizeTable(ctx, db, t, gens, checks); err != nil {
			return fmt.Errorf("the table %s: %w", t.Name, err)
		}
	}
	return nil
}

func normalizeTable(ctx context.Context, db *sql.DB, t *schema.Table, gens []*schema.Column, checks []*schema.Check) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	typ := func(c *schema.Column) (string, error) { return postgres.FormatType(c.Type.Type) }
	var cols []string
	for _, c := range t.Columns {
		if slices.Contains(gens, c) { // added below, with its expression
			continue
		}
		ct, err := typ(c)
		if err != nil {
			return err
		}
		cols = append(cols, pgx.Identifier{c.Name}.Sanitize()+" "+ct)
	}
	probe := "pg_temp." + probeTable
	stmts := []string{"CREATE TEMP TABLE " + probeTable + " (" + strings.Join(cols, ", ") + ")"}
	for _, c := range gens {
		ct, err := typ(c)
		if err != nil {
			return err
		}
		stmts = append(stmts, "ALTER TABLE "+probe+" ADD COLUMN "+pgx.Identifier{c.Name}.Sanitize()+" "+ct+" GENERATED ALWAYS AS ("+generatedExpr(c).Expr+") STORED")
	}
	for _, c := range checks {
		stmts = append(stmts, "ALTER TABLE "+probe+" ADD CONSTRAINT "+pgx.Identifier{c.Name}.Sanitize()+" CHECK ("+c.Expr+")")
	}
	for _, s := range stmts {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("PostgreSQL refuses %s: %w", s, err)
		}
	}
	printed := map[string]string{}
	rows, err := tx.QueryContext(ctx, `SELECT 'c ' || a.attname, pg_get_expr(d.adbin, d.adrelid) FROM pg_attrdef d JOIN pg_attribute a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
		WHERE d.adrelid = $1::regclass AND a.attgenerated = 's'
		UNION ALL SELECT 'k ' || conname, pg_get_expr(conbin, conrelid) FROM pg_constraint WHERE conrelid = $1::regclass AND contype = 'c'`, probe)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k, x string
		if err := rows.Scan(&k, &x); err != nil {
			return err
		}
		printed[k] = x
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range gens {
		generatedExpr(c).Expr = printed["c "+c.Name]
	}
	for _, c := range checks {
		c.Expr = printed["k "+c.Name]
	}
	return nil
}
