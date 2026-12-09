// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package migrate describes the database of the declarations as an Atlas realm
// and writes its DDL. It never connects to a database and never runs DDL: a
// person reads the text and the team's own tool applies it.
package migrate

import (
	"context"
	"slices"
	"strings"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"

	"github.com/agentum-cloud/z0/internal/model"
)

// Realm is the database of rs as Atlas sees it: the schema "public" with one
// table per resource (model.Resource.Table) and the table of the
// Idempotency-Keys, then the extra tables (the outbox of an app with a handler). It is what the diff, the check and
// the DDL start from.
func Realm(rs []model.Resource, extra ...model.Table) (*schema.Realm, error) {
	if err := model.ValidateAll(rs); err != nil {
		return nil, err
	}
	s := schema.New("public")
	byName := map[string]*schema.Table{}
	all := append(append(model.Tables(rs), model.KeysTable), extra...)
	for _, mt := range all {
		t, err := table(mt)
		if err != nil {
			return nil, err
		}
		byName[mt.Name] = t
		s.AddTables(t)
	}
	for _, mt := range all { // the keys point at tables that all exist now
		for _, fk := range mt.ForeignKeys {
			t, ref := byName[mt.Name], byName[fk.RefTable]
			k := schema.NewForeignKey(fk.Name).SetRefTable(ref).SetOnDelete(onDelete(fk)).SetOnUpdate(schema.NoAction)
			for _, name := range fk.Columns {
				col, _ := t.Column(name)
				k.AddColumns(col)
			}
			for _, name := range fk.RefColumns {
				col, _ := ref.Column(name)
				k.AddRefColumns(col)
			}
			t.AddForeignKeys(k)
		}
	}
	return schema.NewRealm(s), nil
}

func onDelete(fk model.ForeignKey) schema.ReferenceOption {
	if fk.Cascade {
		return schema.Cascade
	}
	return schema.NoAction
}

func table(mt model.Table) (*schema.Table, error) {
	t := schema.NewTable(mt.Name)
	cols := map[string]*schema.Column{}
	for _, c := range mt.Columns {
		typ, err := postgres.ParseType(c.Type)
		if err != nil {
			return nil, err
		}
		cols[c.Name] = schema.NewColumn(c.Name).SetType(typ).SetNull(c.Null)
		t.AddColumns(cols[c.Name])
	}
	pk := schema.NewPrimaryKey()
	for _, name := range mt.PrimaryKey {
		pk.AddColumns(cols[name])
	}
	t.SetPrimaryKey(pk)
	for _, ix := range mt.Indexes {
		i := schema.NewIndex(ix.Name).SetUnique(ix.Unique && !ix.Exclude)
		for _, name := range ix.Columns {
			i.AddColumns(cols[name])
		}
		if ix.Ops != "" { // the operator class of the one column: text_pattern_ops, for LIKE 'text%'
			for _, p := range i.Parts {
				p.AddAttrs(&postgres.IndexOpClass{Name: ix.Ops})
			}
		}
		if ix.Exclude { // EXCLUDE USING btree (a WITH =, b WITH =): the constraint that can be deferred
			i.AddAttrs(postgres.ExcludeConstraint(ix.Name))
			for _, p := range i.Parts {
				p.AddAttrs(&postgres.Operator{Name: "="})
			}
		}
		if ix.Live {
			i.AddAttrs(&postgres.IndexPredicate{P: "(" + model.LiveSQL + ")"})
		}
		if ix.Where != "" {
			i.AddAttrs(&postgres.IndexPredicate{P: ix.Where})
		}
		t.AddIndexes(i)
	}
	for _, c := range mt.Checks {
		t.AddChecks(schema.NewCheck().SetName(mt.Name + "_check").SetExpr(c))
	}
	return t, nil
}

// isExclude says the index is an exclusion constraint (what a deferred unique tuple is).
func isExclude(i *schema.Index) bool {
	for _, a := range i.Attrs {
		if c, ok := a.(*postgres.Constraint); ok && c.IsExclude() {
			return true
		}
	}
	return false
}

// deferred is what Atlas does not write: it plans EXCLUDE ... WHERE (...) with no DEFERRABLE (package mode has no field for it), and
// the predicate is the last thing of the clause, so the words follow it. Every exclusion z0 builds is a deferred unique tuple. Only the
// plan has it: the realm that a drift or a diff compares is the declaration, where the database's own text has none.
const deferred = " DEFERRABLE INITIALLY DEFERRED"

func deferExclusions(changes []schema.Change) {
	fix := func(i *schema.Index) {
		if !isExclude(i) {
			return
		}
		for _, a := range i.Attrs {
			if p, ok := a.(*postgres.IndexPredicate); ok && !strings.HasSuffix(p.P, deferred) {
				p.P += deferred
			}
		}
	}
	for _, c := range changes {
		switch c := c.(type) {
		case *schema.AddTable:
			for _, i := range c.T.Indexes {
				fix(i)
			}
		case *schema.ModifyTable:
			for _, m := range c.Changes {
				if a, ok := m.(*schema.AddIndex); ok {
					fix(a.I)
				}
			}
		}
	}
}

// isKeyIndex says i is the unique index that a composite key names: unique, built on all rows (no predicate), no exclusion.
func isKeyIndex(i *schema.Index) bool {
	if !i.Unique || isExclude(i) {
		return false
	}
	return !slices.ContainsFunc(i.Attrs, func(a schema.Attr) bool { p, ok := a.(*postgres.IndexPredicate); return ok && p.P != "" })
}

// keyIndexes are the names of the unique indexes that a composite key names, which the changes add to a table that exists and which they
// drop from it.
func keyIndexes(changes []schema.Change) (add, drop map[string]bool) {
	add, drop = map[string]bool{}, map[string]bool{}
	for _, c := range changes {
		if m, ok := c.(*schema.ModifyTable); ok {
			for _, mc := range m.Changes {
				switch mc := mc.(type) {
				case *schema.AddIndex:
					add[mc.I.Name] = isKeyIndex(mc.I)
				case *schema.DropIndex:
					drop[mc.I.Name] = isKeyIndex(mc.I)
				}
			}
		}
	}
	return add, drop
}

// keysInOrder moves, in a plan, the statements that add a key unique index of an existing table before every other statement, and those
// that drop one after every other: Atlas sorts the changes of two tables by the keys between them, which puts the drop of the index of
// a parent before the change of the child's key that needs it, and the child's new key before the parent's new index. The statement that
// adds a partition column (columnsFirst) goes before them all: a key unique names the column.
func keysInOrder(p *migrate.Plan, add, drop map[string]bool, part map[string]string) {
	rank := func(c *migrate.Change) int {
		for table, col := range part {
			if strings.HasPrefix(c.Cmd, `ALTER TABLE "`+table+`"`) && strings.Contains(c.Cmd, `ADD COLUMN "`+col+`"`) && !strings.Contains(c.Cmd, "CONSTRAINT") {
				return -1
			}
		}
		for name := range add {
			if add[name] && strings.HasPrefix(c.Cmd, "CREATE UNIQUE INDEX") && strings.Contains(c.Cmd, ` "`+name+`" `) {
				return 0
			}
		}
		for name := range drop {
			if drop[name] && strings.HasPrefix(c.Cmd, `DROP INDEX "`+name+`"`) {
				return 2
			}
		}
		return 1
	}
	slices.SortStableFunc(p.Changes, func(a, b *migrate.Change) int { return rank(a) - rank(b) })
}

// partitionColumns lists the partition column of each stored partitioned table of rs, by table.
func partitionColumns(rs []model.Resource) map[string]string {
	out := map[string]string{}
	for _, r := range rs {
		if col := r.PartitionColumn(); col != "" && !r.Unstored {
			out[r.Table().Name] = col
		}
	}
	return out
}

// columnsFirst is the expand step of turning partitioning on over a table that exists. The partition column is declared required, but a
// table with rows cannot take a required column that has no value, and the diff runs on a scratch database and cannot see the rows of
// the real one. So the column is added NULLABLE and alone, first in the plan (the keys and indexes that name it follow); the next diff,
// which finds it nullable where it is declared required, writes the contract (SET NOT NULL) as a file of its own, and the start check
// blocks while a NULL remains (ColumnNulls). The value of each existing row is the app's to fill between the two. A new table keeps the
// column NOT NULL. The keys of the table are only added (expandKeys, partition_contract.go).
func columnsFirst(changes []schema.Change, part map[string]string) []schema.Change {
	var first, rest []schema.Change
	for _, c := range changes {
		rest = append(rest, c)
		m, ok := c.(*schema.ModifyTable)
		if !ok {
			continue
		}
		var cols []schema.Change
		m.Changes = slices.DeleteFunc(m.Changes, func(mc schema.Change) bool {
			a, ok := mc.(*schema.AddColumn)
			if !ok || a.C.Name != part[m.T.Name] || a.C.Type.Null {
				return false
			}
			col, typ := *a.C, *a.C.Type
			typ.Null = true
			col.Type = &typ
			cols = append(cols, &schema.AddColumn{C: &col})
			return true
		})
		if len(cols) > 0 {
			first = append(first, &schema.ModifyTable{T: m.T, Changes: cols})
			expandKeys(m)
		}
	}
	return append(first, rest...)
}

// keysAfterTables moves the composite key of an edge from a table to itself (a tree) out of its CREATE TABLE into an ALTER TABLE after
// every table: the key names the unique index (partition column, id) of the table, which is built after the table, and Atlas writes such
// a key inline, which PostgreSQL refuses with no such unique index yet.
func keysAfterTables(changes []schema.Change) []schema.Change {
	out := slices.Clone(changes)
	for _, c := range changes {
		add, ok := c.(*schema.AddTable)
		if !ok {
			continue
		}
		var later []schema.Change
		add.T.ForeignKeys = slices.DeleteFunc(add.T.ForeignKeys, func(fk *schema.ForeignKey) bool {
			self := fk.RefTable == add.T && len(fk.Columns) > 1
			if self {
				later = append(later, &schema.AddForeignKey{F: fk})
			}
			return self
		})
		if len(later) > 0 {
			out = append(out, &schema.ModifyTable{T: add.T, Changes: later})
		}
	}
	return out
}

// DDL returns the statements that create the tables of rs in an empty
// database, planned by Atlas without one. The text is for a person to read and
// run with a migration tool; z0 never executes it.
//
// ponytail: only the first version of the tables (the change of a declaration is a diff against the database, made by the
// migration commands, not by DDL). No CHECK for the semantic types, whose one home is Go; add them when something else writes the table.
func DDL(rs []model.Resource, extra ...model.Table) (string, error) {
	realm, err := Realm(rs, extra...)
	if err != nil {
		return "", err
	}
	want := realm.Schemas[0]
	changes, err := postgres.DefaultDiff.SchemaDiff(schema.New("public"), want)
	if err != nil {
		return "", err
	}
	deferExclusions(changes)
	changes = keysAfterTables(changes)
	plan, err := postgres.DefaultPlan.PlanChanges(context.Background(), "", changes, func(o *migrate.PlanOptions) { // no "public". prefix, tables indented
		no := ""
		o.SchemaQualifier, o.Indent = &no, "  "
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("-- generated by z0\n")
	for _, c := range plan.Changes {
		b.WriteString("\n" + c.Cmd + ";\n")
	}
	return b.String(), nil
}
