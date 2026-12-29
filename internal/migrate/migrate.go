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
// Idempotency-Keys, then the extra tables (the outbox of an app with a handler) and the marks of the folds of an app that declares one
// (model.FoldsTable). It is what the diff, the check and
// the DDL start from.
func Realm(rs []model.Resource, extra ...model.Table) (*schema.Realm, error) {
	if err := model.ValidateAll(rs); err != nil {
		return nil, err
	}
	s := schema.New("public")
	byName := map[string]*schema.Table{}
	all := append(append(model.Tables(rs), model.KeysTable), extra...)
	if model.HasFold(rs) {
		all = append(all, model.FoldsTable)
	}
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
			t := byName[mt.Name]
			col, _ := t.Column(fk.Column)
			ref := byName[fk.RefTable]
			id, _ := ref.Column("id")
			t.AddForeignKeys(schema.NewForeignKey(fk.Name).AddColumns(col).SetRefTable(ref).AddRefColumns(id).SetOnDelete(onDelete(fk)).SetOnUpdate(schema.NoAction))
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
		if d := mt.Defaults[c.Name]; d != "" {
			cols[c.Name].SetDefault(&schema.RawExpr{X: d})
		}
		if x := mt.Generated[c.Name]; x != "" { // Atlas writes STORED (PostgreSQL 18's default is VIRTUAL, so never by hand)
			cols[c.Name].AddAttrs(&schema.GeneratedExpr{Expr: x, Type: "STORED"})
		}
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
		if ix.Ops != "" { // USING gin (col gin_trgm_ops) for LIKE '%text%', (col jsonb_path_ops) for col @> value
			i.AddAttrs(&postgres.IndexType{T: "GIN"})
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
		t.AddChecks(schema.NewCheck().SetName(c.Name).SetExpr(c.Expr))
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
	for _, i := range added(changes) {
		if !isExclude(i) {
			continue
		}
		for _, a := range i.Attrs {
			if p, ok := a.(*postgres.IndexPredicate); ok && !strings.HasSuffix(p.P, deferred) {
				p.P += deferred
			}
		}
	}
}

// added is the indexes that changes make: those of a new table, and those added to one that exists.
func added(changes []schema.Change) (out []*schema.Index) {
	for _, c := range changes {
		switch c := c.(type) {
		case *schema.AddTable:
			out = append(out, c.T.Indexes...)
		case *schema.ModifyTable:
			for _, m := range c.Changes {
				if a, ok := m.(*schema.AddIndex); ok {
					out = append(out, a.I)
				}
			}
		}
	}
	return out
}

// isTrigram says the index is one of the extension pg_trgm (model.TextOps).
func isTrigram(i *schema.Index) bool {
	return slices.ContainsFunc(i.Parts, func(p *schema.IndexPart) bool {
		return slices.ContainsFunc(p.Attrs, func(a schema.Attr) bool { o, ok := a.(*postgres.IndexOpClass); return ok && o.Name == model.TextOps })
	})
}

// trigram is the extension of the index of a Search field, which Atlas knows the operator class of and does not plan: the first statement of
// changes that make such an index, nil for others. The role that runs it needs CREATE on the database and no superuser (pg_trgm is a
// trusted extension), and nothing where an administrator made the extension before.
func trigram(changes []schema.Change) []*migrate.Change {
	if !slices.ContainsFunc(added(changes), isTrigram) {
		return nil
	}
	return []*migrate.Change{{Cmd: "CREATE EXTENSION IF NOT EXISTS pg_trgm", Comment: "create extension pg_trgm, for the index of a search"}}
}

// DDL returns the statements that create the tables of rs in an empty
// database, planned by Atlas without one. The text is for a person to read and
// run with a migration tool; z0 never executes it.
//
// ponytail: only the first version of the tables (the change of a declaration is a diff against the database, made by the
// migration commands, not by DDL). No CHECK for the semantic types, whose one home is Go; an app may declare one (z0.Check). The text of
// a generated expression and a CHECK is z0's, not PostgreSQL's print of it: the diff and the drift check read the print (normalize).
func DDL(rs []model.Resource, extra ...model.Table) (string, error) {
	realm, err := Realm(rs, extra...)
	if err != nil {
		return "", err
	}
	return render(realm.Schemas[0], slices.ContainsFunc(extra, func(t model.Table) bool { return t.Name == model.OutboxTable.Name }), false)
}
func render(want *schema.Schema, outbox, qualified bool) (string, error) {
	changes, err := postgres.DefaultDiff.SchemaDiff(schema.New("public"), want)
	if err != nil {
		return "", err
	}
	deferExclusions(changes)
	plan, err := postgres.DefaultPlan.PlanChanges(context.Background(), "", changes, func(o *migrate.PlanOptions) { // no "public". prefix, tables indented
		no := ""
		if qualified {
			no = "public"
		}
		o.SchemaQualifier, o.Indent = &no, "  "
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("-- generated by z0\n")
	for _, c := range slices.Concat(trigram(changes), plan.Changes) {
		b.WriteString("\n" + c.Cmd + ";\n")
	}
	if outbox { // the view of the outbox: Atlas plans tables only
		for _, c := range outboxRaw() {
			if qualified {
				c.Cmd = strings.NewReplacer("VIEW outbox_messages", `VIEW "public"."outbox_messages"`, "FROM z0_outbox", `FROM "public"."z0_outbox"`, "ON z0_outbox ", `ON "public"."z0_outbox" `, "FUNCTION z0_outbox_revision", `FUNCTION "public"."z0_outbox_revision"`).Replace(c.Cmd)
			}
			b.WriteString("\n" + c.Cmd + ";\n")
		}
	}
	return b.String(), nil
}
