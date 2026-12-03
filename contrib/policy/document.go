// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
)

// MaxDocument is the largest document, in bytes: one compile, one cache entry.
const MaxDocument = 256 << 10

// The bounds of a document. A document over one is refused when it is saved.
const (
	MaxColumns   = 12
	MaxRows      = 64
	MaxTables    = 8 // per resource
	MaxExists    = 2 // exists columns of one table
	MaxCases     = 200
	maxClassNeed = 16
)

// A Document is one version of a policy: the decision tables of the resources and the meta rows that say who may change the document.
// Schema is 1; every member the decoder does not know is refused, at any depth.
type Document struct {
	Schema int
	Tables []Table
	Meta   Meta
	// HighImpact are the keys of the settings a person must confirm (the Hook of the settings module proposes a change of one of them instead of
	// applying it): data of the version, a set of keys without qualifier. Absent or empty: no key is high impact under this version.
	HighImpact []string
	Cases      []Case
	// Templates is where the tables came from, when a template made them: the tables stay the truth and this only informs (see [TemplateDrift]).
	Templates []Provenance
}

// A Table decides one resource: its columns and its rows. A deny row wins over an allow row across every table of the resource; a
// request no row allows is denied.
type Table struct {
	Key, Title, Description string
	Resource                string
	Disabled                bool
	Mode                    string // "", "enforce" or "audit"
	Columns                 []Column
	Rows                    []Row
}

// A Column is one thing a row tests. Source is "$request" (Field action, anonymous, kind, token, scopes, at or writers), "$actor" (Field id,
// via or present), "record"
// (a field of the record) or "exists" (the records of a related resource, Field the Ref that names the record).
type Column struct{ Key, Title, Source, Field string }

// A Row holds when every cell of When holds (a column left out is any). Effect is "allow" or "deny"; Fields, on an allow row, are the
// only fields a patch may touch; Mode "audit", on a deny row, logs a would-deny and never decides.
type Row struct {
	Key, Title, Description string
	When                    []Cell // in the order written; the order decides nothing
	Effect                  string
	Fields                  []string
	HasFields               bool
	Disabled                bool
	Mode                    string
}

// Cell ops. Between is stored as written and compiled to gte and lte; Ne and NotIn are expanded at compile time over the closed
// domain of the column in the running catalogue; IncludesActor is the cell of the writers column; Has and Lacks are the cells of a set
// column ($request.scopes, $actor.via) and take one value.
const (
	OpEq, OpNe, OpIn, OpNotIn            = "eq", "ne", "in", "not_in"
	OpLt, OpLte, OpGt, OpGte             = "lt", "lte", "gt", "gte"
	OpBetween, OpIncludesActor, OpExists = "between", "includes_actor", "exists"
	OpHas, OpLacks                       = "has", "lacks"
	maxIn                                = 200
	allow, deny                          = "allow", "deny"
	enforce, audit                       = "enforce", "audit"
	srcRequest, srcActor                 = "$request", "$actor"
	srcRecord, srcExists                 = "record", "exists"
	moveForm                             = `^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`
	keyForm                              = `^[a-z][a-z0-9_-]{0,63}$`
	fieldForm                            = `^[a-z][a-z0-9_]{0,62}$`
)

var (
	keyRe   = regexp.MustCompile(keyForm)
	moveRe  = regexp.MustCompile(moveForm)
	fieldRe = regexp.MustCompile(fieldForm)
	relRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}\.[a-z][a-z0-9_]{0,62}$`)
)

// A Cell is a condition atom without its field: the operator and its value or values. Ptr is where it was written.
type Cell struct {
	Column string
	Op     string
	Vals   []Value           // one value, none for includes_actor and exists, two for between
	Where  []json.RawMessage // of exists: the conditions the related records satisfy, each {"field": ..., "eq": ...}
	Ptr    string
}

// A Value is a literal (a string, a number as written or a boolean), a reference ({"ref":"$actor.id"}) or an offset of the instant of the
// request ({"now":"-72h"}).
type Value struct {
	Lit      any // string, json.Number or bool; nil for a Ref or a Now
	Ref, Now string
}

func (v Value) json() []byte {
	switch {
	case v.Ref != "":
		b, _ := json.Marshal(map[string]string{"ref": v.Ref})
		return b
	case v.Now != "":
		b, _ := json.Marshal(map[string]string{"now": v.Now})
		return b
	}
	b, _ := json.Marshal(v.Lit)
	return b
}

// A Meta is the meta rows: who may decide a change of the document, and how. They are data like any row: the engine reads those of the
// version in force before a change to judge it, never those the change brings.
type Meta struct {
	Who        []string // the actors that may decide; nil: everyone; empty: no one
	Classes    map[string]ClassRule
	PersonOnly []string // the moves only a person makes ("policy.approve")
}

// Classes is the four classes of a change the server computes from the two documents, never from the request.
var Classes = []string{"ordinary", "narrows", "widens", "meta"}

// A ClassRule says how a change of one class is decided: Need distinct actors confirm it, Apart says none of them is its writer, and
// Moves are the moves that confirm it ("module.move").
type ClassRule struct {
	Need  int
	Apart bool
	Moves []string
}

// A Case is an example CI runs against the document: a request, and whether it is allowed.
type Case struct {
	Key, Title, Resource string
	Action, Kind, Actor  string
	Anonymous            bool
	Record               json.RawMessage
	Expect               string
}

// ParseDocument reads a document: JSON of at most 256 KB, "schema": 1, a member name nowhere twice, no member the format does not know
// at any depth, every bound of the format (columns, rows, tables, keys, lists as sets). Every fault is in the *[Error], each at its
// pointer. It does not look at the catalogue of the running app: see [Document.Validate].
func ParseDocument(data []byte) (Document, error) {
	var f faults
	if len(data) > MaxDocument {
		f.add("", FaultTooLong, "a document is at most %d bytes, this has %d", MaxDocument, len(data))
		return Document{}, f.err()
	}
	root, bad := readTree(data)
	if bad != nil {
		return Document{}, &Error{Faults: []Fault{*bad}}
	}
	var d Document
	o := object(&f, root, "")
	if o == nil {
		return d, f.err()
	}
	if v, p, ok := o.get("schema"); !ok {
		f.add(p, FaultRequired, `"schema" is required: this release reads schema 1`)
	} else if v.k != kNum || v.n.String() != "1" {
		f.add(p, FaultBadValue, "this release reads schema 1 only")
	}
	d.Schema = 1
	if v, p, ok := o.get("tables"); !ok {
		f.add(p, FaultRequired, `"tables" is required (it may be empty)`)
	} else if v.k != kArr {
		f.add(p, FaultWrongType, "an array is expected, not %s", v.k)
	} else {
		keys := map[string]bool{}
		for i, tv := range v.arr {
			d.Tables = append(d.Tables, readTable(&f, tv, fmt.Sprintf("%s/%d", p, i), keys))
		}
	}
	if v, p, ok := o.get("meta"); !ok {
		f.add(p, FaultRequired, `"meta" is required: a document without meta rows could never be changed`)
	} else {
		d.Meta = readMeta(&f, v, p)
	}
	d.HighImpact, _ = o.strs("high_impact", false, 200, 165)
	if v, p, ok := o.get("cases"); ok {
		d.Cases = readCases(&f, v, p)
	}
	if v, p, ok := o.get("templates"); ok {
		d.Templates = readTemplates(&f, v, p)
	}
	o.done()
	return d, f.err()
}

func readTable(f *faults, v jv, ptr string, keys map[string]bool) (t Table) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	t.Key = key(o, f, keys)
	t.Title = o.str("title", true, 1, 120)
	t.Description = o.str("description", false, 0, 500)
	t.Resource = o.str("resource", true, 1, 63)
	t.Disabled = o.boolean("disabled")
	t.Mode = o.enum("mode", false, enforce, audit)
	cols := map[string]string{}
	if cv, p, ok := o.get("columns"); !ok {
		f.add(p, FaultRequired, `"columns" is required`)
	} else if cv.k != kArr {
		f.add(p, FaultWrongType, "an array is expected, not %s", cv.k)
	} else {
		if len(cv.arr) > MaxColumns {
			f.add(p, FaultTooMany, "at most %d columns are expected, not %d", MaxColumns, len(cv.arr))
		}
		ck := map[string]bool{}
		exists := 0
		for i, c := range cv.arr {
			col := readColumn(f, c, fmt.Sprintf("%s/%d", p, i), ck)
			t.Columns = append(t.Columns, col)
			cols[col.Key] = col.Source
			if col.Source == srcExists {
				exists++
			}
		}
		if exists > MaxExists {
			f.add(p, FaultTooMany, "at most %d exists columns are expected, not %d", MaxExists, exists)
		}
	}
	if rv, p, ok := o.get("rows"); !ok {
		f.add(p, FaultRequired, `"rows" is required`)
	} else if rv.k != kArr {
		f.add(p, FaultWrongType, "an array is expected, not %s", rv.k)
	} else {
		if len(rv.arr) > MaxRows {
			f.add(p, FaultTooMany, "at most %d rows are expected, not %d", MaxRows, len(rv.arr))
		}
		rk := map[string]bool{}
		for i, r := range rv.arr {
			t.Rows = append(t.Rows, readRow(f, r, fmt.Sprintf("%s/%d", p, i), rk, cols))
		}
	}
	o.done()
	return t
}

// key reads the "key" member: a name of the form of keyRe, new among keys.
func key(o *obj, f *faults, keys map[string]bool) string {
	k := o.str("key", true, 1, 64)
	_, p, _ := o.get("key")
	switch {
	case k == "":
	case !keyRe.MatchString(k):
		f.add(p, FaultBadValue, "a key is a lower-case letter, then lower-case letters, digits, - and _, at most 64 in all")
	case keys[k]:
		f.add(p, FaultDuplicateKey, "the key %q is used twice here", k)
	}
	keys[k] = true
	return k
}

func readColumn(f *faults, v jv, ptr string, keys map[string]bool) (c Column) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	c.Key = key(o, f, keys)
	c.Title = o.str("title", true, 1, 120)
	c.Source = o.enum("source", true, srcRequest, srcActor, srcRecord, srcExists)
	c.Field = o.str("field", true, 1, 63)
	formOK := fieldRe.MatchString(c.Field) || c.Source == srcExists && relRe.MatchString(c.Field)
	if _, p, _ := o.get("field"); c.Field != "" && !formOK {
		f.add(p, FaultBadValue, "a field is lower-case letters, digits and _ (an exists column: resource.ref)")
	}
	o.done()
	return c
}

func readRow(f *faults, v jv, ptr string, keys map[string]bool, cols map[string]string) (r Row) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	r.Key = key(o, f, keys)
	r.Title = o.str("title", true, 1, 120)
	r.Description = o.str("description", false, 0, 500)
	r.Effect = o.enum("effect", true, allow, deny)
	r.Disabled = o.boolean("disabled")
	r.Mode = o.enum("mode", false, enforce, audit)
	r.Fields, r.HasFields = o.strs("fields", false, 64, 63)
	if r.HasFields && len(r.Fields) == 0 {
		_, p, _ := o.get("fields")
		f.add(p, FaultBadValue, `"fields" names at least one field (leave it out to allow every field)`)
	}
	if r.HasFields && r.Effect == deny {
		_, p, _ := o.get("fields")
		f.add(p, FaultBadValue, "only an allow row names fields")
	}
	if r.Mode == audit && r.Effect == allow {
		_, p, _ := o.get("mode")
		f.add(p, FaultBadValue, "only a deny row is audit")
	}
	if wv, p, ok := o.get("when"); !ok {
		f.add(p, FaultRequired, `"when" is required (an empty object matches every request)`)
	} else if wo := object(f, wv, p); wo != nil {
		for _, m := range wv.mem {
			wo.seen[m.name] = true
			if _, ok := cols[m.name]; !ok {
				f.add(p+"/"+esc(m.name), FaultUnknownName, "the table has no column %q", m.name)
			}
			r.When = append(r.When, readCell(f, m.name, m.v, p+"/"+esc(m.name)))
		}
	}
	o.done()
	return r
}

var cellOps = []string{OpEq, OpNe, OpIn, OpNotIn, OpLt, OpLte, OpGt, OpGte, OpBetween, OpIncludesActor, OpExists, OpHas, OpLacks}

func readCell(f *faults, col string, v jv, ptr string) Cell {
	c := Cell{Column: col, Ptr: ptr}
	if v.k != kObj {
		f.add(ptr, FaultWrongType, "a cell is an object like {\"eq\": 1}, not %s", v.k)
		return c
	}
	if len(v.mem) != 1 {
		f.add(ptr, FaultBadValue, "a cell has one operator, not %d", len(v.mem))
		return c
	}
	m := v.mem[0]
	mp := ptr + "/" + esc(m.name)
	if !slices.Contains(cellOps, m.name) {
		f.add(mp, FaultUnknown, "%q is no operator of a cell (%v)", m.name, cellOps)
		return c
	}
	c.Op = m.name
	switch c.Op {
	case OpIncludesActor:
		if m.v.k != kBool || !m.v.b {
			f.add(mp, FaultBadValue, `includes_actor is true`)
		}
	case OpExists:
		if m.v.k != kArr || len(m.v.arr) == 0 || len(m.v.arr) > 8 {
			f.add(mp, FaultBadValue, "exists is a list of 1 to 8 conditions of the related record")
			return c
		}
		for _, e := range m.v.arr {
			c.Where = append(c.Where, e.bytes())
		}
	case OpIn, OpNotIn, OpBetween:
		if m.v.k != kArr {
			f.add(mp, FaultWrongType, "an array is expected, not %s", m.v.k)
			return c
		}
		if lo, hi := 1, maxIn; c.Op == OpBetween {
			if len(m.v.arr) != 2 {
				f.add(mp, FaultBadValue, "between takes two values, the bounds, both inclusive")
				return c
			}
		} else if len(m.v.arr) < lo || len(m.v.arr) > hi {
			f.add(mp, FaultTooMany, "%d to %d values are expected, not %d", lo, hi, len(m.v.arr))
			return c
		}
		for i, e := range m.v.arr {
			c.Vals = append(c.Vals, readValue1(f, e, fmt.Sprintf("%s/%d", mp, i)))
		}
	default:
		c.Vals = []Value{readValue1(f, m.v, mp)}
	}
	return c
}

func readValue1(f *faults, v jv, ptr string) Value {
	switch v.k {
	case kStr:
		return Value{Lit: v.s}
	case kNum:
		return Value{Lit: v.n}
	case kBool:
		return Value{Lit: v.b}
	case kObj:
		o := object(f, v, ptr)
		if o == nil {
			return Value{}
		}
		var out Value
		if r, p, ok := o.get("ref"); ok {
			if r.k != kStr || r.s == "" {
				f.add(p, FaultWrongType, "a reference is a string like \"$actor.id\"")
			}
			out.Ref = r.s
		} else if n, p, ok := o.get("now"); ok {
			if n.k != kStr || n.s == "" {
				f.add(p, FaultWrongType, "an offset is a string like \"-72h\"")
			}
			out.Now = n.s
		} else {
			f.add(ptr, FaultRequired, `a value is a literal, {"ref": ...} or {"now": ...}`)
		}
		o.done()
		return out
	}
	f.add(ptr, FaultWrongType, "a value is a string, a number, a boolean, a reference or a now, not %s", v.k)
	return Value{}
}

func readMeta(f *faults, v jv, ptr string) (m Meta) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	m.Who, _ = o.strs("who", false, 1000, 255)
	m.PersonOnly, _ = o.strs("person_only", false, 64, 128)
	for _, mv := range m.PersonOnly {
		if !moveRe.MatchString(mv) {
			_, p, _ := o.get("person_only")
			f.add(p, FaultBadValue, "a move is module.move, like policy.approve: %q", mv)
		}
	}
	m.Classes = map[string]ClassRule{}
	cv, p, ok := o.get("classes")
	switch {
	case !ok:
		f.add(p, FaultRequired, `"classes" is required: the four classes %v each say how a change is decided`, Classes)
	default:
		if co := object(f, cv, p); co != nil {
			for _, name := range Classes {
				rv, rp, ok := co.get(name)
				if !ok {
					f.add(rp, FaultRequired, "the class %q is required: a class with no rule could never be decided", name)
					continue
				}
				m.Classes[name] = readClass(f, rv, rp)
			}
			co.done()
		}
	}
	o.done()
	return m
}

func readClass(f *faults, v jv, ptr string) (c ClassRule) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	c.Need = o.integer("need", true, 0, maxClassNeed)
	if _, p, ok := o.get("apart"); !ok {
		f.add(p, FaultRequired, `"apart" is required`)
	}
	c.Apart = o.boolean("apart")
	c.Moves, _ = o.strs("moves", true, 16, 128)
	for _, mv := range c.Moves {
		if !moveRe.MatchString(mv) {
			_, p, _ := o.get("moves")
			f.add(p, FaultBadValue, "a move is module.move, like policy.approve: %q", mv)
		}
	}
	o.done()
	return c
}

func readCases(f *faults, v jv, ptr string) (out []Case) {
	if v.k != kArr {
		f.add(ptr, FaultWrongType, "an array is expected, not %s", v.k)
		return nil
	}
	if len(v.arr) > MaxCases {
		f.add(ptr, FaultTooMany, "at most %d cases are expected, not %d", MaxCases, len(v.arr))
	}
	keys := map[string]bool{}
	for i, cv := range v.arr {
		p := fmt.Sprintf("%s/%d", ptr, i)
		o := object(f, cv, p)
		if o == nil {
			continue
		}
		var c Case
		c.Key = key(o, f, keys)
		c.Title = o.str("title", true, 1, 120)
		c.Resource = o.str("resource", true, 1, 63)
		c.Action = o.str("action", true, 1, 63)
		c.Kind = o.str("kind", false, 0, 16)
		c.Actor = o.str("actor", false, 0, 255)
		c.Anonymous = o.boolean("anonymous")
		c.Expect = o.enum("expect", true, allow, deny)
		if rv, rp, ok := o.get("record"); ok {
			if rv.k != kObj {
				f.add(rp, FaultWrongType, "an object is expected, not %s", rv.k)
			} else {
				c.Record = rv.bytes()
			}
		}
		o.done()
		out = append(out, c)
	}
	return out
}

// bytes is the JSON of a value (the members in the order written).
func (v jv) bytes() []byte {
	b, _ := json.Marshal(v.any())
	return b
}

func (v jv) any() any {
	switch v.k {
	case kObj:
		m := make(map[string]any, len(v.mem))
		for _, e := range v.mem {
			m[e.name] = e.v.any()
		}
		return m
	case kArr:
		a := make([]any, len(v.arr))
		for i, e := range v.arr {
			a[i] = e.any()
		}
		return a
	case kStr:
		return v.s
	case kNum:
		return v.n
	case kBool:
		return v.b
	}
	return nil
}
