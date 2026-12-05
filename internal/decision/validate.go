// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// checkTable is the check of the inputs and the rows of one table of res.
func checkTable(f *faults, cat App, res model.Resource, t Table, tp string) {
	var inputs []condition.Input
	if t.Inputs != nil {
		var err error
		if inputs, err = condition.ParseInputs(t.Inputs); err != nil {
			conditionFaults(f, tp+"/inputs", err)
			return
		}
	}
	env := withRelated(Facts{}.env(res), cat, inputs)
	for _, rel := range related(inputs) {
		if _, ok := cat.Resources[rel]; !ok {
			f.add(tp+"/inputs", FaultUnknownName, "the app has no resource %q to read", rel)
		}
	}
	decl := map[string][]condition.Field{}
	for name, s := range env.Slots {
		decl[name] = s.Fields
	}
	decl["request"] = slices.DeleteFunc(slices.Clone(decl["request"]), func(fi condition.Field) bool { return fi.Name == handlerRef })
	if t.Inputs != nil {
		probe, err := condition.ParseNode([]byte(`{"field":"$request.action","eq":"get"}`)) // the inputs are checked once, with a condition that reads none of them
		if err == nil {
			err = probe.Check(decl, inputs...)
		}
		if err != nil {
			conditionFaults(f, tp+"/inputs", err)
			return
		}
	}
	for j, r := range t.Rows {
		rp := fmt.Sprintf("%s/rows/%d", tp, j)
		for k, name := range r.Then.Fields {
			if name == "created_by" || name == "updated_by" { // a read may show or hide a stamp; a write never counts one changed (addChanged)
				continue
			}
			if fl, ok := res.Field(name); !ok || fl.Secret || isSystem(name) {
				f.add(fmt.Sprintf("%s/then/fields/%d", rp, k), FaultUnknownName, "%q is no field of %s a row may give", name, t.Resource)
			}
		}
		if r.When == nil {
			continue
		}
		c, err := condition.ParseNode(r.When)
		if err == nil {
			err = c.Check(decl, inputs...)
		}
		if err != nil {
			conditionFaults(f, rp+"/when", err)
		}
		c.Atoms(func(a *condition.Node) { checkAtom(f, cat, res, *a, rp+"/when") })
	}
}

// FaultUnindexedRead is a read of an input no index narrows: refused when it names the record judged (it runs once for each record), a
// warning when it reads no record (it runs once a request).
const FaultUnindexedRead = "unindexed_read"

// A Warning is what a save says of a table it keeps: the shape of a fault, with its pointer. A version holds them in "warnings".
type Warning struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Detail  string `json:"detail"`
}

// checkReads finds the reads of the inputs (an aggregate or values; a path is narrowed by its walk) that no index narrows, by
// [model.Resource.Narrowed], the function the store narrows the read by: a correlated one is a fault, another a warning.
func checkReads(f *faults, cat App, raw []byte, tp string) (warns []Warning) {
	if raw == nil {
		return nil
	}
	inputs, err := ParseInputs(raw)
	if err != nil {
		return nil // reported by checkTable
	}
	correlated := map[string]bool{}
	for i, in := range inputs {
		v := in.Value
		correlated[in.Name] = reads(v, correlated)
		if v.Kind != condition.Aggregate && v.Kind != condition.Values {
			continue
		}
		res := cat.Resources[v.Resource]
		ws, field := whereOf(v.Where, inputs[:i])
		if res.Narrowed(ws) {
			continue
		}
		p := fmt.Sprintf("%s/inputs/%d", tp, i)
		detail := fmt.Sprintf("the read of %s by %s finds its records by no index: declare one, z0.Fields(%q) in Indexes() of %s", v.Resource, field, field, v.Resource)
		if correlated[in.Name] {
			f.add(p, FaultUnindexedRead, "%s; it names the record judged, so it would run once for each record", detail)
			continue
		}
		warns = append(warns, Warning{FaultUnindexedRead, p, detail + "; it reads no record judged, so it runs once a request"})
	}
	return warns
}

// reads says v names the record judged ($record.f) or an input that does: a correlated read.
func reads(v condition.Value, correlated map[string]bool) (found bool) {
	v.Each(func(x *condition.Value) {
		found = found || x.Kind == condition.Ref && (x.Slot == condition.RecordSlot || x.Slot == condition.InputSlot && correlated[x.Field])
	})
	return found
}

// whereOf is the top-level conjuncts of a where in the shape the binder gives them, as far as model.Narrow reads it: `field eq v` with v
// a constant (a literal, a reference to the request, the actor or a literal input, a now), a column of the record judged ($record.f), or
// a computed value; field is the first column compared, for the fault.
func whereOf(n *condition.Node, before []condition.Input) (ws []model.Where, field string) {
	if n == nil {
		return nil, "a field"
	}
	conj := []condition.Node{*n}
	if n.Op == model.All {
		conj = n.Subs
	}
	field = "a field"
	for _, a := range conj {
		if a.Op == model.All || a.Op == model.Any || strings.HasPrefix(a.Field, "$") || len(a.Vals) != 1 {
			continue
		}
		if field == "a field" {
			field = a.Field
		}
		var val any = "constant"
		switch x := a.Vals[0]; {
		case x.Kind == condition.Nil:
			val = nil
		case x.Kind == condition.Ref && x.Slot == condition.RecordSlot:
			val = &model.Expr{Op: model.ExprOuter, Field: x.Field}
		case x.Kind == condition.Ref && x.Slot == condition.InputSlot:
			for _, in := range before {
				if in.Name == x.Field && in.Value.Kind != condition.Literal {
					val = &model.Expr{Op: model.ExprAgg} // a computed value: not a constant of the bind
				}
			}
		case x.Kind == condition.Arith:
			val = &model.Expr{Op: model.ExprAdd}
		}
		ws = append(ws, model.Where{Field: a.Field, Cmp: a.Op, Value: val})
	}
	return ws, field
}

// checkAtom is what the shared check does not know: the closed domains and names of the app. A name outside them would leave a deny row
// that never fires.
func checkAtom(f *faults, cat App, res model.Resource, a condition.Node, ptr string) {
	field := a.Field
	refs := []string{field}
	for _, v := range a.Vals {
		if v.Kind == condition.Ref {
			refs = append(refs, v.RefText())
		}
	}
	if !res.Writers && slices.Contains(refs, "$request.writers") {
		f.add(ptr, FaultUnknownName, "%s keeps no writers", res.Name)
	}
	var domain []string
	switch field {
	case "$request.action":
		domain = slices.DeleteFunc(actions(res), func(a string) bool { return a == "read" }) // "read" is the name of a case, never of a request
	case "$request.kind":
		domain = Kinds
	case "$request.token":
		domain = TokenKinds
	case "$request.scopes":
		domain = cat.ScopeNames()
	case "$request.amr": // an open string: core names no method of a login (docs/deferred.md)
		return
	default:
		fl, _ := res.Field(strings.TrimPrefix(strings.TrimPrefix(field, "$old."), "$new."))
		domain = fl.Enum
	}
	if domain == nil && field != "$request.scopes" {
		return
	}
	for _, v := range a.Vals {
		if v.Kind == condition.Literal && v.Str && !slices.Contains(domain, v.Text) {
			code := FaultBadValue
			if a.Op == "has" || a.Op == "lacks" { // a scope is a name of the app
				code = FaultUnknownName
			}
			f.add(ptr, code, "%q is no value of %s (%s)", v.Text, field, strings.Join(domain, ", "))
		}
	}
}

// boundsFault says why core refuses the scope of an action of res at its worst ([Plan.Worst]), naming the action, or "": what saves is
// never refused at run time for its size. Every action of the closed domain is counted: the operations, the moves and the scope actions.
func boundsFault(cat App, res model.Resource, t Table) string {
	p := Compile(cat, res, t)
	if p.Closed != "" {
		return p.Closed
	}
	for _, a := range actions(res) {
		if a == "read" { // the name of a case, never of a request
			continue
		}
		if _, _, err := p.Worst(a); err != nil {
			return fmt.Sprintf("the action %s: %v", a, err)
		}
	}
	return ""
}

// FieldsOf lists the fields of r as a condition reads them: its vocabulary (the system columns, then the declared fields and the edges;
// a JSON field with its kind and no comparison), and last the Secrets, each marked Secret, so a condition that names one is refused as
// secret_field and not as an unknown field.
func FieldsOf(r model.Resource) []condition.Field {
	var out []condition.Field
	for _, v := range r.Vocabulary() {
		f, _ := r.Field(v.Name) // the zero Field for a system column, which has no scale
		out = append(out, condition.Field{Name: v.Name, Kind: v.Kind, Enum: len(v.Enum) > 0, Scale: f.Scale, Target: f.Target})
	}
	for _, f := range r.Fields {
		if f.Secret {
			out = append(out, condition.Field{Name: f.Name, Kind: model.Types[f.Type].Name, Secret: true})
		}
	}
	return out
}

// kindOf is the kind of the field name of r as a condition reads it, "" for none.
func kindOf(r model.Resource, name string) string {
	for _, f := range FieldsOf(r) {
		if f.Name == name {
			return f.Kind
		}
	}
	return ""
}

// actions are the names a row may test for an action of r: every operation, "read", and the actions it declares that are no
// operation (POST /decisions/{id}/evaluate).
func actions(r model.Resource) []string {
	out := append(r.Actions(), r.ScopeActions...)
	slices.Sort(out)
	return slices.Compact(out)
}
