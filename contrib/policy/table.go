// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// A Table is the permission table of one resource: its named inputs and its rows. The hit policy is PRIORITY over the effects deny,
// allow: a deny row wins over an allow row across every table of the resource, and a request no row allows is denied. Its JSON is the
// decision table of the draft (hit, inputs, outputs, default, rows) beside "key" and "resource".
type Table struct {
	Key, Resource string
	Inputs        json.RawMessage // the ordered inputs, canonical; nil: none
	FieldsOutput  bool            // the outputs declare "fields"
	Rows          []Row
}

// A Row matches when its condition When is true (nil: every request) and gives Then. A deny row also matches when its condition cannot
// be judged (a NULL): closed by default.
type Row struct {
	Key  string
	When json.RawMessage // a [z0.Condition], canonical
	Then Then
}

// Then is what a row gives: Effect is "allow" or "deny". Fields, on an allow row, are the fields a patch may change: those of every
// allow row that matches are joined, and a row that matches without Fields (HasFields false) limits nothing.
type Then struct {
	Effect    string
	Fields    []string
	HasFields bool
}

func readTable(f *faults, v jv, ptr string, keys map[string]bool) (t Table) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	t.Key = key(o, f, keys)
	t.Resource = o.str("resource", true, 1, 63)
	o.enum("hit", true, "PRIORITY")
	if iv, p, ok := o.get("inputs"); ok {
		in, err := z0.ParseInputs(iv.bytes())
		if err != nil {
			conditionFaults(f, p, err)
		} else if len(in) > 0 {
			t.Inputs, _ = json.Marshal(in)
		}
	}
	t.FieldsOutput = readOutputs(f, o)
	if dv, p, ok := o.get("default"); ok {
		if d := object(f, dv, p); d != nil {
			d.enum("effect", true, deny)
			d.done()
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
			t.Rows = append(t.Rows, readRow(f, r, fmt.Sprintf("%s/%d", p, i), rk, t.FieldsOutput))
		}
	}
	o.done()
	return t
}

// readOutputs reads the two outputs a permission table has: effect, whose values are deny then allow, and optionally the list fields.
func readOutputs(f *faults, o *obj) (fields bool) {
	v, p, ok := o.get("outputs")
	if !ok {
		f.add(p, FaultRequired, `"outputs" is required`)
		return
	}
	const form = `the outputs of a permission table are {"name":"effect","values":["deny","allow"]} and optionally {"name":"fields","type":"list"}`
	if v.k != kArr || len(v.arr) < 1 || len(v.arr) > 2 {
		f.add(p, FaultBadValue, form)
		return
	}
	for i, e := range v.arr {
		eo := object(f, e, fmt.Sprintf("%s/%d", p, i))
		if eo == nil {
			continue
		}
		name := eo.str("name", true, 1, 63)
		if i == 0 {
			values, _ := eo.strs("values", true, 2, 8)
			if name != "effect" || !slices.Equal(values, []string{deny, allow}) {
				f.add(eo.ptr, FaultBadValue, form)
			}
		} else {
			if name != "fields" || eo.str("type", true, 1, 8) != "list" {
				f.add(eo.ptr, FaultBadValue, form)
			}
			fields = true
		}
		eo.done()
	}
	return fields
}

func readRow(f *faults, v jv, ptr string, keys map[string]bool, fieldsOutput bool) (r Row) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	r.Key = key(o, f, keys)
	if wv, p, ok := o.get("when"); ok {
		c, err := z0.ParseCondition(wv.bytes())
		if err != nil {
			conditionFaults(f, p, err)
		} else {
			r.When, _ = c.MarshalJSON()
		}
	}
	if tv, p, ok := o.get("then"); !ok {
		f.add(p, FaultRequired, `"then" is required`)
	} else if to := object(f, tv, p); to != nil {
		r.Then.Effect = to.enum("effect", true, allow, deny)
		r.Then.Fields, r.Then.HasFields = to.strs("fields", false, 64, 63)
		if r.Then.HasFields {
			_, fp, _ := to.get("fields")
			switch {
			case !fieldsOutput:
				f.add(fp, FaultUnknownName, `the table declares no output "fields"`)
			case len(r.Then.Fields) == 0:
				f.add(fp, FaultBadValue, `"fields" names at least one field (leave it out to allow every field)`)
			case r.Then.Effect == deny:
				f.add(fp, FaultBadValue, "only an allow row names fields")
			}
		}
		to.done()
	}
	o.done()
	return r
}

// conditionFaults adds the faults of the parser or the check of core, each under ptr.
func conditionFaults(f *faults, ptr string, err error) {
	var ce *z0.ConditionError
	if !errors.As(err, &ce) {
		f.add(ptr, FaultBadValue, "%v", err)
		return
	}
	for _, cf := range ce.Faults {
		code := FaultBadValue
		if cf.Code == "unknown_path" && strings.HasSuffix(cf.Field, "/field") { // a field name the declaration does not have
			code = FaultUnknownName
		}
		f.add(ptr, code, "%v at %s: %s", cf.Code, cf.Field, cf.Detail)
	}
}

// decoded is the JSON of a condition or of inputs as Go values, the numbers as written; nil for none.
func decoded(raw json.RawMessage) (v any) {
	if raw == nil {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil // canonical bytes of a parsed value
	}
	return v
}

// handlerRef is the name the reference $request.handler is bound under, NULL for a request through no handler: the atom's own field is "" then, so
// a deny row on one handler leaves a person alone, but a field compared with the reference matches nothing, never a stored "". No document names
// it ([checkDecl] leaves it out).
const handlerRef = "handler_ref"

// boundRefs rewrites the references to $request.handler of a condition or of inputs to [handlerRef]; whatever is parsed to be bound passes it.
func boundRefs(raw json.RawMessage) json.RawMessage {
	found := false
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if x["ref"] == "$request.handler" {
				x["ref"], found = "$request."+handlerRef, true
				return
			}
			for _, e := range x {
				walk(e)
			}
		}
	}
	v := decoded(raw)
	walk(v)
	if !found {
		return raw
	}
	b, _ := json.Marshal(v) // a decoded value marshals
	return b
}

// atoms calls fn for every atom of a decoded condition; a node that is neither an all nor an any is one.
func atoms(v any, fn func(atom map[string]any)) {
	n, _ := v.(map[string]any)
	if n == nil {
		return
	}
	for _, group := range []string{"all", "any"} {
		if kids, ok := n[group].([]any); ok {
			for _, k := range kids {
				atoms(k, fn)
			}
			return
		}
	}
	fn(n)
}

// operator is the operator and the value of an atom.
func operator(atom map[string]any) (string, any) {
	for k, v := range atom {
		if k != "field" {
			return k, v
		}
	}
	return "", nil
}

// refsOf lists the references and says whether v computes something (arithmetic, an offset of now, an aggregate).
func refsOf(v any) (refs []string, computed bool) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			r, c := refsOf(e)
			refs, computed = append(refs, r...), computed || c
		}
	case map[string]any:
		if r, ok := x["ref"].(string); ok {
			return []string{r}, false
		}
		return nil, true
	}
	return refs, computed
}

// requestOnly says the atom reads the request and the actor alone, so it folds to a constant when bound.
func requestOnly(atom map[string]any) bool {
	own := func(s string) bool { return strings.HasPrefix(s, "$request.") || strings.HasPrefix(s, "$actor.") }
	field, _ := atom["field"].(string)
	_, val := operator(atom)
	refs, computed := refsOf(val)
	return own(field) && !computed && !slices.ContainsFunc(refs, func(r string) bool { return !own(r) })
}

// aggregates are the members of an input that read other records: the aggregates and the two lists.
var aggregates = []string{"count", "sum", "min", "max", "mean", "median", "values", "path"}

// aggregated lists the resources the aggregates and the lists of decoded inputs read.
func aggregated(v any) (out []string) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			out = append(out, aggregated(e)...)
		}
	case map[string]any:
		for k, e := range x {
			if m, ok := e.(map[string]any); ok && slices.Contains(aggregates, k) {
				if r, ok := m["resource"].(string); ok {
					out = append(out, r)
				}
			}
			out = append(out, aggregated(e)...)
		}
	}
	return out
}

// size is what a decoded condition or expression compiles to at most, with the inputs it reads inlined: nodes of the scope tree and
// aggregates, both capped so that doubling inputs cannot overflow.
// ponytail: an estimate that over-counts what folds away; core refuses an over-bound scope at run time anyway (closed).
type size struct{ nodes, aggs int }

func (s size) add(t size) size { return size{min(s.nodes+t.nodes, 1000), min(s.aggs+t.aggs, 1000)} }

func measure(v any, inputs map[string]size) (out size) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			out = out.add(measure(e, inputs))
		}
	case string:
		if name, ok := strings.CutPrefix(x, "$input."); ok {
			return inputs[name]
		}
	case map[string]any:
		if _, atom := x["field"]; atom || x["all"] != nil || x["any"] != nil {
			out.nodes = 1
		}
		for k, e := range x {
			if slices.Contains(aggregates, k) {
				out = out.add(size{1, 1})
			}
			if k == "+" || k == "-" || k == "*" || k == "/" {
				out = out.add(size{nodes: 1})
			}
			out = out.add(measure(e, inputs))
		}
	}
	return out
}

// inputSizes measures each input in order, each with those before it.
func inputSizes(raw json.RawMessage) map[string]size {
	out := map[string]size{}
	list, _ := decoded(raw).([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		name, _ := m["name"].(string)
		out[name] = size{nodes: 1}.add(measure(m["value"], out))
	}
	return out
}

// depthOf is how deep the groups of a condition nest once the request alone has folded away.
func depthOf(v any) (depth int, kept bool) {
	n, _ := v.(map[string]any)
	if n == nil {
		return 0, false
	}
	for _, group := range []string{"all", "any"} {
		if kids, ok := n[group].([]any); ok {
			for _, k := range kids {
				d, keep := depthOf(k)
				depth, kept = max(depth, d), kept || keep
			}
			if kept {
				depth++
			}
			return depth, kept
		}
	}
	return 0, !requestOnly(n)
}
