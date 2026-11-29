// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"ariga.io/atlas/schemahcl"
	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	_ "ariga.io/atlas/sql/postgres/postgrescheck" // registers the analyzers of PostgreSQL
	"ariga.io/atlas/sql/schema"
	"ariga.io/atlas/sql/sqlcheck"
	"ariga.io/atlas/sql/sqlclient"
	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
)

// Diagnostic is one finding of Lint, with the code Atlas gives it (DS103 drops
// a column, MF103 adds a NOT NULL column that has no default, and so on).
type Diagnostic struct {
	File string // the migration file
	Code string
	Text string
	Line int // the line of the statement in the file
}

// Lint analyzes the n latest migration files of cfg.Dir (all when n <= 0) the
// way `atlas migrate lint` does: the destructive, data-dependent, incompatible
// and constraint-drop analyzers of PostgreSQL, on the development database. A
// finding is no error: the caller decides what to do with it.
//
// ponytail: no SQL parser is given to the analyzers, so a NOT NULL column added
// after an UPDATE that fills it is still reported; the caller reads the text.
func Lint(ctx context.Context, cfg Config, n int) ([]Diagnostic, error) {
	ss, err := open(cfg)
	if err != nil {
		return nil, err
	}
	defer ss.close()
	dir, db, drv := ss.dir, ss.db, ss.drv
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	restore, err := drv.Snapshot(ctx)
	if _, ok := errors.AsType[*migrate.NotCleanError](err); ok {
		return nil, fmt.Errorf("the development database holds tables of its own (%w): use an empty one, it is replayed and wiped", err)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = restore(context.WithoutCancel(ctx)) }()
	azs, err := sqlcheck.AnalyzerFor(postgres.DriverName, &schemahcl.Resource{})
	if err != nil {
		return nil, err
	}
	var (
		out   []Diagnostic
		dev   = &sqlclient.Client{Name: postgres.DriverName, DB: db, Driver: drv}
		first int // the files before it only build the state
	)
	if n > 0 {
		first = max(len(files)-n, 0)
	}
	cur, err := inspect(ctx, drv)
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		stmts, err := migrate.FileStmtDecls(drv, f)
		if err != nil {
			return nil, err
		}
		sf := &sqlcheck.File{File: f, From: cur}
		for _, s := range stmts {
			if _, err := drv.ExecContext(ctx, s.Text); err != nil {
				return nil, fmt.Errorf("the migration file %s does not replay: %w", f.Name(), err)
			}
			if i < first {
				continue
			}
			next, err := inspect(ctx, drv)
			if err != nil {
				return nil, err
			}
			ch, err := drv.RealmDiff(cur, next)
			if err != nil {
				return nil, err
			}
			sf.Changes = append(sf.Changes, &sqlcheck.Change{Changes: ch, Stmt: s})
			cur = next
		}
		if i < first {
			if cur, err = inspect(ctx, drv); err != nil {
				return nil, err
			}
			continue
		}
		sf.To = cur
		for _, az := range azs {
			var reports []sqlcheck.Report
			p := &sqlcheck.Pass{File: sf, Dev: dev, Reporter: sqlcheck.ReportWriterFunc(func(r sqlcheck.Report) { reports = append(reports, r) })}
			// An analyzer that found something returns an error too, to make
			// Atlas's command exit non-zero; a lone error is a real failure.
			if err := az.Analyze(ctx, p); err != nil && len(reports) == 0 {
				return nil, err
			}
			for _, r := range reports {
				for _, d := range r.Diagnostics {
					out = append(out, Diagnostic{File: f.Name(), Code: d.Code, Text: d.Text, Line: 1 + bytes.Count(f.Bytes()[:min(d.Pos, len(f.Bytes()))], []byte("\n"))})
				}
			}
		}
	}
	return out, nil
}

func inspect(ctx context.Context, drv migrate.Driver) (*schema.Realm, error) {
	return drv.InspectRealm(ctx, &schema.InspectRealmOption{Schemas: []string{"public"}})
}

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
)

// Blocking says the difference makes the application unsafe to start: the
// tables or columns it reads and writes are not there, are of another type,
// refuse a null it may write, lack the unique index that answers 409, hold nulls
// where a value is declared, have a column z0 never writes that refuses a null
// (every create would fail), or sit in a database that is not UTF8 (a Chinese
// value fails at write time). The rest only warns.
func (k Kind) Blocking() bool {
	switch k {
	case TableMissing, ColumnMissing, ColumnType, ColumnNotNull, ColumnNulls, ColumnExtraRequired, UniqueMissing, Encoding, TableHidden:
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
	matchUniques(have, want)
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
			if !wi.Unique {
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
	return a.Unique && b.Unique && pred(a) == pred(b) && ca != nil && slices.Equal(ca, cb)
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
		if c.I.Unique {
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
