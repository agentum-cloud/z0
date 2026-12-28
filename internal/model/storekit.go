// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
)

// Column is one column of a table, as data: its name, the PostgreSQL type
// (one of text, bigint, boolean, timestamptz, uuid, bytea, integer) and whether
// it may be NULL. A default is the table's (Table.Defaults).
type Column struct {
	Name, Type string
	Null       bool
}

// IsLive is true for a record that is not soft-deleted. Every Store and the
// engine read it here; LiveSQL says the same for a WHERE clause and an index predicate.
func IsLive(rec Record) bool { return rec["deleted_at"] == nil }

// LiveSQL is IsLive as SQL.
const LiveSQL = "deleted_at IS NULL"

// Index is an index of a table. Live says it holds only the rows that are not
// deleted (WHERE LiveSQL); the lists of the API skip deleted rows.
type Index struct {
	Name    string
	Columns []string
	Unique  bool
	Live    bool
	Where   string // a predicate as PostgreSQL prints it, for a partial index that is not Live
	// Exclude says the index is a constraint, EXCLUDE USING btree with = on each column, DEFERRABLE INITIALLY DEFERRED: a unique tuple
	// checked at COMMIT (an index cannot be deferred). It holds the same rows as a unique index of these columns and predicate.
	Exclude bool
	// Ops, not empty, makes the index a GIN index of that operator class over its one column: TextOps or JSONOps.
	Ops string
}

// The operator classes of the GIN indexes z0 makes. JSONOps answers column @> value on a jsonb column (the masks and the in_use check of an
// erase look for the references a stored body holds). TextOps, of the extension pg_trgm, answers column LIKE '%text%': it proposes the rows
// that hold the groups of three letters of the text, and each is checked again, so the answer is the same without it, only slower.
const (
	JSONOps = "jsonb_path_ops"
	TextOps = "gin_trgm_ops"
)

// Table is the one description of a table z0 needs: Realm in internal/migrate
// builds the DDL from it and a Store writes the same columns.
type Table struct {
	Name       string
	Columns    []Column
	PrimaryKey []string
	Indexes    []Index
	// ForeignKeys is set by Tables, which knows the table that a Ref field names.
	ForeignKeys []ForeignKey
	// Checks are the CHECK constraints of the table.
	Checks []Check
	// Defaults is the DEFAULT of a column by its name, as PostgreSQL prints it (gen_random_uuid()): the one native way to fill a column of the
	// rows that are there when it is added, and of an insert that does not name it (a statement of the store leaves such a column out).
	Defaults map[string]string
	// Generated is the expression of each STORED generated column, by its name (Field.GeneratedSQL): PostgreSQL computes the column from the
	// others of its row at every write, and no statement of the store names it.
	Generated map[string]string
}

// Check is one CHECK constraint: its name and its expression as PostgreSQL prints it (so a drift check compares equal).
type Check struct{ Name, Expr string }

// ForeignKey says that Column holds the id of a row of RefTable. It is the second line of defence: the engine checks a
// reference first and answers a client; a violation of the key means the law was broken.
type ForeignKey struct {
	Name, Column, RefTable string
	Cascade                bool // ON DELETE CASCADE instead of NO ACTION
}

// Tables is the Table of each resource of rs that is not Unstored and not ReadOnly (a view: OutboxView, written beside the table), with the foreign keys of its Ref fields.
func Tables(rs []Resource) []Table {
	plural := map[string]string{}
	for _, r := range rs {
		plural[r.Name] = r.Plural
	}
	rs = slices.DeleteFunc(slices.Clone(rs), func(r Resource) bool { return r.Unstored || r.ReadOnly })
	out := make([]Table, len(rs))
	for i, r := range rs {
		out[i] = r.Table()
		for _, f := range r.Fields {
			ref := plural[f.Target] // "" for a field that names no resource
			if f.Type == File {
				ref = FilesTable.Name
			}
			if ref != "" && (f.Type == Ref || f.Type == File) {
				out[i].ForeignKeys = append(out[i].ForeignKeys, ForeignKey{Name: indexName(r.Plural + "_" + f.Name + "_fkey"), Column: f.Name, RefTable: ref})
			}
		}
	}
	return out
}

// KeysTable is the table of the Idempotency-Keys. A Store reads and writes it
// with these column names.
var KeysTable = Table{
	Name: "z0_idempotency",
	Columns: []Column{
		{"actor", "text", false}, {"key", "text", false}, {"fingerprint", "bytea", false}, {"value", "bytea", false},
		{"created_at", "timestamptz", false},
	},
	PrimaryKey: []string{"actor", "key"},
	Indexes:    []Index{{Name: "z0_idempotency_created_at_idx", Columns: []string{"created_at"}}},
}

// FoldsTable is the mark of each GeneratedAs fold (Field.FoldFrom): the table, the column and the field the column holds the fold of. The
// database holds no other trace of which field a fold reads, so each start refolds every row of a column whose mark is missing or names
// another field, and then writes the mark (postgres BackfillFolds). It exists only in an app that declares a fold: Realm adds it, so a
// database without it blocks the start as a table missing.
var FoldsTable = Table{
	Name:       "z0_folds",
	Columns:    []Column{{"table", "text", false}, {"column", "text", false}, {"mark", "text", false}},
	PrimaryKey: []string{"table", "column"},
}

// HasFold says some resource of rs declares a GeneratedAs fold, so FoldsTable exists.
func HasFold(rs []Resource) bool {
	return slices.ContainsFunc(rs, func(r Resource) bool {
		return slices.ContainsFunc(r.Fields, func(f Field) bool { return f.FoldFrom != "" })
	})
}

// Columns lists the columns of r's table in order: system fields, the writers when r keeps them, then the
// fields of r. SQL, Values and FromValues agree with it.
func (r Resource) Columns() []Column {
	var cs []Column
	for _, sf := range SystemFields {
		cs = append(cs, Column{sf.Name, sf.typ, sf.null})
	}
	if r.Writers {
		cs = append(cs, Column{WritersField, "jsonb", true})
	}
	for _, f := range r.Fields {
		cs = append(cs, Column{f.Name, columnType(f), f.Optional})
	}
	for _, f := range r.searchFields() { // the folded text, last: a store writes it and never reads it into a record. Always NULL-able: a
		// column added to a table that has rows cannot be NOT NULL, and the rows it finds NULL are the ones the start backfills.
		cs = append(cs, Column{f.Name + FoldSuffix, "text", true})
	}
	return cs
}

// columnType is the PostgreSQL type of the column of f: text for a sealed field, whatever its type (the column holds the seal of its value).
func columnType(f Field) string {
	if f.Sealed() {
		return "text"
	}
	if sql := Types[f.Type].Sql; sql != nil {
		return sql(f)
	}
	return Types[f.Type].SqlType
}

// Table is the table of r, named by its plural. The indexes serve the lists the
// API allows: the default order, the built-in updated_at sort, and what each
// field declares; they skip deleted rows, but for the full index of each self edge. The name of an index is the table and
// its columns and "_idx", or for a unique index the table, the field and "_key"
// (as PostgreSQL would name them), cut and hashed to 63 bytes. The table of a Private resource has privateRules too, and its uniques hold
// every row.
//
// ponytail: a list with include_deleted does not use these indexes; add partial indexes for it when such a list is slow in a service.
func (r Resource) Table() Table {
	t := Table{Name: r.Plural, Columns: r.Columns(), PrimaryKey: []string{"id"}}
	for _, u := range r.UniqueIndexes() {
		ix := Index{Name: u.Name, Columns: u.Columns, Unique: true, Live: !r.Private, Exclude: u.Deferred}
		switch {
		case u.Where != "" && r.Private:
			ix.Where = u.Where
		case u.Where != "": // the predicate of the tuple, then the live one, as PostgreSQL prints the two
			ix.Live, ix.Where = false, "("+u.Where+" AND ("+LiveSQL+"))"
		}
		t.Indexes = append(t.Indexes, ix)
	}
	if r.Private {
		t.Defaults, t.Checks = r.privateRules()
	}
	for _, f := range r.Fields { // what the declaration asks of the database itself, compiled by the root (z0.GeneratedAs, z0.Check)
		if f.GeneratedSQL != "" {
			if t.Generated == nil {
				t.Generated = map[string]string{}
			}
			t.Generated[f.Name] = f.GeneratedSQL
		}
		if f.Sealed() {
			t.Checks = append(t.Checks, r.SealedCheck(f.Name))
		}
		if f.CheckSQL != "" {
			t.Checks = append(t.Checks, Check{r.CheckName(f.Name), f.CheckSQL})
		}
	}
	index := func(cols ...string) {
		t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + strings.Join(cols, "_") + "_idx"), Columns: cols, Live: true})
	}
	t.Indexes = append(t.Indexes, r.Partials...)
	for _, name := range r.Contains {
		t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + name + "_contains_idx"), Columns: []string{name}, Ops: JSONOps})
	}
	index("created_at", "id")
	index("updated_at", "id")
	for _, f := range r.Fields {
		if f.Sort {
			index(f.Name, "id") // ORDER BY name, id and the keyset after it
		}
		if f.Filter && !f.Unique && !Types[f.Type].Unindexed { // the unique index answers name = x
			index(f.Name, "created_at", "id") // name = x, in the default order
		}
		if f.Search { // fold LIKE '%text%', over the live rows the list reads. The name is not that of the btree an older release made
			// (_fold_idx): a new index is built CONCURRENTLY, and an index changed under its name is not.
			t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + f.Name + FoldSuffix + "_trgm_idx"), Columns: []string{f.Name + FoldSuffix}, Live: true, Ops: TextOps})
		}
		if f.Type == Ref && f.Target == r.Name { // a walk down and the depth check of a write read deleted rows too: a full index
			t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + f.Name + "_idx"), Columns: []string{f.Name}})
		}
	}
	for _, p := range r.Plain {
		index(r.columnsOf(p)...)
	}
	// a join resource's walk and its depth check at write read the live links by either edge of a unique pair of two edges to one
	// resource; the unique index leads with one only
	for _, u := range r.Uniques {
		child, parent, ok := r.JoinPair(u.Names)
		for _, col := range []string{child, parent} {
			if ok && !slices.ContainsFunc(t.Indexes, func(i Index) bool { return i.Columns[0] == col }) {
				index(col)
			}
		}
	}
	return t
}

// privateRules are what the table of a Private resource holds in the database, since its module's SQL writes it and no engine write checks
// a row of it: the defaults of the system columns (a fresh UUID v4 id, version 1, created_at and updated_at now()) and of each field with a
// constant Default, and a CHECK for each field with a Pattern (anchored, as the engine's) or an Enum. Its uniques hold every row, a deleted one
// included (Table): the module reads its deleted rows by them (a revoked token is still found by its digest), and none comes back.
func (r Resource) privateRules() (map[string]string, []Check) {
	defaults := map[string]string{"id": "gen_random_uuid()", "version": "1", "created_at": "now()", "updated_at": "now()"}
	lit := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'::text" }
	var checks []Check
	for _, f := range r.Fields {
		switch d := DefaultValue(f).(type) {
		case string:
			defaults[f.Name] = lit(d)
		case bool:
			defaults[f.Name] = strconv.FormatBool(d)
		case json.Number:
			defaults[f.Name] = string(d)
		}
		name := r.CheckName(f.Name)
		switch {
		case f.Sealed(): // the column holds a seal, which no rule of the value is asked of (SealedCheck)
		case f.Pattern != "":
			checks = append(checks, Check{name, "(" + f.Name + " ~ " + lit(AnchoredPattern(f.Pattern)) + ")"})
		case f.Enum != nil:
			vs := make([]string, len(f.Enum))
			for i, v := range f.Enum {
				vs[i] = lit(v)
			}
			checks = append(checks, Check{name, "(" + f.Name + " = ANY (ARRAY[" + strings.Join(vs, ", ") + "]))"})
		}
	}
	return defaults, checks
}

// CheckName is the name of the CHECK constraint of the field of r: of its Check, or of the Pattern or the Enum of a Private resource's field.
func (r Resource) CheckName(field string) string { return indexName(r.Plural + "_" + field + "_check") }

// JoinPair is the child and the parent field of a unique pair u of two edges to one resource: a join resource.
func (r Resource) JoinPair(u []string) (child, parent string, ok bool) {
	if len(u) != 2 {
		return "", "", false
	}
	c, okc := r.Member(u[0])
	p, okp := r.Member(u[1])
	if !okc || !okp || c.Type != Ref || p.Type != Ref || c.Target != p.Target {
		return "", "", false
	}
	return c.Name, p.Name, true
}

// Values converts rec to one value per column of Columns, nil for NULL.
// Times become time.Time, integers int64 and the id [16]byte.
func (r Resource) Values(rec Record) []any {
	var out []any
	put := func(name string, c codec) {
		if v := rec[name]; v != nil {
			out = append(out, c.enc(v))
		} else {
			out = append(out, nil)
		}
	}
	for _, sf := range SystemFields {
		put(sf.Name, sf.codec)
	}
	if r.Writers {
		put(WritersField, writersCodec)
	}
	fold, search := r.FoldOf(), r.SearchFoldOf()
	for _, f := range r.Fields {
		if f.FoldFrom == "" {
			put(f.Name, Types[f.Type].codec)
		} else if s, ok := rec[f.FoldFrom].(string); ok { // the fold z0 writes of its field, whatever the record holds of it
			out = append(out, fold(s))
		} else {
			out = append(out, nil)
		}
	}
	for _, f := range r.searchFields() { // the folded text of the value just written: the same write, so the same transaction
		if s, ok := rec[f.Name].(string); ok {
			out = append(out, search(s))
		} else {
			out = append(out, nil)
		}
	}
	return out
}

// FromValues is the inverse of Values; a NULL leaves its key out of the Record.
func (r Resource) FromValues(vals []any) Record {
	rec := Record{}
	i := 0
	take := func(name string, c codec) {
		if v := c.dec(vals[i]); v != nil {
			rec[name] = v
		}
		i++
	}
	for _, sf := range SystemFields {
		take(sf.Name, sf.codec)
	}
	if r.Writers {
		take(WritersField, writersCodec)
	}
	for _, f := range r.Fields {
		take(f.Name, Types[f.Type].codec)
		// the column's own text of a value may lack the form of the type (pgx gives a zero numeric without its scale)
		if fit := Types[f.Type].Fit; fit != nil {
			if s, ok := rec[f.Name].(string); ok {
				rec[f.Name] = fit(f, s)
			}
		}
	}
	return rec
}

// ColumnValue converts the Record form of a value of field (a declared field, or
// id, created_at, updated_at, created_by or updated_by) to the value of its column. ok is
// false when field is no such field or v is not a valid value of its type.
func (r Resource) ColumnValue(field string, v any) (col any, ok bool) {
	ft, _, found := r.fieldType(field)
	if !found {
		return nil, false
	}
	t := Types[ft]
	if !t.Check(v) {
		return nil, false
	}
	return t.codec.enc(v), true
}

// ColumnLiteral is ColumnValue of a value of type t that no field names, as an expression holds one.
func ColumnLiteral(t Type, v any) (col any, ok bool) {
	if !Types[t].Check(v) {
		return nil, false
	}
	return Types[t].codec.enc(v), true
}

// FromColumn is the Record form of a value a column of type t holds, as the driver reads it: the way back of ColumnLiteral.
func FromColumn(t Type, col any) any { return Types[t].codec.dec(col) }

// UniqueIndex is the partial unique index of a field with Unique, or of a tuple of Uniques. The name is the plural and the
// columns, cut and hashed to fit PostgreSQL's 63 bytes, so it does not change when fields are added or moved, and a Store finds the
// columns of a violated index by it.
type UniqueIndex struct {
	Name    string
	Columns []string
	// Field, In and Where: the tuple holds a value only while the column Field is null (In empty) or one of In ("" Field: always);
	// Where says it as PostgreSQL prints it, "" for none (the live predicate is added to it, not part of it).
	Field    string
	In       []string
	Where    string
	Deferred bool // checked at COMMIT
}

// predicate is the condition of u as PostgreSQL prints it in pg_get_expr: IS NULL, = 'v'::text for one value, = ANY (ARRAY[...]) for more.
func (r Resource) predicate(u Unique) (field, where string) {
	if u.Field == "" {
		return "", ""
	}
	col := r.columnsOf([]string{u.Field})[0]
	lit := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'::text" }
	switch len(u.In) {
	case 0:
		return col, "(" + col + " IS NULL)"
	case 1:
		return col, "(" + col + " = " + lit(u.In[0]) + ")"
	}
	vs := make([]string, len(u.In))
	for i, v := range u.In {
		vs[i] = lit(v)
	}
	return col, "(" + col + " = ANY (ARRAY[" + strings.Join(vs, ", ") + "]))"
}

// columnsOf is the columns of the names of a tuple: a field's name, or an edge's field.
func (r Resource) columnsOf(names []string) []string {
	cols := make([]string, len(names))
	for i, n := range names {
		cols[i] = n
		if f, ok := r.Member(n); ok {
			cols[i] = f.Name
		}
	}
	return cols
}

func (r Resource) UniqueIndexes() []UniqueIndex {
	var out []UniqueIndex
	add := func(u UniqueIndex) {
		same := func(o UniqueIndex) bool { // the same constraint in another order of its members
			return slices.Equal(slices.Sorted(slices.Values(o.Columns)), slices.Sorted(slices.Values(u.Columns))) && o.Where == u.Where && o.Deferred == u.Deferred
		}
		if !slices.ContainsFunc(out, same) {
			u.Name = indexName(r.Plural + "_" + strings.Join(u.Columns, "_") + "_key")
			out = append(out, u)
		}
	}
	for _, f := range r.Fields {
		if f.Unique {
			add(UniqueIndex{Columns: []string{f.Name}})
		}
	}
	for _, t := range r.Uniques {
		field, where := r.predicate(t)
		add(UniqueIndex{Columns: r.columnsOf(t.Names), Field: field, In: t.In, Where: where, Deferred: t.Deferred})
	}
	return out
}

// indexName keeps a name within 63 bytes; a longer one keeps its start and ends
// in a hash of the whole, so two long names stay different.
func indexName(name string) string {
	if len(name) <= 63 {
		return name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(name)) // a hash.Hash never fails to write
	return fmt.Sprintf("%s_%08x", name[:54], h.Sum32())
}
