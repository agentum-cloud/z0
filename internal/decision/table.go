// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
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
// be judged (a NULL): closed by default. Anonymous marks an allow row that also admits a visitor: the opt-in is the member, not what the
// condition reads.
type Row struct {
	Key       string
	Title     string          // for a person, in any language; "" for none. It says nothing to the engine: two rows that differ in it alone are the same row
	When      json.RawMessage // a condition (internal/condition), canonical
	Then      Then
	Anonymous bool
}

// name is how an answer names the row.
func (r Row) name() model.RowName { return model.RowName{Key: r.Key, Title: r.Title} }

// Then is what a row gives: Effect is "allow" or "deny". Fields, on an allow row, are the fields a patch may change: those of every
// allow row that matches are joined, and a row that matches without Fields (HasFields false) limits nothing.
type Then struct {
	Effect    string
	Fields    []string
	HasFields bool
}

// readOutputs reads the two outputs a permission table has: effect, whose values are deny then allow, and optionally the list fields.
func readOutputs(f *faults, o *obj) (fields bool) {
	v, p, ok := o.get("outputs")
	if !ok {
		f.add(p, FaultRequired, `"outputs" is required`)
		return
	}
	const form = `the outputs of a permission table are {"name":"effect","values":["deny","allow"]} and optionally {"name":"fields","type":"list"}`
	if v.Kind != condition.ArrayValue || len(v.Elems) < 1 || len(v.Elems) > 2 {
		f.add(p, FaultBadValue, form)
		return
	}
	for i, e := range v.Elems {
		eo := object(f, e, fmt.Sprintf("%s/%d", p, i))
		if eo == nil {
			continue
		}
		name := eo.str("name", 1, 63)
		if i == 0 {
			values, _ := eo.strs("values", true, 2, 8)
			if name != "effect" || !slices.Equal(values, []string{deny, allow}) {
				f.add(eo.ptr, FaultBadValue, form)
			}
		} else {
			if name != "fields" || eo.str("type", 1, 8) != "list" {
				f.add(eo.ptr, FaultBadValue, form)
			}
			fields = true
		}
		eo.done()
	}
	return fields
}

// title reads the optional "title" member: a text of any language for a person, on one line.
func title(o *obj, f *faults) string {
	if _, _, ok := o.get("title"); !ok {
		return ""
	}
	t := o.str("title", 1, model.MaxRowTitle)
	_, p, _ := o.get("title")
	seen := strings.ContainsFunc(t, func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) })
	if t != "" && !seen || strings.ContainsFunc(t, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp) }) {
		f.add(p, FaultBadValue, "a title is a text for a person: it is not blank, and has no control character, a line break among them")
	}
	return t
}

// readWhen reads the key, the title and the condition of a row, which a permission row and a value row share; the caller reads its "then".
func readWhen(f *faults, o *obj, keys map[string]bool) Row {
	r := Row{Key: key(o, f, keys), Title: title(o, f)}
	if wv, p, ok := o.get("when"); ok {
		c, err := condition.ParseNode(bytesOf(wv))
		if err != nil {
			outputFaults(f, p, err)
		} else {
			r.When, _ = c.MarshalJSON()
		}
	}
	return r
}

// readRow reads one row of a decision table: its cells and its Unless.
// Law: Tables.cells_exact
func readRow(f *faults, v condition.JSON, ptr string, keys map[string]bool, fieldsOutput bool) (r Row) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	r = readWhen(f, o, keys)
	if tv, p, ok := o.get("then"); !ok {
		f.add(p, FaultRequired, `"then" is required`)
	} else if to := object(f, tv, p); to != nil {
		r.Then.Effect = to.enum("effect", allow, deny)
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
	if av, p, ok := o.get("anonymous"); ok {
		switch {
		case av.Kind != condition.BoolValue:
			f.add(p, condition.FaultWrongType, "a boolean is expected, not %s", av.Kind)
		case r.Then.Effect == deny:
			f.add(p, FaultBadValue, "only an allow row names anonymous")
		default:
			r.Anonymous = av.Bool
		}
	}
	o.done()
	return r
}

// outputFaults preserves the operand's own code and path relative to its
// cell, condition or input.
func outputFaults(f *faults, ptr string, err error) {
	if ce, ok := errors.AsType[*condition.Error](err); ok {
		for _, cf := range ce.Faults {
			f.add(ptr+cf.Field, cf.Code, "%s", cf.Detail)
		}
		return
	}
	f.add(ptr, FaultBadValue, "%v", err)
}

// handlerRef is the name the reference $request.handler is bound under, NULL for a request through no handler: the atom's own field is "" then, so
// a deny row on one handler leaves a person alone, but a field compared with the reference matches nothing, never a stored "". No document names
// it ([checkDecl] leaves it out).
const handlerRef = "handler_ref"

// boundRef rewrites a reference to $request.handler to [handlerRef]: whatever is parsed to be bound passes every value through it.
func boundRef(v *condition.Value) {
	if v.Kind == condition.Ref && v.Slot == "request" && v.Field == "handler" {
		v.Field = handlerRef
	}
}

// parseWhen is the condition of a row, parsed to be bound.
func parseWhen(raw json.RawMessage) (condition.Node, error) {
	n, err := condition.ParseNode(raw)
	n.EachValue(boundRef)
	return n, err
}

// ParseInputs is the inputs of a table, parsed to be bound.
func ParseInputs(raw json.RawMessage) ([]condition.Input, error) {
	in, err := condition.ParseInputs(raw)
	for i := range in {
		in[i].Value.Each(boundRef)
	}
	return in, err
}

// related lists the resources the reads of the inputs read: the aggregates and the two lists.
func related(in []condition.Input) (out []string) {
	for i := range in {
		in[i].Value.Each(func(v *condition.Value) {
			if v.Kind == condition.Aggregate || v.Kind == condition.Values || v.Kind == condition.Path {
				out = append(out, v.Resource)
			}
		})
	}
	return out
}
