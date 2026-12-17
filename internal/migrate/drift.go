// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
)

// Kind says what differs between a table of the database and its declaration.
type Kind string

const (
	TableMissing        Kind = "table is missing"
	ColumnMissing       Kind = "column is missing"
	ColumnExtra         Kind = "column is not declared"
	ColumnType          Kind = "column has another type"
	ColumnNotNull       Kind = "column is NOT NULL, declared to allow null"
	ColumnNullable      Kind = "column allows null, declared required"
	ColumnNulls         Kind = "column holds nulls, declared required"
	ColumnExtraRequired Kind = "column is not declared and refuses null"
	UniqueMissing       Kind = "unique index is missing"
	IndexMissing        Kind = "index is missing"
	IndexExtra          Kind = "index is not declared"
	ForeignKeyMissing   Kind = "foreign key is missing"
	ForeignKeyExtra     Kind = "foreign key is not declared"
	DifferenceOther     Kind = "differs"
	Encoding            Kind = "database encoding is not UTF8"
	TableHidden         Kind = "table is not the one the search_path finds"
	SQLMissing          Kind = "a function or trigger of a plugin is missing or differs"
	CheckMissing        Kind = "check constraint is missing or differs"
	DefaultMissing      Kind = "column default is missing or differs"
	PrivateRuleMissing  Kind = "check constraint or default of a private table is missing or differs"
)

// Blocking says the difference makes the application unsafe to start: the
// tables or columns it reads and writes are not there, are of another type,
// refuse a null it may write, lack the unique index that answers 409, hold nulls
// where a value is declared, have a column z0 never writes that refuses a null
// (every create would fail), or sit in a database that is not UTF8 (a Chinese
// value fails at write time), or lack a CHECK or a default of a private table
// (no engine write validates its rows: the CHECK is the only rule, and a default
// fills what its writers leave out). The rest only warns.
func (k Kind) Blocking() bool {
	switch k {
	case TableMissing, ColumnMissing, ColumnType, ColumnNotNull, ColumnNulls, ColumnExtraRequired, UniqueMissing, Encoding, TableHidden, SQLMissing, PrivateRuleMissing:
		return true
	}
	return false
}

// Unwaivable says the difference blocks the start even when the caller chose to go on: without the unique index two
// records may share a value that the API promises is unique; a table that the search_path hides answers every request 500; a rule of a
// plugin's SQL that is missing or old is obeyed by no write.
func (k Kind) Unwaivable() bool { return k == UniqueMissing || k == TableHidden || k == SQLMissing }

// Difference is one finding of Drift. Name is the column or the index, empty
// for a table; Text says it in words.
type Difference struct {
	Table, Name string
	Kind        Kind
	Text        string
}

// Drift compares the tables of rs, the table of the Idempotency-Keys and the extra tables, in
// the schema "public" of db with their declarations and says what differs. It
// only reads and does not close db. A table the application owns and z0 does
// not declare is never looked at; a column or an index a table of z0 has beyond
// its declaration is reported.
func Drift(ctx context.Context, db *sql.DB, rs []model.Resource, extra ...model.Table) ([]Difference, error) {
	realm, err := Realm(rs, extra...)
	if err != nil {
		return nil, err
	}
	want := realm.Schemas[0]
	names := make([]string, len(want.Tables))
	for i, t := range want.Tables {
		names[i] = t.Name
	}
	drv, err := postgres.Open(db)
	if err != nil {
		return nil, err
	}
	have, err := inspectPublic(ctx, db, names)
	if err != nil {
		return nil, err
	}
	hidden, err := hiddenTables(ctx, db, have, names)
	if err != nil {
		return nil, err
	}
	if err := dropInvalid(ctx, db, have); err != nil {
		return nil, err
	}
	if err := dropNotDeferred(ctx, db, have, want); err != nil {
		return nil, err
	}
	matchUniques(have, want)
	matchGenerated(have, want, generatedColumns(rs))
	changes, err := drv.SchemaDiff(have, want)
	if err != nil {
		return nil, err
	}
	out := hidden
	var enc string
	if err := db.QueryRowContext(ctx, "SHOW server_encoding").Scan(&enc); err != nil {
		return nil, err
	}
	if enc != "UTF8" {
		out = append(out, Difference{Kind: Encoding, Text: fmt.Sprintf("the database encoding is %s, z0 needs UTF8", enc)})
	}
	private := map[string]bool{}
	for _, r := range rs {
		private[r.Plural] = r.Private
	}
	// Atlas reads a column of a domain as a user-defined type and shows no default of the domain.
	domains := map[string]bool{}
	rows, err := db.QueryContext(ctx, `SELECT typname FROM pg_type WHERE typtype = 'd' AND typdefault IS NOT NULL AND typnamespace = 'public'::regnamespace`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		domains[n] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range changes {
		switch c := c.(type) {
		case *schema.AddTable:
			out = append(out, Difference{Table: c.T.Name, Kind: TableMissing, Text: fmt.Sprintf("table %q is missing", c.T.Name)})
		case *schema.ModifyTable:
			for _, m := range c.Changes {
				out = append(out, driftOf(c.T.Name, m, domains)...)
			}
		default:
			out = append(out, Difference{Kind: DifferenceOther, Text: fmt.Sprintf("the schema differs: %T", c)})
		}
	}
	for i, d := range out { // a private table's CHECK and default are its only rule: no write of the engine validates its rows
		if (d.Kind == CheckMissing || d.Kind == DefaultMissing) && private[d.Table] {
			out[i].Kind = PrivateRuleMissing
		}
	}
	for i, d := range out { // a required column is a problem only when a row already lacks the value
		if d.Kind != ColumnNullable {
			continue
		}
		var nulls bool
		q := "SELECT EXISTS (SELECT 1 FROM " + pgx.Identifier{d.Table}.Sanitize() + " WHERE " + pgx.Identifier{d.Name}.Sanitize() + " IS NULL)"
		if err := db.QueryRowContext(ctx, q).Scan(&nulls); err != nil {
			return nil, err
		}
		if nulls {
			out[i].Kind = ColumnNulls
			out[i].Text = fmt.Sprintf("column %q of table %q holds nulls, declared required: a record read from it lacks the value (fill them, or declare the field Optional)", d.Name, d.Table)
		}
	}
	return out, nil
}

// inspectPublic reads the tables of "public" under the search_path "public" (pg_catalog implicit first): PostgreSQL prints a default
// (pg_get_expr) with the schema of a function that the session's search_path does not reach first, so a role whose search_path has
// a function now() of its own before pg_catalog would show every `now()` default as `pg_catalog.now()`, though the stored default
// is bound to pg_catalog's. The text of a default is the table's, not the session's; a default that is another one still differs.
// The SET is local to a transaction, so the connection goes back to the pool as it was (hiddenTables reads the session's own).
func inspectPublic(ctx context.Context, db *sql.DB, names []string) (*schema.Schema, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL search_path = public`); err != nil {
		return nil, err
	}
	drv, err := postgres.Open(tx)
	if err != nil {
		return nil, err
	}
	return drv.InspectSchema(ctx, "public", &schema.InspectOptions{Tables: names})
}

// hiddenTables finds the tables of "public" that the connection does not reach by their bare name: the store writes SQL
// with no schema, so a table of that name earlier in the search_path (or no "public" in it) is the one every request uses,
// while the check above has read "public".
func hiddenTables(ctx context.Context, db *sql.DB, have *schema.Schema, names []string) ([]Difference, error) {
	var out []Difference
	for _, name := range names {
		if _, ok := have.Table(name); !ok {
			continue
		}
		var nsp sql.NullString
		var path string
		err := db.QueryRowContext(ctx, `SELECT (SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.oid = to_regclass(quote_ident($1))), current_setting('search_path')`, name).Scan(&nsp, &path)
		if err != nil {
			return nil, err
		}
		if nsp.String == "public" {
			continue
		}
		where := "is not on the search_path"
		if nsp.Valid {
			where = fmt.Sprintf("resolves to the schema %q", nsp.String)
		}
		out = append(out, Difference{Table: name, Kind: TableHidden, Text: fmt.Sprintf("table %q %s (search_path is %q), while z0 uses the one in \"public\": every request would fail (drop the other table, or put public first: ALTER ROLE ... SET search_path = public)", name, where, path)})
	}
	return out, nil
}

// dropInvalid takes from have the indexes that PostgreSQL keeps but does not enforce: a CREATE UNIQUE INDEX CONCURRENTLY that failed
// leaves one (indisvalid or indisready false). They are no index of the table, so the declared one shows as missing.
func dropInvalid(ctx context.Context, db *sql.DB, have *schema.Schema) error {
	rows, err := db.QueryContext(ctx, `SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relnamespace = 'public'::regnamespace AND NOT (i.indisvalid AND i.indisready)`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	invalid := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		invalid[n] = true
	}
	for _, t := range have.Tables {
		t.Indexes = slices.DeleteFunc(t.Indexes, func(i *schema.Index) bool { return invalid[i.Name] })
	}
	return rows.Err()
}

// matchUniques makes the unique indexes of have meet those of want by what they enforce, not by name: a unique index over
// the declared columns (in any order, as the constraint is a set) with the declared predicate (the live one) is the declared one,
// whatever it is called, and gets the declared name here so the diff sees it; one of the declared name wins over another that
// enforces the same, which then shows as not declared. An index of the declared name that enforces something else (no predicate,
// other columns) is dropped from have, so the declared one shows as missing, which blocks.
func matchUniques(have, want *schema.Schema) {
	for _, wt := range want.Tables {
		ht, ok := have.Table(wt.Name)
		if !ok {
			continue
		}
		for _, wi := range wt.Indexes {
			if !wi.Unique && !isExclude(wi) {
				continue
			}
			ht.Indexes = slices.DeleteFunc(ht.Indexes, func(hi *schema.Index) bool { return hi.Name == wi.Name && !sameUnique(hi, wi) })
			if _, named := ht.Index(wi.Name); named {
				continue
			}
			for _, hi := range ht.Indexes {
				if sameUnique(hi, wi) {
					hi.Name = wi.Name
					break
				}
			}
		}
	}
}

// sameUnique says a and b are unique indexes over the same columns, whatever their order, with the same predicate.
func sameUnique(a, b *schema.Index) bool {
	pred := func(i *schema.Index) (p string) {
		for _, at := range i.Attrs {
			if ip, ok := at.(*postgres.IndexPredicate); ok {
				p = ip.P
			}
		}
		return p
	}
	cols := func(i *schema.Index) []string {
		var out []string
		for _, p := range i.Parts {
			if p.C == nil { // an expression
				return nil
			}
			out = append(out, p.C.Name)
		}
		slices.Sort(out)
		return out
	}
	ca, cb := cols(a), cols(b)
	// an exclusion constraint (a deferred tuple) enforces the same rows as a unique index, and is another thing: it is found only by one
	return (a.Unique && b.Unique || isExclude(a) && isExclude(b)) && pred(a) == pred(b) && ca != nil && slices.Equal(ca, cb)
}

// dropNotDeferred takes from have an exclusion constraint that is not DEFERRABLE INITIALLY DEFERRED when the declaration has a deferred
// tuple over its columns and predicate: Atlas does not read the deferral, and a constraint that checks at each write is not the one
// declared (a rotate that passes through a clash would fail), so the declared one shows as missing, which blocks.
func dropNotDeferred(ctx context.Context, db *sql.DB, have, want *schema.Schema) error {
	rows, err := db.QueryContext(ctx, `SELECT conname FROM pg_constraint WHERE contype = 'x' AND connamespace = 'public'::regnamespace
		AND NOT (condeferrable AND condeferred)`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	not := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		not[n] = true
	}
	for _, wt := range want.Tables {
		ht, ok := have.Table(wt.Name)
		if !ok {
			continue
		}
		ht.Indexes = slices.DeleteFunc(ht.Indexes, func(hi *schema.Index) bool {
			return not[hi.Name] && slices.ContainsFunc(wt.Indexes, func(wi *schema.Index) bool { return isExclude(wi) && sameUnique(hi, wi) })
		})
	}
	return rows.Err()
}

// fillsItself reports a column whose value the database supplies: serial (Atlas shows the sequence
// as the type, with no default), identity, generated, or of a domain that has a default (domains
// is the set of those, in "public").
func fillsItself(c *schema.Column, domains map[string]bool) bool {
	switch t := c.Type.Type.(type) {
	case *postgres.SerialType:
		return true
	case *postgres.UserDefinedType:
		if domains[t.T] {
			return true
		}
	}
	for _, a := range c.Attrs {
		switch a.(type) {
		case *postgres.Identity, *schema.GeneratedExpr:
			return true
		}
	}
	return false
}

// driftOf names one change of a table: from is the database, to the declaration.
func driftOf(table string, c schema.Change, domains map[string]bool) []Difference {
	d := func(name string, k Kind, f string, a ...any) Difference {
		return Difference{Table: table, Name: name, Kind: k, Text: fmt.Sprintf(f, a...)}
	}
	switch c := c.(type) {
	case *schema.AddColumn:
		return []Difference{d(c.C.Name, ColumnMissing, "column %q of table %q is missing", c.C.Name, table)}
	case *schema.DropColumn:
		if !c.C.Type.Null && c.C.Default == nil && !fillsItself(c.C, domains) { // z0 never writes it, so every create fails
			return []Difference{d(c.C.Name, ColumnExtraRequired, "column %q of table %q is not declared and is NOT NULL without a default: every create fails (drop the column, or declare the field)", c.C.Name, table)}
		}
		return []Difference{d(c.C.Name, ColumnExtra, "column %q of table %q is not declared", c.C.Name, table)}
	case *schema.ModifyColumn:
		var out []Difference
		if c.Change.Is(schema.ChangeType) {
			out = append(out, d(c.From.Name, ColumnType, "column %q of table %q differs: the type is %s, declared %s", c.From.Name, table, typeOf(c.From), typeOf(c.To)))
		}
		if c.Change.Is(schema.ChangeNull) {
			k := ColumnNullable // the database allows null, the declaration requires a value
			if c.To.Type.Null {
				k = ColumnNotNull
			}
			out = append(out, d(c.From.Name, k, "column %q of table %q differs: nullable is %t, declared %t", c.From.Name, table, c.From.Type.Null, c.To.Type.Null))
		}
		if c.Change.Is(schema.ChangeDefault) && c.To.Default != nil { // a default the declaration has and the database lacks or has otherwise
			out = append(out, d(c.From.Name, DefaultMissing, "column %q of table %q differs: its default is not the declared one", c.From.Name, table))
		}
		if len(out) == 0 {
			out = append(out, d(c.From.Name, DifferenceOther, "column %q of table %q differs", c.From.Name, table))
		}
		return out
	case *schema.AddCheck:
		return []Difference{d(c.C.Name, CheckMissing, "check %q of table %q is missing", c.C.Name, table)}
	case *schema.ModifyCheck:
		return []Difference{d(c.To.Name, CheckMissing, "check %q of table %q differs from the declared one", c.To.Name, table)}
	case *schema.AddIndex:
		if c.I.Unique || isExclude(c.I) {
			return []Difference{d(c.I.Name, UniqueMissing, "unique index %q of table %q is missing", c.I.Name, table)}
		}
		return []Difference{d(c.I.Name, IndexMissing, "index %q of table %q is missing", c.I.Name, table)}
	case *schema.AddForeignKey:
		return []Difference{d(c.F.Symbol, ForeignKeyMissing, "foreign key %q of table %q is missing: a reference to a record that is not there would be stored", c.F.Symbol, table)}
	case *schema.DropForeignKey:
		return []Difference{d(c.F.Symbol, ForeignKeyExtra, "foreign key %q of table %q is not declared", c.F.Symbol, table)}
	case *schema.DropIndex:
		return []Difference{d(c.I.Name, IndexExtra, "index %q of table %q is not declared", c.I.Name, table)}
	case *schema.ModifyIndex:
		if c.To.Unique && !c.From.Unique {
			return []Difference{d(c.From.Name, UniqueMissing, "index %q of table %q is not unique, declared unique", c.From.Name, table)}
		}
		return []Difference{d(c.From.Name, DifferenceOther, "index %q of table %q differs", c.From.Name, table)}
	}
	return []Difference{d("", DifferenceOther, "table %q differs: %T", table, c)}
}

func typeOf(c *schema.Column) string {
	if s, err := postgres.FormatType(c.Type.Type); err == nil {
		return s
	}
	return c.Type.Raw
}
