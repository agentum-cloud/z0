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
			if fl, ok := res.Field(name); !ok || fl.Secret || isSystem(name) {
				f.add(fmt.Sprintf("%s/then/fields/%d", rp, k), FaultUnknownName, "%q is no field of %s a patch may set", name, t.Resource)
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
