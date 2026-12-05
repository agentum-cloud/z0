// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
)

// MaxDocument is the largest table, in bytes: one compile, one cache entry.
const MaxDocument = 256 << 10

// MaxRows is the most rows of a table. A table over it is refused when it is saved.
const MaxRows = 64

const (
	allow, deny = "allow", "deny"
	keyForm     = `^[a-z][a-z0-9_-]{0,63}$`
)

var keyRe = regexp.MustCompile(keyForm)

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

// The hit policies of a decision table: the first row that matches, or the output value that ranks first.
const (
	hitFirst    = "FIRST"
	hitPriority = "PRIORITY"
)

// A decisionTable is the table JSON of a decision version. For a permission table (Resource set) the rows are those of [Table];
// for a value table Then is unused and Values holds what row i gives.
type decisionTable struct {
	Table
	Hit     string
	Params  map[string]string // the inputs the caller gives, by name, with their type; Inputs holds a zero literal in their place
	Outputs []output          // of a value table
	Default map[string]any    // of a value table; nil: none
	Values  []map[string]any
}

// An output of a value table: a type, or the closed list of values a PRIORITY table ranks, first first.
type output struct {
	Name, Type string
	Values     []string
}

// zeros are the types a caller input or an output has, each with the literal that stands for one in the check.
var zeros = map[string]any{"int": 0, "decimal": 0, "string": "", "bool": false}

// checkDecisionTable reads the table JSON of a version of a decision and checks it against the catalogue: the permission table of
// resource, or with resource "" a value table. Every fault is in the *[Error].
func checkDecisionTable(cat Catalogue, resource string, data []byte) (decisionTable, error) {
	var f faults
	var t decisionTable
	if len(data) > MaxDocument {
		f.add("", FaultTooLong, "a table is at most %d bytes, this has %d", MaxDocument, len(data))
		return t, f.err()
	}
	root, bad := readTree(data)
	if bad != nil {
		return t, &Error{Faults: []Fault{*bad}}
	}
	o := object(&f, root, "")
	if o == nil {
		return t, f.err()
	}
	res := Resource{Name: "value table"}
	perm := resource != ""
	if perm {
		var ok bool
		if res, ok = cat[resource]; !ok {
			f.add("", FaultUnknownName, "the app has no resource %q", resource)
			return t, f.err()
		}
		t.Resource = resource
		t.Hit = o.enum("hit", true, hitPriority)
	} else {
		t.Hit = o.enum("hit", true, hitFirst, hitPriority)
	}
	readDecisionInputs(&f, o, &t, perm)
	if perm {
		t.FieldsOutput = readOutputs(&f, o)
		if dv, p, ok := o.get("default"); ok {
			if d := object(&f, dv, p); d != nil {
				d.enum("effect", true, deny)
				d.done()
			}
		}
	} else {
		readValueOutputs(&f, o, &t)
		if dv, p, ok := o.get("default"); ok {
			t.Default = readValues(&f, dv, p, t.Outputs)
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
		keys := map[string]bool{}
		for i, r := range rv.arr {
			rp := fmt.Sprintf("%s/%d", p, i)
			if perm {
				t.Rows = append(t.Rows, readRow(&f, r, rp, keys, t.FieldsOutput))
			} else {
				readValueRow(&f, r, rp, keys, &t)
			}
		}
	}
	o.done()
	if len(f) > 0 {
		return t, f.err()
	}
	checkTable(&f, cat, res, t.Table, "")
	if msg := boundsFault(res.Name, t.Table); msg != "" {
		f.add("/rows", FaultTooMany, "%s", msg)
	}
	return t, f.err()
}

// readDecisionInputs reads the inputs: {"name","value"} computed from data as core reads them, or in a value table {"name","type"}
// given by the caller, which is an input whose value is a literal.
func readDecisionInputs(f *faults, o *obj, t *decisionTable, perm bool) {
	v, p, ok := o.get("inputs")
	if !ok {
		return
	}
	if v.k != kArr {
		f.add(p, FaultWrongType, "an array is expected, not %s", v.k)
		return
	}
	list := []any{}
	for i, e := range v.arr {
		m, _ := e.any().(map[string]any)
		if _, typed := m["type"]; !typed {
			list = append(list, e.any())
			continue
		}
		eo := object(f, e, fmt.Sprintf("%s/%d", p, i))
		name := eo.str("name", true, 1, 63)
		typ := eo.enum("type", true, "int", "decimal", "string", "bool")
		eo.done()
		if perm {
			f.add(eo.ptr, FaultBadValue, "a permission table takes no input from the caller: a request has none to give")
		}
		if t.Params == nil {
			t.Params = map[string]string{}
		}
		t.Params[name] = typ
		list = append(list, map[string]any{"name": name, "value": zeros[typ]})
	}
	if len(list) == 0 {
		return
	}
	b, _ := json.Marshal(list) // a decoded value marshals
	in, err := condition.ParseInputs(b)
	if err != nil {
		conditionFaults(f, p, err)
		return
	}
	t.Inputs, _ = json.Marshal(in)
}

func readValueOutputs(f *faults, o *obj, t *decisionTable) {
	v, p, ok := o.get("outputs")
	if !ok || v.k != kArr || len(v.arr) == 0 || len(v.arr) > 16 {
		f.add(p, FaultBadValue, `"outputs" is a list of 1 to 16 outputs`)
		return
	}
	names := map[string]bool{}
	for i, e := range v.arr {
		eo := object(f, e, fmt.Sprintf("%s/%d", p, i))
		if eo == nil {
			continue
		}
		out := output{Name: eo.str("name", true, 1, 63)}
		if names[out.Name] {
			f.add(eo.ptr, FaultDuplicateKey, "the output %q is declared twice", out.Name)
		}
		names[out.Name] = true
		if values, has := eo.strs("values", false, 64, 63); has {
			out.Type, out.Values = "string", values
		} else {
			out.Type = eo.enum("type", true, "int", "decimal", "string", "bool")
		}
		eo.done()
		t.Outputs = append(t.Outputs, out)
	}
	// ponytail: PRIORITY ranks one output; DMN's ranking over several is for when a table needs it.
	if t.Hit == hitPriority && (len(t.Outputs) != 1 || len(t.Outputs[0].Values) == 0) {
		f.add(p, FaultBadValue, `a PRIORITY table has one output, with "values" in the order they rank`)
	}
}

// readValues reads what a row or the default gives: a literal of its kind for every output, and nothing else.
func readValues(f *faults, v jv, ptr string, outputs []output) map[string]any {
	o := object(f, v, ptr)
	if o == nil {
		return nil
	}
	got := map[string]any{}
	for _, out := range outputs {
		e, p, ok := o.get(out.Name)
		if !ok {
			f.add(p, FaultRequired, "a value for %q is required", out.Name)
			continue
		}
		fits := false
		switch out.Type {
		case "int":
			_, err := e.n.Int64()
			fits = e.k == kNum && err == nil
		case "decimal":
			fits = e.k == kNum
		case "bool":
			fits = e.k == kBool
		case "string":
			fits = e.k == kStr && (out.Values == nil || slices.Contains(out.Values, e.s))
		}
		if !fits {
			f.add(p, FaultBadValue, "no value of the output %q", out.Name)
		}
		got[out.Name] = e.any()
	}
	o.done()
	return got
}

func readValueRow(f *faults, v jv, ptr string, keys map[string]bool, t *decisionTable) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	r := Row{Key: key(o, f, keys)}
	if wv, p, ok := o.get("when"); ok {
		c, err := condition.ParseNode(wv.bytes())
		if err != nil {
			conditionFaults(f, p, err)
		} else {
			r.When, _ = c.MarshalJSON()
		}
	}
	var values map[string]any
	if tv, p, ok := o.get("then"); !ok {
		f.add(p, FaultRequired, `"then" is required`)
	} else {
		values = readValues(f, tv, p, t.Outputs)
	}
	o.done()
	t.Rows, t.Values = append(t.Rows, r), append(t.Values, values)
}
