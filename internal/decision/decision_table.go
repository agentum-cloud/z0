// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// MaxRows is the most rows of a value table, refused over it when it is saved. A permission table has no row limit: its scope is bounded
// per action ([Plan.Worst]) and its document by [condition.MaxBytes].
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
		f.add(p, condition.FaultDuplicateKey, "the key %q is used twice here", k)
	}
	keys[k] = true
	return k
}

// The hit policies of a decision table: the first row that matches, or the output value that ranks first.
const (
	hitFirst    = "FIRST"
	hitPriority = "PRIORITY"
)

// A DecisionTable is the table JSON of a decision version. For a permission table (Resource set) the rows are those of [Table];
// for a value table Then is unused and Values holds what row i gives.
type DecisionTable struct {
	Table
	Hit     string
	Params  map[string]string // the inputs the caller gives, by name, with their type; Inputs holds a zero literal in their place
	Outputs []output          // of a value table
	Default map[string]any    // of a value table; nil: none
	Values  []map[string]any
	// Warnings are what the save says of a table it keeps (an uncorrelated read no index narrows); nil for none.
	Warnings []Warning
}

// An output of a value table: a type, or the closed list of values a PRIORITY table ranks, first first.
type output struct {
	Name, Type string
	Values     []string
}

// zeros are the types a caller input or an output has, each with the literal that stands for one in the check.
var zeros = map[string]any{"int": 0, "decimal": 0, "string": "", "bool": false}

// CheckDecisionTable reads the table JSON of a version of a decision and checks it against the catalogue: the permission table of
// resource, or with resource "" a value table. Every fault is in the *[condition.Error].
func CheckDecisionTable(cat App, resource string, data []byte) (DecisionTable, error) {
	var t DecisionTable
	if len(data) > condition.MaxBytes { // the largest table: one compile, one cache entry
		var f faults
		f.add("", FaultTooLong, "a table is at most %d bytes, this has %d", condition.MaxBytes, len(data))
		return t, f.err()
	}
	root, read, ok := condition.Read(data)
	f := faults(read)
	if !ok || len(f) > 0 {
		return t, f.err()
	}
	o := object(&f, root, "")
	if o == nil {
		return t, f.err()
	}
	res := model.Resource{Name: "value table"}
	perm := resource != ""
	if perm {
		var ok bool
		if res, ok = cat.Resources[resource]; !ok {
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
	} else if rv.Kind != condition.ArrayValue {
		f.add(p, condition.FaultWrongType, "an array is expected, not %s", rv.Kind)
	} else {
		if !perm && len(rv.Elems) > MaxRows {
			f.add(p, FaultTooMany, "at most %d rows are expected, not %d", MaxRows, len(rv.Elems))
		}
		keys := map[string]bool{}
		for i, r := range rv.Elems {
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
	if len(f) == 0 {
		t.Warnings = append(checkReads(&f, cat, t.Inputs, ""), checkNulls(cat, res, t.Table)...)
	}
	if !perm || len(f) > 0 {
		// ponytail: a value table is not counted at save: each of its rows is its own read of core, refused at run time past the bounds
		return t, f.err()
	}
	if msg := boundsFault(cat, res, t.Table); msg != "" {
		f.add("/rows", FaultTooMany, "%s", msg)
	}
	return t, f.err()
}

// readDecisionInputs reads the inputs: {"name","value"} computed from data as core reads them, or in a value table {"name","type"}
// given by the caller, which is an input whose value is a literal.
func readDecisionInputs(f *faults, o *obj, t *DecisionTable, perm bool) {
	v, p, ok := o.get("inputs")
	if !ok {
		return
	}
	if v.Kind != condition.ArrayValue {
		f.add(p, condition.FaultWrongType, "an array is expected, not %s", v.Kind)
		return
	}
	list := []any{}
	for i, e := range v.Elems {
		m, _ := anyOf(e).(map[string]any)
		if _, typed := m["type"]; !typed {
			list = append(list, anyOf(e))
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

func readValueOutputs(f *faults, o *obj, t *DecisionTable) {
	v, p, ok := o.get("outputs")
	if !ok || v.Kind != condition.ArrayValue || len(v.Elems) == 0 || len(v.Elems) > 16 {
		f.add(p, FaultBadValue, `"outputs" is a list of 1 to 16 outputs`)
		return
	}
	names := map[string]bool{}
	for i, e := range v.Elems {
		eo := object(f, e, fmt.Sprintf("%s/%d", p, i))
		if eo == nil {
			continue
		}
		out := output{Name: eo.str("name", true, 1, 63)}
		if names[out.Name] {
			f.add(eo.ptr, condition.FaultDuplicateKey, "the output %q is declared twice", out.Name)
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
func readValues(f *faults, v condition.JSON, ptr string, outputs []output) map[string]any {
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
			_, err := json.Number(e.Str).Int64()
			fits = e.Kind == condition.NumberValue && err == nil
		case "decimal":
			fits = e.Kind == condition.NumberValue
		case "bool":
			fits = e.Kind == condition.BoolValue
		case "string":
			fits = e.Kind == condition.StringValue && (out.Values == nil || slices.Contains(out.Values, e.Str))
		}
		if !fits {
			f.add(p, FaultBadValue, "no value of the output %q", out.Name)
		}
		got[out.Name] = anyOf(e)
	}
	o.done()
	return got
}

func readValueRow(f *faults, v condition.JSON, ptr string, keys map[string]bool, t *DecisionTable) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	r := Row{Key: key(o, f, keys)}
	if wv, p, ok := o.get("when"); ok {
		c, err := condition.ParseNode(bytesOf(wv))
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
