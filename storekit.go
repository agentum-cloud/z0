package z0

// Column is one PostgreSQL column of a resource's table; Def is what follows
// the name in CREATE TABLE.
type Column struct{ Name, Def string }

// Columns lists the columns of r's table in order: system fields, then the
// fields of r (a Money field takes two). SQL, Values and FromValues agree with it.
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
