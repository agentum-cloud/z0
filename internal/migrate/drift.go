// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
)

// Kind says what differs between a table of the database and its declaration.
type Kind string

const (
	TableMissing         Kind = "table is missing"
	ColumnMissing        Kind = "column is missing"
	ColumnExtra          Kind = "column is not declared"
	ColumnType           Kind = "column has another type"
	ColumnNotNull        Kind = "column is NOT NULL, declared to allow null"
	ColumnNullable       Kind = "column allows null, declared required"
	ColumnNulls          Kind = "column holds nulls, declared required"
	ColumnExtraRequired  Kind = "column is not declared and refuses null"
	UniqueMissing        Kind = "unique index is missing"
	IndexMissing         Kind = "index is missing"
	PartitionIndexGone   Kind = "table of a partition has no index that leads with the partition column"
	PartitionKeyDeferred Kind = "foreign key of the partition column is DEFERRABLE"
	IndexExtra           Kind = "index is not declared"
	ForeignKeyMissing    Kind = "foreign key is missing"
	ForeignKeyExtra      Kind = "foreign key is not declared"
	DifferenceOther      Kind = "differs"
	Encoding             Kind = "database encoding is not UTF8"
	TableHidden          Kind = "table is not the one the search_path finds"
)

// Blocking says the difference makes the application unsafe to start: the
// tables or columns it reads and writes are not there, are of another type,
// refuse a null it may write, lack the unique index that answers 409, hold nulls
// where a value is declared, have a column z0 never writes that refuses a null
// (every create would fail), or sit in a database that is not UTF8 (a Chinese
// value fails at write time). The rest only warns.
func (k Kind) Blocking() bool {
	switch k {
	case TableMissing, ColumnMissing, ColumnType, ColumnNotNull, ColumnNulls, ColumnExtraRequired, UniqueMissing, PartitionIndexGone, PartitionKeyDeferred, Encoding, TableHidden:
		return true
	}
	return false
}

// Unwaivable says the difference blocks the start even when the caller chose to go on: without the unique index two
// records may share a value that the API promises is unique; a table that the search_path hides answers every request 500.
func (k Kind) Unwaivable() bool { return k == UniqueMissing || k == TableHidden }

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
	have, err := drv.InspectSchema(ctx, "public", &schema.InspectOptions{Tables: names})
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
	out = append(out, partitionIndexes(have, rs)...)
	loose, err := deferredKeys(ctx, db, rs)
	if err != nil {
		return nil, err
	}
	out = append(out, loose...)
	part := partitionColumns(rs)
	unvalidated, err := unvalidatedNotNulls(ctx, db, part)
	if err != nil {
		return nil, err
	}
	out = append(out, unvalidated...)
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
			if part[d.Table] == d.Name {
				out[i].Text = fmt.Sprintf("column %q of table %q is the partition column and holds nulls, declared required: the rows that existed before partitioning was turned on have no partition (UPDATE %q SET %q to the id of the root record that owns each row, then apply the migration that makes it NOT NULL)", d.Name, d.Table, d.Table, d.Name)
			}
		}
	}
	return out, nil
}

// partitionIndexes finds the tables of a partitioned resource that have no valid index leading with the partition column, whatever it
// is called or what else it holds: a read of one partition (every read the judge makes of it) would scan the whole table. The default
// index of the edge, (column, created_at, id), is one; so is the unique of a key target, (column, id). A table that is not there is
// told as missing already.
func partitionIndexes(have *schema.Schema, rs []model.Resource) (out []Difference) {
	for _, r := range rs {
		col := r.PartitionColumn()
		if col == "" || r.Unstored {
			continue
		}
		name := r.Table().Name
		ht, ok := have.Table(name)
		if !ok || slices.ContainsFunc(ht.Indexes, func(i *schema.Index) bool { return len(i.Parts) > 0 && i.Parts[0].C != nil && i.Parts[0].C.Name == col }) {
			continue
		}
		out = append(out, Difference{Table: name, Name: col, Kind: PartitionIndexGone, Text: fmt.Sprintf("table %q has no index that leads with its partition column %q: every read of one partition would scan the whole table (create one: CREATE INDEX CONCURRENTLY ON %q (%q, created_at, id))", name, col, name, col)})
	}
	return out
}

// deferredKeys finds the DEFERRABLE foreign keys that include the partition column of a partitioned table: the composite key of an edge is
// checked at each statement (the engine's check and the database's agree only then), and a deferred one checks at COMMIT, so a row of
// another partition lives until then. Atlas does not read the deferral, so the catalogue is asked.
func deferredKeys(ctx context.Context, db *sql.DB, rs []model.Resource) (out []Difference, err error) {
	cols := map[string]string{}
	for _, r := range rs {
		if c := r.PartitionColumn(); c != "" && !r.Unstored {
			cols[r.Table().Name] = c
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT cl.relname, c.conname, (SELECT string_agg(a.attname::text, ',') FROM pg_attribute a WHERE a.attrelid = c.conrelid AND a.attnum = ANY(c.conkey))
		FROM pg_constraint c JOIN pg_class cl ON cl.oid = c.conrelid
		WHERE c.contype = 'f' AND c.condeferrable AND c.connamespace = 'public'::regnamespace ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, key string
		var on sql.NullString
		if err := rows.Scan(&table, &key, &on); err != nil {
			return nil, err
		}
		if col, ok := cols[table]; ok && slices.Contains(strings.Split(on.String, ","), col) {
			out = append(out, Difference{Table: table, Name: key, Kind: PartitionKeyDeferred, Text: fmt.Sprintf("the foreign key %q of table %q holds the partition column %q and is DEFERRABLE: a record of another partition would stand until the commit (make it NOT DEFERRABLE: ALTER TABLE %q ALTER CONSTRAINT %q NOT DEFERRABLE)", key, table, col, table, key)})
		}
	}
	return out, rows.Err()
}

// unvalidatedNotNulls finds the partition columns whose NOT NULL is NOT VALID, as a contract that stopped at its validation leaves it:
// PostgreSQL reads the column as required while rows may still lack the value, so the diff says nothing of it. Each is a ColumnNullable,
// which the caller turns into ColumnNulls when a row has no value.
func unvalidatedNotNulls(ctx context.Context, db *sql.DB, part map[string]string) (out []Difference, err error) {
	rows, err := db.QueryContext(ctx, `SELECT cl.relname, a.attname FROM pg_constraint c JOIN pg_class cl ON cl.oid = c.conrelid
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.contype = 'n' AND NOT c.convalidated AND c.connamespace = 'public'::regnamespace ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			return nil, err
		}
		if part[table] == col {
			out = append(out, Difference{Table: table, Name: col, Kind: ColumnNullable, Text: fmt.Sprintf("column %q of table %q has a NOT NULL that is not validated (apply the rest of the migration that makes it NOT NULL)", col, table)})
		}
	}
	return out, rows.Err()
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
		if len(out) == 0 {
			out = append(out, d(c.From.Name, DifferenceOther, "column %q of table %q differs", c.From.Name, table))
		}
		return out
	case *schema.AddIndex:
		if c.I.Unique || isExclude(c.I) {
			return []Difference{d(c.I.Name, UniqueMissing, "unique index %q of table %q is missing", c.I.Name, table)}
		}
		return []Difference{d(c.I.Name, IndexMissing, "index %q of table %q is missing", c.I.Name, table)}
	case *schema.AddForeignKey:
		return []Difference{d(c.F.Symbol, ForeignKeyMissing, "foreign key %q of table %q is missing: a reference to a record that is not there would be stored", c.F.Symbol, table)}
	case *schema.ModifyForeignKey: // a plain key where the composite one of a partitioned edge is declared, or the reverse
		return []Difference{d(c.From.Symbol, ForeignKeyMissing, "foreign key %q of table %q is over (%s) referencing (%s), declared over (%s) referencing (%s)", c.From.Symbol, table, columnNames(c.From.Columns), columnNames(c.From.RefColumns), columnNames(c.To.Columns), columnNames(c.To.RefColumns))}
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

func columnNames(cs []*schema.Column) string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.Name
	}
	return strings.Join(names, ", ")
}

func typeOf(c *schema.Column) string {
	if s, err := postgres.FormatType(c.Type.Type); err == nil {
		return s
	}
	return c.Type.Raw
}
