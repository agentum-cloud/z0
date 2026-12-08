// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
)

// Column is one column of a table, as data: its name, the PostgreSQL type
// (one of text, bigint, boolean, timestamptz, uuid, bytea, integer) and whether
// it may be NULL. The tables carry no default, so there is no field for one.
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
	// Ops is the operator class of the index's one column, "" for the default: text_pattern_ops lets a btree answer LIKE 'prefix%'
	// whatever the collation of the database.
	Ops string
	// Key says the unique index is the target of a composite foreign key (partition column, id): it holds every row, deleted ones too,
	// because PostgreSQL accepts no partial index as the target of a key. It is a kind of its own: no 409 names it, and a start check
	// that wants the live predicate of a unique index does not apply to it.
	Key bool
}

// Partial is an index over the rows that satisfy a predicate. Where is the predicate as PostgreSQL prints it, Holds the same predicate on
// a record (the memory store enforces a unique one with it); a test keeps the two equal. A unique Partial is a conflict on its Columns
// (409 unique_conflict) for two live records that both satisfy it and hold one value of every column.
type Partial struct {
	Name    string
	Columns []string
	Unique  bool
	Where   string
	Holds   func(Record) bool
}

// Table is the one description of a table z0 needs: Realm in internal/migrate
// builds the DDL from it and a Store writes the same columns.
type Table struct {
	Name       string
	Columns    []Column
	PrimaryKey []string
	Indexes    []Index
	// ForeignKeys is set by Tables, which knows the table that a Ref field names.
	ForeignKeys []ForeignKey
	// Checks are CHECK constraints, each as PostgreSQL prints the expression (so a drift check compares equal); the name is the table's, a dash and the index.
	Checks []string
}

// ForeignKey says that Columns hold the key RefColumns of a row of RefTable: the id alone, or for an edge between two partitioned
// resources the partition column and the id, so the database itself refuses a record that names a parent of another partition. It is
// the second line of defence: the engine checks a reference first and answers a client; a violation of the key means the law was broken.
type ForeignKey struct {
	Name       string
	Columns    []string
	RefTable   string
	RefColumns []string
	Cascade    bool // ON DELETE CASCADE instead of NO ACTION
}

// Tables is the Table of each resource of rs that is not Unstored, with the foreign keys of its Ref fields. An edge from a partitioned
// resource to another partitioned resource has the composite key (partition column, edge column) over (partition column, id), which
// replaces the plain key on the edge column (it implies it); the target gets the Key index that PostgreSQL needs for it, and only then.
// An edge to the root, which has no partition column, keeps its plain key.
func Tables(rs []Resource) []Table {
	plural, column := map[string]string{}, map[string]string{}
	for _, r := range rs {
		plural[r.Name], column[r.Name] = r.Plural, r.PartitionColumn()
	}
	rs = slices.DeleteFunc(slices.Clone(rs), func(r Resource) bool { return r.Unstored })
	out := make([]Table, len(rs))
	at := map[string]int{}
	keyed := map[string]bool{}
	for i, r := range rs {
		out[i], at[r.Name] = r.Table(), i
		for _, f := range r.Fields {
			ref := plural[f.Target] // "" for a field that names no resource
			if f.Type == File {
				ref = FilesTable.Name
			}
			if ref != "" && (f.Type == Ref || f.Type == File) {
				fk := ForeignKey{Name: indexName(r.Plural + "_" + f.Name + "_fkey"), Columns: []string{f.Name}, RefTable: ref, RefColumns: []string{"id"}}
				if col := column[r.Name]; f.Type == Ref && col != "" && column[f.Target] == col {
					fk.Columns, fk.RefColumns = []string{col, f.Name}, []string{col, "id"}
					keyed[f.Target] = true
				}
				out[i].ForeignKeys = append(out[i].ForeignKeys, fk)
			}
		}
	}
	for _, r := range rs {
		if col := column[r.Name]; keyed[r.Name] {
			out[at[r.Name]].Indexes = append(out[at[r.Name]].Indexes, Index{Name: indexName(r.Plural + "_" + col + "_id_key"), Columns: []string{col, "id"}, Unique: true, Key: true})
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

// columnType is the PostgreSQL type of the column of f.
func columnType(f Field) string {
	if sql := Types[f.Type].Sql; sql != nil {
		return sql(f)
	}
	return Types[f.Type].SqlType
}

// Table is the table of r, named by its plural. The indexes serve the lists the
// API allows: the default order, the built-in updated_at sort, and what each
// field declares; they skip deleted rows, but for the full index of each self edge. The name of an index is the table and
// its columns and "_idx", or for a unique index the table, the field and "_key"
// (as PostgreSQL would name them), cut and hashed to 63 bytes.
//
// ponytail: a list with include_deleted does not use these indexes, but for a list of several partitions (below); add partial indexes for
// it when such a list is slow in a service.
func (r Resource) Table() Table {
	t := Table{Name: r.Plural, Columns: r.Columns(), PrimaryKey: []string{"id"}}
	for _, u := range r.UniqueIndexes() {
		ix := Index{Name: u.Name, Columns: u.Columns, Unique: true, Live: true, Exclude: u.Deferred}
		if u.Where != "" { // the predicate of the tuple, then the live one, as PostgreSQL prints the two
			ix.Live, ix.Where = false, "("+u.Where+" AND ("+LiveSQL+"))"
		}
		t.Indexes = append(t.Indexes, ix)
	}
	index := func(cols ...string) {
		t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + strings.Join(cols, "_") + "_idx"), Columns: cols, Live: true})
	}
	for _, p := range r.Partials {
		t.Indexes = append(t.Indexes, Index{Name: p.Name, Columns: p.Columns, Unique: p.Unique, Where: p.Where})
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
		if f.Search { // fold LIKE 'text%', over the live rows the list reads
			t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + f.Name + FoldSuffix + "_idx"), Columns: []string{f.Name + FoldSuffix}, Live: true, Ops: "text_pattern_ops"})
		}
		if f.Type == Ref && f.Target == r.Name { // a walk down and the depth check of a write read deleted rows too: a full index
			t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + f.Name + "_idx"), Columns: []string{f.Name}})
		}
	}
	if col := r.PartitionColumn(); col != "" { // a list of several partitions reads each one by its own index, in every order a list has
		sorts := []string{"created_at", "updated_at"}
		for _, f := range r.Fields {
			if f.Sort {
				sorts = append(sorts, f.Name)
			}
		}
		for _, s := range sorts {
			if !slices.ContainsFunc(t.Indexes, func(i Index) bool { return slices.Equal(i.Columns, []string{col, s, "id"}) }) {
				index(col, s, "id")
			}
			// the deleted rows of a partition, by the same order: a list of several partitions with include_deleted reads the live and the
			// deleted rows of each partition by its own index (the deleted rows are few, so the index is small)
			t.Indexes = append(t.Indexes, Index{Name: indexName(r.Plural + "_" + col + "_" + s + "_id_deleted_idx"), Columns: []string{col, s, "id"}, Where: "(deleted_at IS NOT NULL)"})
		}
	}
	for _, p := range r.Plain {
		index(r.columnsOf(p)...)
	}
	// a join resource's walk and its depth check at write read the live links by either edge of a unique pair of two edges to one
	// resource; the unique index leads with one only (15.B sec D1)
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
	for _, f := range r.Fields {
		put(f.Name, Types[f.Type].codec)
	}
	fold := r.FoldOf()
	for _, f := range r.searchFields() { // the folded text of the value just written: the same write, so the same transaction
		if s, ok := rec[f.Name].(string); ok {
			out = append(out, fold(s))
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

// UniqueIndexes are the unique constraints of r. On a partitioned resource each starts with the partition column, so a value is unique
// within a partition (two companies may each have an invoice number 1) and never across them (a clash would tell a company that another
// holds the value).
func (r Resource) UniqueIndexes() []UniqueIndex {
	var out []UniqueIndex
	part := r.PartitionColumn()
	add := func(u UniqueIndex) {
		if part != "" && !slices.Contains(u.Columns, part) {
			u.Columns = slices.Insert(slices.Clone(u.Columns), 0, part)
		}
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
