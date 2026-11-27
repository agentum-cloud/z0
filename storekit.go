package z0

import (
	"fmt"
	"hash/fnv"
)

// Column is one PostgreSQL column of a resource's table; Def is what follows
// the name in CREATE TABLE.
type Column struct{ Name, Def string }

// Columns lists the columns of r's table in order: system fields, then the
// fields of r (a type may take several). SQL, Values and FromValues agree with it.
func (r Resource) Columns() []Column {
	var cs []Column
	for _, sf := range systemFields {
		cs = append(cs, Column{sf.name, sf.sql})
	}
	for _, f := range r.Fields {
		for _, c := range types[f.Type].columns {
			def := c.sqlType
			if f.Required {
				def += " NOT NULL"
			}
			cs = append(cs, Column{f.Name + c.suffix, def})
		}
	}
	return cs
}

// Values converts rec to one value per column of Columns, nil for NULL.
// Times become time.Time, integers int64 and the id [16]byte.
func (r Resource) Values(rec Record) []any {
	var out []any
	put := func(name string, c codec, n int) {
		if v := rec[name]; v != nil {
			out = append(out, c.enc(v)...)
		} else {
			out = append(out, make([]any, n)...)
		}
	}
	for _, sf := range systemFields {
		put(sf.name, sf.codec, 1)
	}
	for _, f := range r.Fields {
		t := types[f.Type]
		put(f.Name, t.codec, len(t.columns))
	}
	return out
}

// FromValues is the inverse of Values; a NULL leaves its key out of the Record.
func (r Resource) FromValues(vals []any) Record {
	rec := Record{}
	i := 0
	take := func(name string, c codec, n int) {
		if v := c.dec(vals[i : i+n]); v != nil {
			rec[name] = v
		}
		i += n
	}
	for _, sf := range systemFields {
		take(sf.name, sf.codec, 1)
	}
	for _, f := range r.Fields {
		t := types[f.Type]
		take(f.Name, t.codec, len(t.columns))
	}
	return rec
}

// ColumnValue converts the Record form of a value of field (a declared field of
// one column, or created_at or updated_at) to the value of its column. ok is
// false when field is no such field or v is not a valid value of its type.
func (r Resource) ColumnValue(field string, v any) (col any, ok bool) {
	t := types[Time]
	if field != "created_at" && field != "updated_at" {
		found := false
		for _, f := range r.Fields {
			if f.Name == field {
				t, found = types[f.Type], true
			}
		}
		if !found {
			return nil, false
		}
	}
	if len(t.columns) != 1 || !t.check(v) {
		return nil, false
	}
	return t.codec.enc(v)[0], true
}

// UniqueIndex is the partial unique index of a field with Unique. The name is
// the plural and the field, cut and hashed to fit PostgreSQL's 63 bytes, so it
// does not change when fields are added or moved, and a Store finds the field of
// a violated index by it.
type UniqueIndex struct{ Name, Field string }

func (r Resource) UniqueIndexes() []UniqueIndex {
	var out []UniqueIndex
	for _, f := range r.Fields {
		if f.Unique {
			out = append(out, UniqueIndex{indexName(r.Plural + "_" + f.Name + "_key"), f.Name})
		}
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
	h.Write([]byte(name))
	return fmt.Sprintf("%s_%08x", name[:54], h.Sum32())
}
